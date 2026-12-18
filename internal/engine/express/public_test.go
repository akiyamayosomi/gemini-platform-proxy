package express

import (
	"context"
	"errors"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func publicFixture(t *testing.T, handler http.HandlerFunc) *PublicPool {
	t.Helper()
	up := httptest.NewServer(handler)
	t.Cleanup(up.Close)
	settings := config.DefaultExpressSettings()
	settings.SwitchAfter429 = 2
	pool := NewPublicPool(Options{Settings: func() config.ExpressSettings { return settings }, Endpoint: up.URL + "/v1/publishers/google/models/", Dialer: &testDialer{}, Nodes: func() []Node { return []Node{{URI: "a", Name: "A"}, {URI: "b", Name: "B"}, {URI: "c", Name: "C"}} }}, filepath.Join(t.TempDir(), "routes.json"))
	t.Cleanup(pool.FlushDispatch)
	return pool
}
func publicReq(t *testing.T, key string) Request {
	return Request{SingleAttempt: true, UpstreamAPIKey: key, Path: "v1/projects/supplied/locations/global/publishers/google/models/test:generateContent", Body: payload(t, `{"contents":[]}`)}
}

func TestPublicSessionLocationSnapshotSurvivesConfigChangeAndContinuation(t *testing.T) {
	var paths []string
	pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})
	settings := config.DefaultExpressSettings()
	settings.Location = "us"
	pool.opts.Settings = func() config.ExpressSettings { return settings }
	route := pool.NewRequestRoute("location-snapshot", "project")
	defer route.Close()
	session := pool.NewRequestSession("project", route)
	defer session.Close()
	req := publicReq(t, "dummy-key")
	req.UpstreamLocation = "europe-west1"
	response, node, err := session.Open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	req.Path = strings.TrimPrefix(response.Request.URL.Path, "/")
	settings.Location = "us-central1"
	req.UpstreamLocation = "global"
	req.ContinuationSegment, req.ResumeOn = 1, node
	response, _, err = session.Open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if len(paths) != 2 || paths[0] != paths[1] || !strings.Contains(paths[0], "/locations/europe-west1/") {
		t.Fatalf("configuration change or resume overrode the original location: %v", paths)
	}
}
func TestPublicPersistedStateCompatibilityAndNoCredentialLeak(t *testing.T) {
	p := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
	})
	route := p.NewRequestRoute("req-persist", "project-a")
	defer route.Close()
	a := p.NewRequestSession("project-a", route)
	defer a.Close()
	req := publicReq(t, "first-key")
	_, old, _ := a.Open(context.Background(), req)
	if a.streak != 1 || old.URI == "" {
		t.Fatal("first 429 not recorded")
	}
	_, _, _ = a.Open(context.Background(), req)
	next, streak := route.current()
	if next.URI == old.URI || streak != 0 {
		t.Fatal("threshold did not rotate")
	}
	p.FlushDispatch()
	raw, _ := os.ReadFile(p.file)
	if strings.Contains(string(raw), "first-key") {
		t.Fatal("credential persisted")
	}
	loaded := NewPublicPool(p.opts, p.file)
	defer loaded.Close()
	if loaded.dispatch.completions != 1 || loaded.dispatch.cooldowns[old.URI] == 0 {
		t.Fatal("dispatch state not restored")
	}
	// 验证纯 map[string]string 绑定快照文件的反序列化加载。
	legacyFile := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(legacyFile, []byte(`{"legacy-proj":"a"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyLoaded := NewPublicPool(p.opts, legacyFile)
	defer legacyLoaded.Close()
	if legacyLoaded.bindings["legacy-proj"] != "a" {
		t.Fatal("legacy bindings JSON not restored")
	}
}
func TestPublicProjectCorrectionAndTerminal(t *testing.T) {
	var paths, keys []string
	p := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		keys = append(keys, r.Header.Get("X-Goog-Api-Key"))
		if len(paths) == 1 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":404,"message":"missing projects/123456/locations/global/models/test"}}`)
			return
		}
		fmt.Fprint(w, `{"candidates":[]}`)
	})
	route := p.NewRequestRoute("req-correct", "user-written")
	defer route.Close()
	s := p.NewRequestSession("user-written", route)
	defer s.Close()
	_, _, err := s.Open(context.Background(), publicReq(t, "visitor-key"))
	if !IsPublicImmediateRetry(err) {
		t.Fatalf("expected immediate retry on 404 project correction, got %v", err)
	}
	response, _, err := s.Open(context.Background(), publicReq(t, "visitor-key"))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if len(paths) != 2 || !strings.Contains(paths[0], "/user-written/") || !strings.Contains(paths[1], "/123456/") || keys[0] != "visitor-key" || keys[1] != "visitor-key" {
		t.Fatal(paths, keys)
	}
	audit := s.Discoveries()
	if len(audit) != 1 || audit[0].Supplied != "user-written" || !audit[0].Corrected {
		t.Fatal(audit)
	}
	bad := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":400,"message":"API key not valid"}}`)
	})
	badRoute := bad.NewRequestRoute("req-bad", "x")
	defer badRoute.Close()
	invalid := bad.NewRequestSession("x", badRoute)
	defer invalid.Close()
	_, _, err = invalid.Open(context.Background(), publicReq(t, "bad-key"))
	if !IsPublicTerminal(err) {
		t.Fatal(err)
	}
}
func TestPublicNon404DiscoveryKeepsPathAndParallelKeys(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	p := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.Header.Get("X-Goog-Api-Key")] = r.URL.Path
		mu.Unlock()
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"message":"projects/999/locations/global quota"}}`)
	})
	routeA, routeB := p.NewRequestRoute("req-a", "same"), p.NewRequestRoute("req-b", "same")
	defer routeA.Close()
	defer routeB.Close()
	a, b := p.NewRequestSession("same", routeA), p.NewRequestSession("same", routeB)
	defer a.Close()
	defer b.Close()
	ra, rb := publicReq(t, "key-one"), publicReq(t, "key-two")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Open(context.Background(), ra) }()
	go func() { defer wg.Done(); b.Open(context.Background(), rb) }()
	wg.Wait()
	if len(got) != 2 || a.project != "same" || b.project != "same" || a.streak != 1 || b.streak != 1 {
		t.Fatal(got, a.project, b.project)
	}
	for _, path := range got {
		if !strings.Contains(path, "/same/") {
			t.Fatal(path)
		}
	}
}
func TestPublicRotatingGroupsRetainTheirOwn429State(t *testing.T) {
	p := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
	})
	routeA, routeB := p.NewRequestRoute("rot-a", "project-a"), p.NewRequestRoute("rot-b", "project-b")
	defer routeA.Close()
	defer routeB.Close()
	a, b := p.NewRequestSession("project-a", routeA), p.NewRequestSession("project-b", routeB)
	defer a.Close()
	defer b.Close()
	_, nodeA, _ := a.Open(context.Background(), publicReq(t, "key-a"))
	_, nodeB, _ := b.Open(context.Background(), publicReq(t, "key-b"))
	originalA, originalB := nodeA.URI, nodeB.URI
	if a.streak != 1 || b.streak != 1 || a.node.URI != originalA || b.node.URI != originalB {
		t.Fatal("group counters lost their independent state")
	}
	a.Open(context.Background(), publicReq(t, "key-a"))
	nextA, streakA := routeA.current()
	if streakA != 0 || nextA.URI == originalA || b.streak != 1 || b.node.URI != originalB {
		t.Fatal("one group rotated another group")
	}
}

func TestPublicClientCancelDoesNotRotateAHealthyExit(t *testing.T) {
	started := make(chan struct{})
	p := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	})
	route := p.NewRequestRoute("req-cancel", "project")
	defer route.Close()
	session := p.NewRequestSession("project", route)
	defer session.Close()
	originalNode, _ := route.current()
	original := originalNode.URI
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	request := publicReq(t, "key")
	go func() { _, _, err := session.Open(ctx, request); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop upstream")
	}
	current, _ := route.current()
	if session.node.URI != original || current.URI != original {
		t.Fatal("canceled request changed shared sticky binding")
	}
}

func TestRequestRouteSharesExitAnd429AcrossProjectsButNotRequests(t *testing.T) {
	pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
	})
	pool.bindings["same-project"] = "c"
	pool.SeedExitSuccesses(map[string][]int64{"a": {time.Now().Unix()}})
	first := pool.NewRequestRoute("request-one", "same-user")
	defer first.Close()
	a := pool.NewRequestSession("same-project", first)
	defer a.Close()
	b := pool.NewRequestSession("other-project", first)
	defer b.Close()
	original, _ := first.current()
	if original.URI == "c" {
		t.Fatal("legacy project binding influenced request selection")
	}
	second := pool.NewRequestRoute("request-two", "same-user")
	defer second.Close()
	other, _ := second.current()
	if other.URI == original.URI {
		t.Fatal("independent requests did not prefer separate free exits")
	}
	_, one, err := a.Open(context.Background(), publicReq(t, "key-one"))
	if err == nil || one.URI != original.URI {
		t.Fatal(one, err)
	}
	_, streak := first.current()
	if streak != 1 {
		t.Fatal("first project 429 not recorded", streak)
	}
	if pool.dispatch.completions != 0 {
		t.Fatal("same-node retry counted toward exploration")
	}
	_, two, err := b.Open(context.Background(), publicReq(t, "key-two"))
	if err == nil || two.URI != original.URI {
		t.Fatal("changing credential changed the exit before threshold", two, err)
	}
	rotated, streak := first.current()
	if rotated.URI == original.URI || streak != 0 {
		t.Fatal("shared request threshold did not rotate", rotated, streak)
	}
	if pool.dispatch.completions != 1 || pool.dispatch.cooldowns[original.URI] == 0 {
		t.Fatal("threshold did not count toward exploration and start cooldown")
	}
	unchanged, otherStreak := second.current()
	if unchanged.URI != other.URI || otherStreak != 0 {
		t.Fatal("route or counters leaked to another request")
	}
	if pool.bindings["same-project"] != "c" {
		t.Fatal("request route wrote a project binding")
	}
	views := pool.Projects()
	if len(views) != 2 {
		t.Fatal("project sessions became independent route records", views)
	}
}
func TestRequestRouteCoolsUsedExitsAndClosesOnce(t *testing.T) {
	pool := publicFixture(t, func(http.ResponseWriter, *http.Request) {})
	route := pool.NewRequestRoute("rotation-test", "user")
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		node, _ := route.current()
		if node.URI == "" || seen[node.URI] {
			t.Fatal("node reused before fresh exits were exhausted", seen, node)
		}
		seen[node.URI] = true
		route.observe(node)
		route.rotate(node.URI)
	}
	route.Close()
	route.Close()
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if len(pool.active) != 0 || len(pool.dispatch.cooling) != 3 {
		t.Fatal("wrong reservations or cooldowns", pool.active, pool.dispatch.cooling)
	}
}

func Test429HeadersAreObservedEvenWhenErrorBodyIsCanceled(t *testing.T) {
	pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	route := pool.NewRequestRoute("req-429-hdr", "headers-project")
	defer route.Close()
	session := pool.NewRequestSession("headers-project", route)
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	count := 0
	req := publicReq(t, "key")
	req.OnHTTPStatus = func(status int) {
		if status == 429 {
			count++
			cancel()
		}
	}
	_, _, err := session.Open(ctx, req)
	if err == nil || count != 1 {
		t.Fatal("429 header was lost on cancel", count, err)
	}
}

func TestPublicSessionContinuationTerminalAndFallback(t *testing.T) {
	t.Run("400 continuation error is terminal, redacted, and preserves diagnostics", func(t *testing.T) {
		token := "secret-cont-token-xyz"
		pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad token %s","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"INVALID_TOKEN","domain":"aiplatform.googleapis.com"}]}}`, token)
		})
		route := pool.NewRequestRoute("req-cont-term", "user")
		defer route.Close()
		session := pool.NewRequestSession("orig-proj", route)
		defer session.Close()
		firstNode, _ := route.current()
		req := Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ResumeOn:            firstNode,
			ContinuationSegment: 1,
			RedactSecrets:       []string{token},
			Path:                "v1beta1/projects/corrected-proj/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		}
		_, _, err := session.Open(context.Background(), req)
		if !IsPublicTerminal(err) {
			t.Fatalf("expected PublicTerminalError, got %v", err)
		}
		var up *UpstreamError
		if !errors.As(err, &up) || up.Status != 400 {
			t.Fatalf("expected UpstreamError 400, got %v", err)
		}
		body := string(up.Body)
		if strings.Contains(body, token) || !strings.Contains(body, "INVALID_TOKEN") || !strings.Contains(body, "[REDACTED]") {
			t.Fatalf("unexpected redacted body: %s", body)
		}
		if session.EffectiveProject() != "orig-proj" {
			t.Fatalf("continuation mutated effective project: %s", session.EffectiveProject())
		}
	})

	t.Run("503 on continuation rotates to healthy exit and preserves path", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		calls := 0
		pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls++
			c := calls
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			if c == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":{"code":503,"message":"backend down"}}`)
				return
			}
			fmt.Fprint(w, "data: {}\n\n")
		})
		route := pool.NewRequestRoute("req-cont-rotate", "user")
		defer route.Close()
		session := pool.NewRequestSession("orig-proj", route)
		defer session.Close()
		firstNode, _ := route.current()
		contPath := "v1beta1/projects/corrected-proj/locations/global/publishers/google/models/test:streamGenerateContent"
		_, node1, err := session.Open(context.Background(), Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ResumeOn:            firstNode,
			ContinuationSegment: 1,
			Path:                contPath,
			Body:                payload(t, `{}`),
		})
		if err == nil || IsPublicTerminal(err) || node1.URI != firstNode.URI {
			t.Fatalf("expected non-terminal 503 on %v, got node=%v err=%v", firstNode, node1, err)
		}
		resp, node2, err := session.Open(context.Background(), Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ContinuationSegment: 1,
			Path:                contPath,
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatalf("retry continuation failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if node2.URI == "" || node2.URI == firstNode.URI {
			t.Fatalf("expected rotated healthy exit, got %v (first was %v)", node2, firstNode)
		}
		for _, p := range paths {
			if p != "/"+contPath {
				t.Fatalf("continuation path was overwritten: got %q want %q", p, "/"+contPath)
			}
		}
	})

	t.Run("first continuation attempt reuses disabled original exit even with no other nodes, retry switches", func(t *testing.T) {
		var mu sync.Mutex
		var calls int
		failFirst := false
		pool := publicFixture(t, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls++
			c := calls
			shouldFail := failFirst && c == 1
			mu.Unlock()
			if shouldFail {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":{"code":503,"message":"backend down"}}`)
				return
			}
			fmt.Fprint(w, "data: {}\n\n")
		})
		// Seed firstNode while exits are enabled, then disable all exits.
		route := pool.NewRequestRoute("req-cont-disabled", "user")
		defer route.Close()
		session := pool.NewRequestSession("orig-proj", route)
		defer session.Close()
		firstNode, _ := route.current()
		pool.opts.ExitAllowed = func(string) bool { return false }

		resp, chosen, err := session.Open(context.Background(), Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ResumeOn:            firstNode,
			ContinuationSegment: 1,
			Path:                "v1beta1/projects/orig-proj/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatalf("expected disabled original exit reuse on first try, got %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if chosen.URI != firstNode.URI {
			t.Fatalf("expected original exit %v, got %v", firstNode, chosen)
		}

		// When first try fails and retry clears ResumeOn, it switches to another healthy exit.
		pool.opts.ExitAllowed = func(uri string) bool { return uri != firstNode.URI }
		mu.Lock()
		calls = 0
		failFirst = true
		mu.Unlock()
		_, failedNode, err := session.Open(context.Background(), Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ResumeOn:            firstNode,
			ContinuationSegment: 1,
			Path:                "v1beta1/projects/orig-proj/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err == nil || failedNode.URI != firstNode.URI {
			t.Fatalf("expected first retry attempt on original exit %v to fail, got node=%v err=%v", firstNode, failedNode, err)
		}
		resp2, fallbackNode, err := session.Open(context.Background(), Request{
			SingleAttempt:       true,
			UpstreamAPIKey:      "visitor-key",
			ContinuationSegment: 1,
			Path:                "v1beta1/projects/orig-proj/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatalf("expected healthy fallback after clearing ResumeOn, got %v", err)
		}
		_, _ = io.Copy(io.Discard, resp2.Body)
		_ = resp2.Body.Close()
		if fallbackNode.URI == "" || fallbackNode.URI == firstNode.URI {
			t.Fatalf("expected healthy fallback different from %v, got %v", firstNode, fallbackNode)
		}
	})
}
