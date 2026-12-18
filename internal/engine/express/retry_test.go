package express

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestAttemptWaitAfter429IsIndependentOfStreamIdle(t *testing.T) {
	var calls atomic.Int32
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(429)
		case 2:
			<-r.Context().Done() // No headers: the old implementation waited for the nonstream deadline here.
		default:
			_, _ = io.WriteString(w, "data: {}\n\n")
		}
	})
	s.timeoutDurations = func(config.ExpressSettings) (time.Duration, time.Duration, time.Duration) {
		return 150 * time.Millisecond, 5 * time.Second, 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, node, err := s.Open(ctx, managedRequest(t, "a", "streamGenerateContent"))
	if err != nil {
		t.Fatal("stream waited for nonstream deadline", err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || calls.Load() != 3 || node.Name != "B" || string(data) != "data: {}\n\n" || findProject(t, s, "a").Switches != 1 {
		t.Fatal("header stall did not time out and retry", node, err)
	}
}

func TestRetryClearsOldErrorButKeepsCodeAndQuota(t *testing.T) {
	var calls atomic.Int32
	secondEntered := make(chan struct{}, 1)
	releaseSecond := make(chan struct{}, 1)
	waiting := make(chan struct{}, 2)
	releaseWait := make(chan struct{}, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"error":{"message":"old quota error"}}`)
			return
		}
		secondEntered <- struct{}{}
		select {
		case <-releaseSecond:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"error":{"message":"new service error"}}`)
	})
	s.wait = func(ctx context.Context, _ time.Duration) error {
		waiting <- struct{}{}
		select {
		case <-releaseWait:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	req := managedRequest(t, "a", "generateContent")
	done := make(chan error, 1)
	go func() { _, _, err := s.Open(ctx, req); done <- err }()
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("request did not reach expected phase")
		}
	}
	await(waiting)
	if !strings.Contains(findProject(t, s, "a").LastError, "old quota error") {
		t.Fatal("backoff should retain its error until a new attempt")
	}
	releaseWait <- struct{}{}
	await(secondEntered)
	project := findProject(t, s, "a")
	if project.LastError != "" || project.LastStatus != 429 || project.Consecutive429 != 1 || project.Attempts != 2 {
		t.Fatal("old error remained or counters/status were reset", project)
	}
	releaseSecond <- struct{}{}
	await(waiting)
	after := findProject(t, s, "a")
	if !strings.Contains(after.LastError, "new service error") || after.LastStatus != 503 {
		t.Fatal("new error did not replace old error", after)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not end")
	}
}

func TestWaitTimeoutEndsAtFirstBodyByte(t *testing.T) {
	for _, action := range []string{"streamGenerateContent", "generateContent"} {
		t.Run(action, func(t *testing.T) {
			s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				select {
				case <-time.After(300 * time.Millisecond):
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "last")
			})
			s.timeoutDurations = func(config.ExpressSettings) (time.Duration, time.Duration, time.Duration) {
				return 150 * time.Millisecond, time.Second, time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			resp, _, err := s.Open(ctx, managedRequest(t, "a", action))
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || string(data) != "firstlast" || findProject(t, s, "a").Attempts != 1 {
				t.Fatal("initial wait deadline cut an active response", err)
			}
		})
	}
}

func TestHeadersAloneDoNotEndAttemptWaitDeadline(t *testing.T) {
	var calls atomic.Int32
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, "data: {}\n\n")
	})
	s.timeoutDurations = func(config.ExpressSettings) (time.Duration, time.Duration, time.Duration) {
		return 150 * time.Millisecond, 5 * time.Second, 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, _, err := s.Open(ctx, managedRequest(t, "a", "streamGenerateContent"))
	if err != nil {
		t.Fatal("headers incorrectly bypassed wait timeout", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if calls.Load() != 2 || findProject(t, s, "a").Switches != 1 {
		t.Fatal("no-body timeout did not retry")
	}
}
