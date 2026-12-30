package api

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestPublicSafetyReturnsAndEndsNativeAndOpenAIRequests(t *testing.T) {
	for _, mode := range []string{"yes", "no"} {
		for _, tc := range []struct {
			name, suffix, body, want string
			status                   int
		}{
			{"gemini-unary", "/v1beta/models/gemini-4-carbon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, "SAFETY", 200},
			{"gemini-stream", "/v1beta/models/gemini-4-carbon:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, "SAFETY", 200},
			{"gemini-aggregate", "/v1beta/models/" + url.PathEscape("假非流-gemini-4-carbon") + ":streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, "SAFETY", 200},
			{"openai-unary", "/v1/chat/completions", `{"model":"gemini-4-carbon","messages":[{"role":"user","content":"test"}]}`, "content_filter", 200},
			{"openai-stream", "/v1/chat/completions", `{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"test"}]}`, "content_filter", 200},
		} {
			for _, prompt := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/prompt=%t", mode, tc.name, prompt), func(t *testing.T) {
					var calls atomic.Int32
					server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
						_, _ = io.Copy(io.Discard, r.Body)
						calls.Add(1)
						blocked := `{"candidates":[{"finishReason":"SAFETY"}]}`
						if prompt {
							blocked = `{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"blocked"}}`
						}
						if strings.Contains(r.URL.Path, ":streamGenerateContent") {
							w.Header().Set("Content-Type", "text/event-stream")
							fmt.Fprintf(w, "data: %s\n\n", blocked)
						} else {
							fmt.Fprint(w, blocked)
						}
					})
					req, _ := http.NewRequest(http.MethodPost, server.URL+"/express/"+mode+tc.suffix, strings.NewReader(tc.body))
					req.Header.Set("Authorization", "Bearer "+publicTestAccountsToken([]credentialAccount{{ProjectID: "project-a", Key: "key-a"}, {ProjectID: "project-b", Key: "key-b"}}))
					client := server.Client()
					client.Timeout = 3 * time.Second
					resp, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					raw, err := io.ReadAll(resp.Body)
					if err != nil || resp.StatusCode != tc.status || !strings.Contains(string(raw), tc.want) || calls.Load() != 1 {
						t.Fatalf("status=%d attempts=%d readErr=%v body=%s", resp.StatusCode, calls.Load(), err, raw)
					}
					if tc.name == "openai-stream" && !strings.Contains(string(raw), "[DONE]") {
						t.Fatal("OpenAI SSE did not terminate")
					}
					if tc.name == "openai-stream" {
						if gotDone := strings.Count(string(raw), "data: [DONE]"); gotDone != 1 {
							t.Fatalf("expected exactly 1 [DONE] frame, got %d in:\n%s", gotDone, raw)
						}
						if strings.Contains(string(raw), `"finish_reason":"length"`) {
							t.Fatalf("safety stream must not append spurious finish_reason=length frame:\n%s", raw)
						}
					}
				})
			}
		}
	}
}

func TestPublicSafetyAfterOutputEndsWithoutContinuationOrRestart(t *testing.T) {
	for _, openAI := range []bool{false, true} {
		t.Run(fmt.Sprint(openAI), func(t *testing.T) {
			var calls atomic.Int32
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"visible-before-block\"}]}}],\"continuationToken\":\"test-checkpoint\"}\n\n")
				fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"SAFETY\"}]}\n\n")
			})
			path := "/express/no/v1beta/models/gemini-4-carbon:streamGenerateContent"
			body := `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`
			want := "SAFETY"
			if openAI {
				path = "/express/no/v1/chat/completions"
				body = `{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"test"}]}`
				want = "content_filter"
			}
			req := publicTestRequest(http.MethodPost, server.URL+path, "project-a", "key-a", strings.NewReader(body))
			client := server.Client()
			client.Timeout = 3 * time.Second
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil || !strings.Contains(string(raw), "visible-before-block") || !strings.Contains(string(raw), want) || calls.Load() != 1 {
				t.Fatalf("calls=%d err=%v body=%s", calls.Load(), err, raw)
			}
			if openAI && !strings.Contains(string(raw), "[DONE]") {
				t.Fatal("OpenAI SSE did not terminate")
			}
			if openAI && strings.Count(string(raw), "data: [DONE]") != 1 {
				t.Fatalf("expected single [DONE] after mid-stream safety block:\n%s", raw)
			}
		})
	}
}

func TestOpenAIAndGeminiSafetyAccountingPreservesReasonAndIntegrity(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "safety-accounting.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	usage := db.NewUsageStore(database)
	if err := stats.Init(usage); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()

	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		blocked := `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","blockReasonMessage":"policy violation"}}`
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", blocked)
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, blocked)
		}
	})
	client := server.Client()
	client.Timeout = 5 * time.Second

	cases := []struct {
		name, path, body string
		wantHTTP         int
	}{
		{"openai-true-stream", "/express/yes/v1/chat/completions", `{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"test"}]}`, 200},
		{"openai-fake-stream", "/express/yes/v1/chat/completions", `{"model":"gemini-4-carbon-假流式","stream":true,"messages":[{"role":"user","content":"test"}]}`, 200},
		{"openai-unary", "/express/yes/v1/chat/completions", `{"model":"gemini-4-carbon","stream":false,"messages":[{"role":"user","content":"test"}]}`, 200},
		{"gemini-true-stream", "/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, 200},
		{"gemini-fake-stream", "/express/yes/v1beta/models/" + url.PathEscape("gemini-4-carbon-假流式") + ":streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, 200},
		{"gemini-unary", "/express/yes/v1beta/models/gemini-4-carbon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`, 200},
	}

	for _, tc := range cases {
		resp, err := client.Do(publicTestRequest(http.MethodPost, server.URL+tc.path, "proj-safe", "key-safe", strings.NewReader(tc.body)))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.wantHTTP {
			t.Fatalf("%s status=%d, want %d (body=%s)", tc.name, resp.StatusCode, tc.wantHTTP, raw)
		}
		if strings.HasPrefix(tc.name, "openai-") && tc.name != "openai-unary" && tc.wantHTTP == 200 {
			if strings.Count(string(raw), "data: [DONE]") != 1 || strings.Contains(string(raw), `"finish_reason":"length"`) {
				t.Fatalf("%s unexpected OpenAI safety SSE:\n%s", tc.name, raw)
			}
		}
		if tc.name == "openai-unary" && !strings.Contains(string(raw), `"finish_reason":"content_filter"`) {
			t.Fatalf("openai-unary safety expected finish_reason=content_filter, got %s", raw)
		}
	}

	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	history, err := usage.History(1, 20)
	if err != nil || len(history.Items) != len(cases) {
		t.Fatalf("usage history count=%d err=%v, want %d", len(history.Items), err, len(cases))
	}
	for _, item := range history.Items {
		if item.FinishReason != "PROHIBITED_CONTENT" {
			t.Fatalf("expected FinishReason=PROHIBITED_CONTENT, got %q (req=%s err=%q)", item.FinishReason, item.ReqID, item.ErrorReason)
		}
		if item.Integrity != "content_filter" {
			t.Fatalf("expected Integrity=content_filter, got %q (req=%s)", item.Integrity, item.ReqID)
		}
		if strings.Contains(item.ErrorReason, "stream ended without finish reason") {
			t.Fatalf("ErrorReason was overwritten with incomplete stream error: %q", item.ErrorReason)
		}
	}
}
