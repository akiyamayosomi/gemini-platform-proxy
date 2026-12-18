package express

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestExpressFirstDataProgressHeadersStreamingStagingAndErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		stream bool
	}{{200, true}, {200, false}, {429, true}} {
		t.Run(fmt.Sprint(tc.status, tc.stream), func(t *testing.T) {
			stats.Close()
			store, err := db.NewMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			stats.Init(store)
			t.Cleanup(func() { stats.Close(); _ = store.Close() })
			stats.StartReq("parent", "model", "", "", true)
			head, first, wrote, finish := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			var firstOnce, finishOnce sync.Once
			releaseFirst := func() { firstOnce.Do(func() { close(first) }) }
			releaseFinish := func() { finishOnce.Do(func() { close(finish) }) }
			defer releaseFirst()
			defer releaseFinish()
			s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				w.(http.Flusher).Flush()
				close(head)
				select {
				case <-first:
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "{")
				w.(http.Flusher).Flush()
				close(wrote)
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "}")
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			requestBody := payload(t, `{"contents":[]}`)
			action := "generateContent"
			if tc.stream {
				action = "streamGenerateContent"
			}
			type opened struct {
				response *http.Response
				err      error
			}
			result := make(chan opened, 1)
			go func() {
				r, _, err := s.Open(ctx, Request{SingleAttempt: true, RequestID: "parent/race", ProgressRequestID: "parent", Path: "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:" + action, Model: "gemini-test", Action: action, Body: requestBody})
				result <- opened{r, err}
			}()
			select {
			case <-head:
			case <-time.After(2 * time.Second):
				t.Fatal("no response headers")
			}
			wait := func(wantActive, wantFirst int) {
				t.Helper()
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					p := stats.UpstreamProgressFor("parent")
					if p.Tracking && p.Active == wantActive && p.FirstData == wantFirst && p.ExpressFirstData == wantFirst && p.ExpressActive == wantActive {
						return
					}
					time.Sleep(2 * time.Millisecond)
				}
				t.Fatal("incorrect progress", stats.UpstreamProgressFor("parent"))
			}
			if tc.status == 200 {
				wait(1, 0)
			} else {
				wait(0, 0)
			}
			releaseFirst()
			select {
			case <-wrote:
			case <-time.After(2 * time.Second):
				t.Fatal("body prefix not sent")
			}
			if tc.status == 200 {
				wait(1, 1)
			} else {
				wait(0, 0)
			}
			releaseFinish()
			var out opened
			select {
			case out = <-result:
			case <-time.After(2 * time.Second):
				t.Fatal("Open not completed")
			}
			if tc.status == 200 {
				if out.err != nil || out.response == nil {
					t.Fatal(out.err)
				}
				_, err := io.ReadAll(out.response.Body)
				_ = out.response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
			} else if out.err == nil {
				t.Fatal("429 was accepted")
			}
			wait(0, 0)
		})
	}
}
