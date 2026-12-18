package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestToolStreamNamelessFragmentsDeliverBeforeFinish(t *testing.T) {
	for _, endpoint := range []string{"gemini", "openai"} {
		t.Run(endpoint, func(t *testing.T) {
			prefixSeen := make(chan struct{})
			var release sync.Once
			unblock := func() { release.Do(func() { close(prefixSeen) }) }
			defer unblock()
			fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				vars := variablesOf(t, body)
				name := syntheticToolNameFrom(t, vars)
				if name == "" {
					t.Error("missing synthetic tool")
				}
				send := func(fc map[string]any, finish string) {
					cand := map[string]any{"index": 0, "content": map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": fc}}}}
					if finish != "" {
						cand["finishReason"] = finish
					}
					b, _ := json.Marshal(map[string]any{"candidates": []any{cand}})
					_, _ = fmt.Fprint(w, string(b))
					w.(http.Flusher).Flush()
				}
				send(map[string]any{"name": name}, "")
				send(map[string]any{"args": `{"content":"第一段`}, "")
				select {
				case <-prefixSeen:
				case <-r.Context().Done():
					return
				case <-time.After(2 * time.Second):
					t.Error("client did not receive prefix before upstream finish")
					return
				}
				send(map[string]any{"args": `，结尾"}`}, "STOP")
			}, func(c *config.AppConfig) { c.StreamHeartbeatSeconds = 0 })
			url := fx.server.URL + "/v1beta/models/抗截断-gemini-4-argon:streamGenerateContent"
			body := `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
			if endpoint == "openai" {
				url = fx.server.URL + "/v1/chat/completions"
				body = `{"model":"抗截断-gemini-4-argon","messages":[{"role":"user","content":"hello"}],"stream":true}`
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-test-key")
			response, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Fatal(e)
			}
			defer response.Body.Close()
			reader := bufio.NewReader(response.Body)
			var received strings.Builder
			for {
				line, err := reader.ReadString('\n')
				received.WriteString(line)
				if strings.Contains(received.String(), "第一段") {
					unblock()
				}
				if err != nil {
					if err != io.EOF {
						t.Fatal(err)
					}
					break
				}
			}
			got := received.String()
			if !strings.Contains(got, "第一段") || !strings.Contains(got, "，结尾") || strings.Contains(got, "without finish reason") || strings.Contains(got, "vertex_emit_") {
				t.Fatal(got)
			}
		})
	}
}

func TestManualCancelBeforeFirstByteIsRecordedAsCanceled(t *testing.T) {
	stats.Close()
	store, e := db.NewMemoryStore()
	if e != nil {
		t.Fatal(e)
	}
	stats.Init(store)
	t.Cleanup(func() { stats.Close(); _ = store.Close() })
	started, ended := make(chan struct{}), make(chan struct{})
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(ended)
	}, func(c *config.AppConfig) { c.StreamHeartbeatSeconds = 0 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", fx.server.URL+"/v1beta/models/抗截断-gemini-4-argon:streamGenerateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Authorization", "Bearer sk-test-key")
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() {
		resp, _ := http.DefaultClient.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not stop")
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream kept running")
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		history, err := store.History(1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(history.Items) > 0 {
			row := history.Items[0]
			if row.StatusCode != 499 || row.ErrorReason != "client canceled request" || row.Integrity != "canceled" {
				t.Fatalf("wrong cancellation record: %+v", row)
			}
			if row.ToolTransportAudit == "" {
				t.Fatal("tool audit not persisted")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("usage record did not arrive")
}
