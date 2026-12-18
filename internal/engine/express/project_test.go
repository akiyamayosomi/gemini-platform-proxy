package express

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func managedRequest(t *testing.T, project, action string) Request {
	t.Helper()
	return Request{RequestID: project, Path: "v1/projects/" + project + "/locations/global/publishers/google/models/test:" + action, Model: "test", Action: action, Body: payload(t, `{}`)}
}
func testProjects(s *Service) []ProjectState {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := make([]*projectRoute, 0, len(s.projects))
	for _, p := range s.projects {
		entries = append(entries, p)
	}
	slices.SortFunc(entries, func(a, b *projectRoute) int {
		return cmp.Compare(b.activity, a.activity)
	})
	out := make([]ProjectState, 0, len(entries))
	for _, p := range entries {
		out = append(out, p.state)
	}
	return out
}
func findProject(t *testing.T, s *Service, id string) ProjectState {
	t.Helper()
	for _, p := range testProjects(s) {
		if p.ProjectID == id {
			return p
		}
	}
	t.Fatal("project missing", id)
	return ProjectState{}
}
func TestProjectCountersAndBindingsAreIndependent(t *testing.T) {
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) })
	settings.SwitchAfter429 = 8
	failOne := func(project string) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s.wait = func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
		_, _, err := s.Open(ctx, managedRequest(t, project, "generateContent"))
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for range 7 {
		failOne("a")
	}
	failOne("b")
	a, b := findProject(t, s, "a"), findProject(t, s, "b")
	if a.Consecutive429 != 7 || b.Consecutive429 != 1 || a.NodeName == b.NodeName {
		t.Fatal("project scope was mixed", a, b)
	}
	failOne("a")
	a = findProject(t, s, "a")
	afterB := findProject(t, s, "b")
	if a.NodeName == "A" || a.Consecutive429 != 0 || a.Switches != 1 || afterB != b {
		t.Fatal("one project's rotation affected another", a, afterB, b)
	}
	if testProjects(s)[0].ProjectID != "a" {
		t.Fatal("active project was not moved to front")
	}
}
func TestUnknownProject429ExcludedUntilDiscovered(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(429)
		if calls == 9 {
			_, _ = io.WriteString(w, `{"error":{"message":"quota for projects/123456/locations/global/"}}`)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.wait = func(context.Context, time.Duration) error {
		if calls < 9 && len(testProjects(s)) != 0 {
			t.Fatal("unknown project created premature binding")
		}
		if calls == 10 {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	_, _, _ = s.Open(ctx, Request{RequestID: "unknown", Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	p := findProject(t, s, "123456")
	if p.Consecutive429 != 1 || p.Switches != 0 {
		t.Fatal("discovered request was not managed", p)
	}
}
func TestStaleResponsesCannotRotateNewProjectExit(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	req := managedRequest(t, "a", "generateContent")
	old, id, generation, err := s.acquire("a", Node{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.release(old)
	s.attemptStarted(id, req.Path)
	for i := 0; i < 8; i++ {
		s.result(req, id, generation, old.node, req.Path, 1, 429, nil, "quota", false)
	}
	p := findProject(t, s, "a")
	if p.NodeName != "B" {
		t.Fatal(p)
	}
	for range 15 {
		s.result(req, id, generation, old.node, req.Path, 1, 429, nil, "late quota", false)
	}
	after := findProject(t, s, "a")
	if after.NodeName != "B" || after.Consecutive429 != 0 || after.Switches != 1 {
		t.Fatal("stale attempt contaminated current exit", after)
	}
}
func TestNetworkFailureRotatesOnlyItsProjectImmediately(t *testing.T) {
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	// Both projects deliberately use the same node/transport.
	s.learn("", "other", Node{URI: "proxy-a", Name: "A"})
	s.learn("", "a", Node{URI: "proxy-a", Name: "A"})
	dialer.failURI = "proxy-a"
	s.wait = func(context.Context, time.Duration) error {
		if findProject(t, s, "a").NodeName != "B" || findProject(t, s, "other").NodeName != "A" {
			t.Fatal("network rotation was global or delayed")
		}
		return nil
	}
	resp, node, err := s.Open(context.Background(), managedRequest(t, "a", "generateContent"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if p := findProject(t, s, "a"); node.Name != "B" || p.Switches != 1 {
		t.Fatal("network failure did not switch", node, p)
	}
}
func Test404DoesNotRewriteBeforeFailureAndAliasesNumericProject(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			if !strings.Contains(r.URL.Path, "/projects/client-name/locations/us-central1/") {
				t.Error("original was overridden")
			}
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":{"message":"projects/123456/locations/us-central1/ model not found"}}`)
			return
		}
		if !strings.Contains(r.URL.Path, "/projects/123456/locations/global/") {
			t.Error("incorrect global fallback", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{}`)
	})
	req := managedRequest(t, "client-name", "generateContent")
	req.Path = strings.Replace(req.Path, "locations/global", "locations/us-central1", 1)
	resp, _, err := s.Open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	projects := testProjects(s)
	if len(projects) != 1 || projects[0].ProjectID != "123456" {
		t.Fatal("numeric/name alias duplicated project")
	}
	if err := s.SwitchIfCurrent("client-name", "proxy-a"); err != nil {
		t.Fatal("alias did not resolve", err)
	}
	if findProject(t, s, "123456").NodeName != "B" {
		t.Fatal("alias SwitchIfCurrent did not rotate")
	}
}
func shortIdle(s *Service) {
	s.timeoutDurations = func(config.ExpressSettings) (time.Duration, time.Duration, time.Duration) {
		return 150 * time.Millisecond, 150 * time.Millisecond, 300 * time.Millisecond
	}
}
func TestStreamHeaderWithoutDataTimesOutAndRetriesBeforeCommit(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls++
		if calls == 1 {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, "data: {}\n\n")
	})
	shortIdle(s)
	resp, node, err := s.Open(context.Background(), managedRequest(t, "a", "streamGenerateContent"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(data) != "data: {}\n\n" || node.Name != "B" || calls != 2 || findProject(t, s, "a").Switches != 1 {
		t.Fatal("stream pre-body timeout failed", node, calls, err)
	}
}
func TestStreamingIdleAfterOutputEndsWithoutReplay(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls++
		_, _ = io.WriteString(w, "data: {\"text\":\"once\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	shortIdle(s)
	resp, _, err := s.Open(context.Background(), managedRequest(t, "a", "streamGenerateContent"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !errors.Is(err, ErrIdleTimeout) || calls != 1 || strings.Count(string(data), "once") != 1 || findProject(t, s, "a").NodeName != "B" {
		t.Fatal("stream replayed after output", calls, err)
	}
}
func TestHeaderWaitTimeoutRetriesAndNonstreamPartialJSONIsDiscarded(t *testing.T) {
	for _, mode := range []string{"no headers", "partial JSON"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				calls++
				if calls == 1 {
					if mode == "partial JSON" {
						_, _ = io.WriteString(w, `{"partial":`)
						w.(http.Flusher).Flush()
					}
					<-r.Context().Done()
					return
				}
				_, _ = io.WriteString(w, `{"complete":true}`)
			})
			shortIdle(s)
			resp, node, err := s.Open(context.Background(), managedRequest(t, "a", "generateContent"))
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || string(data) != `{"complete":true}` || calls != 2 || node.Name != "B" || findProject(t, s, "a").Switches != 1 {
				t.Fatal("incomplete JSON leaked or timeout did not retry", string(data), node, calls, err)
			}
		})
	}
}
func TestIdleDeadlineResetsOnEveryChunk(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		for range 7 {
			_, _ = io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			select {
			case <-time.After(60 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	})
	shortIdle(s)
	resp, _, err := s.Open(context.Background(), managedRequest(t, "a", "streamGenerateContent"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || len(data) != 7 || findProject(t, s, "a").Switches != 0 {
		t.Fatal("active stream hit an absolute timeout", string(data), err)
	}
}
func TestLegacyTimeoutAndOverrideAreIgnored(t *testing.T) {
	settings := config.DefaultExpressSettings()
	if err := json.Unmarshal([]byte(`{"override_routing":true,"project_id":"obsolete","location":"us-central1","attempt_timeout_seconds":180}`), &settings); err != nil {
		t.Fatal(err)
	}
	wait, stream, total := New(Options{}).timeoutDurations(settings)
	if wait != 600*time.Second || stream != 600*time.Second || total != 1200*time.Second {
		t.Fatal("incorrect timeout defaults", stream, total)
	}
}
