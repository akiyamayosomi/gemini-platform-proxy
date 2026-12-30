package express

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type testDialer struct {
	transport.ProxyDialer
	mu              sync.Mutex
	created, closed []string
	fail            bool
	failURI         string
}

func (d *testDialer) CreateDialer(uri, _ string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	d.mu.Lock()
	d.created = append(d.created, uri)
	d.mu.Unlock()
	if d.fail || uri == d.failURI {
		return nil, nil, errors.New("proxy unavailable")
	}
	return (&net.Dialer{}).DialContext, func() { d.mu.Lock(); defer d.mu.Unlock(); d.closed = append(d.closed, uri) }, nil
}
func fixture(t *testing.T, fn http.HandlerFunc) (*Service, *testDialer, *config.ExpressSettings) {
	t.Helper()
	server := httptest.NewServer(fn)
	t.Cleanup(server.Close)
	settings := config.DefaultExpressSettings()
	settings.Enabled = true
	dialer := &testDialer{}
	s := New(Options{Endpoint: server.URL + "/v1/publishers/google/models/", DefaultAPIKey: "test-upstream-secret", Settings: func() config.ExpressSettings { return settings }, Dialer: dialer, Nodes: func() []Node { return []Node{{URI: "proxy-a", Name: "A"}, {URI: "proxy-b", Name: "B"}} }})
	s.opts.Settings = func() config.ExpressSettings { return settings }
	s.wait = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(s.Close)
	return s, dialer, &settings
}
func payload(t *testing.T, text string) *spool.Buffer {
	t.Helper()
	b := spool.New()
	if _, err := b.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}
func request(t *testing.T, s *Service) Node {
	t.Helper()
	resp, node, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:generateContent", Model: "gemini-test", Action: "generateContent", Body: payload(t, `{"contents":[]}`)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return node
}
func TestStickyRouteRetriesAndRawReplay(t *testing.T) {
	raw := `{ "contents":[{"parts":[{"text":"你好 <>&"}]}],"tools":[],"future":{"x":1},"safetySettings":[],"temperature":0.25 }`
	response := "data: {\"usageMetadata\":{\"totalTokenCount\":7},\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"
	calls := 0
	s, dialer, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		data, _ := io.ReadAll(r.Body)
		if string(data) != raw {
			t.Errorf("body mutated: %s", data)
		}
		if r.URL.Query().Get("key") != "" || r.URL.Query().Get("alt") != "sse" {
			t.Error("auth/query not isolated")
		}
		ua := r.Header.Get("User-Agent")
		apiClient := r.Header.Get("X-Goog-Api-Client")
		matchedDSH := false
		for _, prof := range dshHeaderProfiles {
			if ua == prof.sdk+", "+prof.dsh && apiClient == prof.sdk {
				matchedDSH = true
				break
			}
		}
		if !matchedDSH {
			t.Errorf("unrecognized or mismatched DSH profile: UA=%q X-Goog-Api-Client=%q", ua, apiClient)
		}
		if r.Header.Get("Connection") != "" {
			t.Errorf("legacy Connection header should not be set, got %q", r.Header.Get("Connection"))
		}
		gotClone := r.Header.Clone()
		delete(gotClone, "User-Agent")
		delete(gotClone, "X-Goog-Api-Client")
		want := http.Header{
			"Accept":                              {"*/*"},
			"Accept-Encoding":                     {"gzip, deflate"},
			"Accept-Language":                     {"*"},
			"Content-Length":                      {strconv.Itoa(len(raw))},
			"Content-Type":                        {"application/json"},
			"Sec-Fetch-Mode":                      {"cors"},
			"X-Goog-Api-Key":                      {"test-upstream-secret"},
			"X-Server-Timeout":                    {"3600"},
			"X-Vertex-Ai-Llm-Request-Type":        {"shared"},
			"X-Vertex-Ai-Llm-Shared-Request-Type": {"priority"},
		}
		if !reflect.DeepEqual(gotClone, want) {
			t.Errorf("upstream headers = %v, want %v", gotClone, want)
		}
		if calls <= 8 {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(429)
			writer := gzip.NewWriter(w)
			_, _ = io.WriteString(writer, `{"error":"quota"}`)
			_ = writer.Close()
			return
		}
		w.Header().Set("Content-Encoding", "deflate")
		writer := zlib.NewWriter(w)
		_, _ = io.WriteString(writer, response)
		_ = writer.Close()
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersDeepSeek
	settings.SwitchAfter429 = 8
	waits := []time.Duration{}
	s.wait = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	open := func() Node {
		resp, node, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:streamGenerateContent", Model: "gemini-test", Action: "streamGenerateContent", Body: payload(t, raw), Query: url.Values{"key": {"local-secret"}, "alt": {"sse"}}, Headers: http.Header{
			"Authorization":       {"Bearer local-secret"},
			"User-Agent":          {"incoming-client/1.0"},
			"X-Forwarded-For":     {"192.0.2.10"},
			"Referer":             {"https://client.example/"},
			"Traceparent":         {"example"},
			"Content-Type":        {"application/json"},
			"Accept":              {"text/event-stream"},
			"X-Goog-User-Project": {"incoming-project"},
			"X-Goog-Api-Client":   {"incoming-sdk"},
			"X-Goog-Api-Key":      {"incoming-key"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(data) != response || resp.Header.Get("Content-Encoding") != "" {
			t.Error("response changed")
		}
		return node
	}
	if n := open(); n.Name != "B" {
		t.Fatalf("expected B after 8x429: %v", n)
	}
	if n := open(); n.Name != "B" {
		t.Fatal("successful route was not sticky across requests")
	}
	if !reflect.DeepEqual(dialer.created, []string{"proxy-a", "proxy-b"}) {
		t.Fatalf("recreated transport: %v", dialer.created)
	}
	for _, d := range waits {
		if d != 3*time.Second {
			t.Fatalf("retry interval %v", d)
		}
	}
	p := findProject(t, s, "test-project")
	if len(waits) != 8 || p.Switches != 1 || p.Attempts != 10 {
		t.Fatalf("incorrect retry counters: waits=%d project=%+v", len(waits), p)
	}
}
func TestUpstreamHeaderAdjustmentCanBeDisabled(t *testing.T) {
	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Client") != "" || strings.Contains(r.UserAgent(), "deepseek-harness") {
			t.Error("adjusted headers sent while disabled")
		}
		if r.Header.Get("Accept-Encoding") != "gzip, deflate" || r.Header.Get("Accept") != "text/event-stream" ||
			r.Header.Get("X-Goog-Api-Key") != "test-upstream-secret" || r.Header.Get("Authorization") != "" {
			t.Error("previous forwarding rules were not restored")
		}
		if got := r.Header.Values("X-Server-Timeout"); !reflect.DeepEqual(got, []string{"3600"}) {
			t.Errorf("X-Server-Timeout = %v, want [3600]", got)
		}
		_, _ = io.WriteString(w, "{}")
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersNone
	resp, _, err := s.Open(context.Background(), Request{
		Path: "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:generateContent",
		Body: payload(t, `{"contents":[]}`),
		Headers: http.Header{
			"Accept":           {"text/event-stream"},
			"Authorization":    {"Bearer incoming-secret"},
			"X-Server-Timeout": {"1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func TestContinuationPrefersHealthyExitAndFallsBackWhenUnavailable(t *testing.T) {
	t.Run("prefers original exit when healthy", func(t *testing.T) {
		s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "data: {}\n\n")
		})
		node := Node{URI: "proxy-b", Name: "B"}
		resp, chosen, err := s.Open(context.Background(), Request{
			SingleAttempt:       true,
			ResumeOn:            node,
			ContinuationSegment: 1,
			Path:                "v1/projects/test/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if chosen != node {
			t.Fatalf("continuation selected %v instead of %v", chosen, node)
		}
	})

	t.Run("reuses original exit even when disabled or absent from pool", func(t *testing.T) {
		s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "data: {}\n\n")
		})
		s.opts.ExitAllowed = func(uri string) bool { return uri != "proxy-disabled" }
		s.opts.Nodes = func() []Node { return nil }
		node := Node{URI: "proxy-disabled", Name: "Disabled"}
		resp, chosen, err := s.Open(context.Background(), Request{
			SingleAttempt:       true,
			ResumeOn:            node,
			ContinuationSegment: 1,
			Path:                "v1/projects/test/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if chosen != node {
			t.Fatalf("expected original disabled exit %v to be reused, got %v", node, chosen)
		}
	})

	t.Run("retry without ResumeOn uses healthy pool node or returns ErrNoNodes when empty", func(t *testing.T) {
		s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "data: {}\n\n")
		})
		s.opts.Nodes = func() []Node { return []Node{{URI: "proxy-b", Name: "B"}} }
		resp, chosen, err := s.Open(context.Background(), Request{
			SingleAttempt:       true,
			ContinuationSegment: 1,
			Path:                "v1/projects/test/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if chosen.URI != "proxy-b" {
			t.Fatalf("expected fallback to proxy-b, got %v", chosen)
		}

		s.opts.Nodes = func() []Node { return nil }
		_, _, err = s.Open(context.Background(), Request{
			SingleAttempt:       true,
			ContinuationSegment: 1,
			Path:                "v1/projects/test/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if !errors.Is(err, ErrNoNodes) {
			t.Fatalf("expected ErrNoNodes, got %v", err)
		}
	})
}

func TestContinuation400PreservesDiagnosticsAndRedactsSecrets(t *testing.T) {
	secretToken := "cont_tok+a/b<c>=secret999"
	escapedTokenBytes, _ := json.Marshal(secretToken)
	escapedToken := string(escapedTokenBytes[1 : len(escapedTokenBytes)-1])
	rawErrBody := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid continuationToken ` + escapedToken + ` with key test-upstream-secret","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOKEN_EXPIRED","domain":"aiplatform.googleapis.com"},{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"continuationToken","description":"rejected value ` + url.QueryEscape(secretToken) + `"}],"continuationToken":"another-inline-secret"}]}}`

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, rawErrBody)
	})

	_, _, err := s.Open(context.Background(), Request{
		SingleAttempt:       true,
		ResumeOn:            Node{URI: "proxy-a", Name: "A"},
		ContinuationSegment: 2,
		RedactSecrets:       []string{secretToken},
		RequestID:           "req-cont-400",
		Model:               "gemini-test",
		Action:              "streamGenerateContent",
		Path:                "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:streamGenerateContent",
		Body:                payload(t, `{}`),
	})
	var up *UpstreamError
	if !errors.As(err, &up) {
		t.Fatalf("expected UpstreamError, got %v", err)
	}
	if up.Status != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", up.Status)
	}
	bodyText := string(up.Body)
	if !json.Valid(up.Body) {
		t.Fatalf("expected valid JSON body, got %s", bodyText)
	}
	for _, want := range []string{"INVALID_ARGUMENT", "TOKEN_EXPIRED", "fieldViolations", "[REDACTED]"} {
		if !strings.Contains(bodyText, want) {
			t.Fatalf("upstream body missing %q: %s", want, bodyText)
		}
	}
	for _, forbidden := range []string{secretToken, escapedToken, url.QueryEscape(secretToken), "another-inline-secret", "test-upstream-secret"} {
		if strings.Contains(bodyText, forbidden) {
			t.Fatalf("upstream body leaked %q: %s", forbidden, bodyText)
		}
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error summary leaked %q: %s", forbidden, err.Error())
		}
		if strings.Contains(logBuf.String(), forbidden) {
			t.Fatalf("attempt log leaked %q: %s", forbidden, logBuf.String())
		}
	}
	for _, want := range []string{"INVALID_ARGUMENT", "TOKEN_EXPIRED@aiplatform.googleapis.com", "continuationToken:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error summary missing %q: %s", want, err.Error())
		}
	}
	if !strings.Contains(logBuf.String(), "segment=2") {
		t.Fatalf("attempt log missing segment=2: %s", logBuf.String())
	}
}

func TestUnexpectedEOFShortInitialStreamQuarantinesExit(t *testing.T) {
	prevGrace := longStreamQuarantineGrace
	longStreamQuarantineGrace = 250 * time.Millisecond
	t.Cleanup(func() { longStreamQuarantineGrace = prevGrace })

	runCase := func(t *testing.T, delayBeforeDrop time.Duration, segment int) int {
		t.Helper()
		s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("ResponseWriter does not support Hijacker")
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
			chunk := "data: {\"candidates\":[]}\n\n"
			_, _ = rw.WriteString(strconv.FormatInt(int64(len(chunk)), 16))
			_, _ = rw.WriteString("\r\n")
			_, _ = rw.WriteString(chunk)
			_, _ = rw.WriteString("\r\n")
			_ = rw.Flush()
			if delayBeforeDrop > 0 {
				time.Sleep(delayBeforeDrop)
			}
			// Abrupt close without terminating 0-length chunk triggers io.ErrUnexpectedEOF.
			_ = conn.Close()
		})
		disabled := 0
		s.opts.BlockExit = func(string) { disabled++ }
		s.opts.DisableExit = func(string) { disabled++ }
		resp, _, err := s.Open(context.Background(), Request{
			SingleAttempt:       true,
			ContinuationSegment: segment,
			Path:                "v1/projects/test-project/locations/global/publishers/google/models/test:streamGenerateContent",
			Body:                payload(t, `{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !errors.Is(readErr, io.ErrUnexpectedEOF) {
			t.Fatalf("expected unexpected EOF, got %v", readErr)
		}
		return disabled
	}

	if got := runCase(t, 0, 0); got != 1 {
		t.Fatalf("short initial stream EOF should disable exit once, got %d", got)
	}
	if got := runCase(t, 350*time.Millisecond, 0); got != 0 {
		t.Fatalf("long stream tail EOF should not disable exit, got %d", got)
	}
	if got := runCase(t, 0, 1); got != 0 {
		t.Fatalf("continuation stream tail EOF should not disable exit, got %d", got)
	}
}

func TestNon429BreaksStreak(t *testing.T) {
	calls := 0
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		switch {
		case calls <= 7:
			w.WriteHeader(429)
		case calls == 8:
			w.WriteHeader(503)
		case calls <= 15:
			w.WriteHeader(429)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	settings.SwitchAfter429 = 8
	if request(t, s).Name != "B" || testProjects(s)[0].Switches != 1 {
		t.Fatal("non-429 did not reset consecutive counter")
	}
	if calls != 16 {
		t.Fatalf("bad attempt count %d", calls)
	}
}
func TestCancelWaitAndCrossRequestStreak(t *testing.T) {
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) })
	settings.SwitchAfter429 = 8
	for i := 0; i < 7; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		s.wait = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
		_, _, err := s.Open(ctx, Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if p := testProjects(s)[0]; p.Consecutive429 != 7 || p.NodeName != "A" {
		t.Fatal("429 streak must survive canceled requests")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.wait = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	_, _, _ = s.Open(ctx, Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	if testProjects(s)[0].NodeName != "B" {
		t.Fatal("8th cross-request 429 must rotate")
	}
}
func TestSwitchPreservesActiveResponseLease(t *testing.T) {
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("body")) })
	resp, _, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:streamGenerateContent", Model: "test", Action: "streamGenerateContent", Body: payload(t, `{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SwitchIfCurrent("test-project", "proxy-a"); err != nil {
		t.Fatal(err)
	}
	if len(dialer.closed) != 0 {
		t.Fatal("active route closed during manual switch")
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(data) != "body" {
		t.Fatal("active response broken")
	}
	if !reflect.DeepEqual(dialer.closed, []string{"proxy-a"}) {
		t.Fatalf("lease not released: %v", dialer.closed)
	}
}
func TestNoNodesAndSingleNodeDoNotFallBack(t *testing.T) {
	calls := 0
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(429) })
	s.opts.Nodes = func() []Node { return nil }
	_, _, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	if !errors.Is(err, ErrNoNodes) || calls != 0 || len(dialer.created) != 0 {
		t.Fatal("empty pool must fail before network")
	}
	s.opts.Nodes = func() []Node { return []Node{{URI: "proxy-a", Name: "A"}} }
	ctx, cancel := context.WithCancel(context.Background())
	waits := 0
	s.wait = func(ctx context.Context, _ time.Duration) error {
		waits++
		if waits == 10 {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	_, _, _ = s.Open(ctx, Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	if findProject(t, s, "test-project").Switches != 0 {
		t.Fatal("a single node cannot be counted as a switch")
	}
}
func TestHotSettingsAndProxyFailureCancellation(t *testing.T) {
	s, dialer, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	dialer.fail = true
	waits := 0
	s.wait = func(_ context.Context, d time.Duration) error {
		waits++
		if d != 3*time.Second {
			t.Fatal(d)
		}
		settings.Enabled = false
		return nil
	}
	_, _, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	if err == nil || !strings.Contains(err.Error(), "disabled") || waits != 1 {
		t.Fatal("hot disabling must stop retries", err)
	}
}
func TestWaitContextCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(waitContext(ctx, time.Hour), context.Canceled) {
		t.Fatal("retry sleep ignored cancellation")
	}
}

func TestConcurrentRequestsShareRouteAndCounters(t *testing.T) {
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	body := payload(t, `{}`)
	var succeeded atomic.Int32
	var workers sync.WaitGroup
	for range 24 {
		workers.Go(func() {
			resp, _, err := s.Open(context.Background(), Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: body})
			if err != nil {
				t.Error(err)
				return
			}
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err == nil {
				succeeded.Add(1)
			}
		})
	}
	workers.Wait()
	p := findProject(t, s, "test-project")
	if succeeded.Load() != 24 || p.Attempts != 24 || len(dialer.created) != 1 {
		t.Fatalf("concurrent accounting/route broken: ok=%d project=%+v created=%v", succeeded.Load(), p, dialer.created)
	}
}

func TestSlowErrorBodyCannotDelayRetryUntilAttemptTimeout(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(429)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	started := time.Now()
	request(t, s)
	if time.Since(started) > 3*time.Second || calls != 2 {
		t.Fatal("slow quota response body stalled retries")
	}
}

func TestHundredRequestsCanBeInFlightTogether(t *testing.T) {
	entered := make(chan struct{}, 100)
	release := make(chan struct{})
	var releaseOnce sync.Once
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			_, _ = w.Write([]byte(`{}`))
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); releaseOnce.Do(func() { close(release) }); workers.Wait() })
	body := payload(t, `{}`)
	var succeeded atomic.Int32
	for range 100 {
		workers.Go(func() {
			resp, _, err := s.Open(ctx, Request{Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: body})
			if err != nil {
				return
			}
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err == nil {
				succeeded.Add(1)
			}
		})
	}
	for range 100 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("100 requests could not reach upstream concurrently")
		}
	}
	releaseOnce.Do(func() { close(release) })
	workers.Wait()
	if succeeded.Load() != 100 || len(dialer.created) != 1 {
		t.Fatalf("concurrent requests did not share route: ok=%d created=%v", succeeded.Load(), dialer.created)
	}
}
