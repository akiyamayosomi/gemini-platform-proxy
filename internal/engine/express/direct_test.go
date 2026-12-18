package express

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestDirectServiceBypassesConfiguredAndEnvironmentProxies(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != "direct-test-key" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect Google authentication")
		}
		if r.URL.Path != "/v1/projects/direct-project/locations/global/publishers/google/models/test:generateContent" {
			t.Error("incorrect global path")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":{"code":429}}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[]}`))
	}))
	defer server.Close()
	settings := config.DefaultExpressSettings()
	settings.Enabled = true
	dialer := &testDialer{fail: true}
	s := New(Options{Endpoint: server.URL, DefaultAPIKey: "direct-test-key", Settings: func() config.ExpressSettings { return settings }, Direct: true, Dialer: dialer})
	defer s.Close()
	s.wait = func(context.Context, time.Duration) error { return nil }
	response, node, err := s.Open(context.Background(), Request{Path: "v1/projects/direct-project/locations/global/publishers/google/models/test:generateContent", Body: payload(t, `{}`)})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(response.Body)
	_ = response.Body.Close()
	if node.Name != "直连" || calls.Load() != 2 || len(dialer.created) != 0 {
		t.Fatalf("direct transport not isolated: calls=%d dialers=%d", calls.Load(), len(dialer.created))
	}
}

func TestSingleAttemptPreserves429ThresholdAndAvoidsDoubleRotation(t *testing.T) {
	var calls atomic.Int32
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":{"code":429}}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[]}`))
	})
	settings.SwitchAfter429 = 2
	var selected []string
	req := Request{SingleAttempt: true, Path: "v1/projects/test-project/locations/global/publishers/google/models/test:generateContent", Body: payload(t, `{}`), OnStart: func(n Node) { selected = append(selected, n.URI) }}
	for attempt := 1; attempt <= 2; attempt++ {
		_, _, err := s.Open(context.Background(), req)
		var failure *UpstreamError
		if !errors.As(err, &failure) || failure.Status != 429 || calls.Load() != int32(attempt) {
			t.Fatal("single network attempt did not return 429")
		}
		state := testProjects(s)[0]
		if attempt == 1 && (state.NodeName != "A" || state.Consecutive429 != 1) {
			t.Fatal(state)
		}
		if attempt == 2 && (state.NodeName != "B" || state.Consecutive429 != 0) {
			t.Fatal(state)
		}
	}
	if err := s.SwitchIfCurrent("test-project", "proxy-a"); err != nil {
		t.Fatal(err)
	}
	if testProjects(s)[0].NodeName != "B" {
		t.Fatal("stale failure rotated twice")
	}
	response, _, err := s.Open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if len(selected) != 3 || selected[0] != "proxy-a" || selected[1] != "proxy-a" || selected[2] != "proxy-b" {
		t.Fatal(selected)
	}
}

func TestSingleAttemptRotatesEveryNon429HTTPFailure(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 408, 413, 422, 429, 500, 502, 503, 504} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"message":"API not enabled","details":[{"reason":"SERVICE_DISABLED"}]}}`)
			})
			req := managedRequest(t, "a", "generateContent")
			req.SingleAttempt = true
			_, node, err := s.Open(context.Background(), req)
			var failure *UpstreamError
			if !errors.As(err, &failure) || failure.Status != status || node.Name != "A" {
				t.Fatalf("node=%+v err=%v", node, err)
			}
			want, switches := "B", uint64(1)
			if status == 429 {
				want, switches = "A", 0
			}
			state := findProject(t, s, "a")
			if state.NodeName != want || state.Switches != switches {
				t.Fatalf("rotation must happen before returning to retry loop: %+v", state)
			}
		})
	}
}

func TestNonStreamingFirstByteCallbackPrecedesFullBody(t *testing.T) {
	first, release := make(chan time.Time, 1), make(chan struct{})
	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":`)
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, `true}`)
	})
	var callbacks atomic.Int32
	req := managedRequest(t, "a", "generateContent")
	req.OnFirstByte = func(at time.Time) { callbacks.Add(1); first <- at }
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		resp, _, err := s.Open(ctx, req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-first:
	case <-ctx.Done():
		close(release)
		t.Fatal("first byte was hidden by non-streaming buffering")
	}
	select {
	case err := <-done:
		close(release)
		t.Fatalf("returned before body complete: %v", err)
	default:
	}
	close(release)
	if err := <-done; err != nil || callbacks.Load() != 1 {
		t.Fatal(err, callbacks.Load())
	}
}
