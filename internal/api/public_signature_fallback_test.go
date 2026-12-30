package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestPublicExpressMissingSignatureRetry(t *testing.T) {
	const missing = `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts. Additional data, function call default_api:context, position 2."}}`
	const terminal = `{"error":{"code":502,"message":"fixture terminal upstream error","status":"UNAVAILABLE","fixtureExtra":{"keep":true}}}`
	const input = `{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"context","id":"call-id","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"context","id":"call-id","response":{"value":2}}}]}],"vendorExtension":{"keep":true}}`

	for _, tc := range []struct {
		name, suffix           string
		code, expectedAttempts int
	}{
		{"stream continues after 429", "/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent", 200, 3},
		{"stream recovers after 3x 502 following patch", "/express/no/v1beta/models/gemini-4-argon:streamGenerateContent", 200, 6},
		{"unadjusted unary stops on 4th 502 after 429", "/express/no/v1beta/models/gemini-4-argon:generateContent", 502, 6},
		{"second missing-signature error is terminal", "/express/yes/v1beta/models/gemini-4-argon:generateContent", 400, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, err := db.Open(filepath.Join(t.TempDir(), "history.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			usage := db.NewUsageStore(database)
			if err := stats.Init(usage); err != nil {
				t.Fatal(err)
			}
			defer stats.Close()
			httpLogs := db.NewHTTPLogStore(database)
			stats.InitHTTPLog(httpLogs)
			defer stats.CloseHTTPLog()
			var calls atomic.Int32
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var raw map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
					t.Errorf("decode upstream request: %v", err)
				}
				var contents []transform.Content
				if err := json.Unmarshal(raw["contents"], &contents); err != nil || len(contents) < 3 {
					t.Errorf("unexpected tool history length: %d, err=%v", len(contents), err)
				} else {
					head := contents[1].Parts[0]
					if head.FunctionCall == nil || head.FunctionCall.ID != "call-id" ||
						(n == 1 && head.ThoughtSignature != "") || (n > 1 && head.ThoughtSignature != transform.SkipThoughtSentinel) {
						t.Errorf("wrong tool call or signature on attempt %d", n)
					}
				}
				if strings.Contains(tc.suffix, "/no/") && string(raw["vendorExtension"]) != `{"keep":true}` {
					t.Error("unadjusted request lost its extension")
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case n == 1 || n == 3 && tc.code == 400:
					w.WriteHeader(400)
					fmt.Fprint(w, missing)
				case n == 2:
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"fixture rate limit"}}`)
				case tc.code == 502 && n >= 3 && n <= 6:
					w.WriteHeader(502)
					fmt.Fprint(w, terminal)
				case tc.expectedAttempts == 6 && tc.code == 200 && n >= 3 && n <= 5:
					w.WriteHeader(502)
					fmt.Fprint(w, terminal)
				case int(n) == tc.expectedAttempts && tc.code == 200:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"fixture success\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":3}}\n\n")
				default:
					t.Error("unexpected extra retry")
					w.WriteHeader(400)
				}
			})
			client := server.Client()
			client.Timeout = 8 * time.Second
			resp, err := client.Do(publicTestRequest("POST", server.URL+tc.suffix, "fixture-project", "fixture-key", strings.NewReader(input)))
			if err != nil {
				t.Fatal(err)
			}
			payload, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != tc.code || int(calls.Load()) != tc.expectedAttempts {
				t.Fatalf("HTTP %d after %d attempts, err=%v, body=%s", resp.StatusCode, calls.Load(), err, payload)
			}
			if tc.code == 200 {
				if !strings.Contains(string(payload), "fixture success") {
					t.Fatal("missing successful streamed response")
				}
				return
			}
			wantSubstr := "fixture terminal upstream error"
			if tc.code == 400 {
				wantSubstr = "Function call is missing a thought_signature"
			}
			var errEnv struct {
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(payload, &errEnv); err != nil || errEnv.Error.Code != tc.code ||
				len(strings.Split(errEnv.Error.Message, " | ")) != 4 ||
				!strings.HasPrefix(errEnv.Error.Message, fmt.Sprintf("HTTP %d | ", tc.code)) ||
				!strings.Contains(errEnv.Error.Message, wantSubstr) {
				t.Fatalf("expected 4-part unified upstream error containing %q, got: %s", wantSubstr, payload)
			}
			server.Close()
			stats.CloseHTTPLog()
			stats.Close()
			page, err := httpLogs.History(1, 10, db.HTTPLogFilter{Scope: db.FailureDiagnosticScope})
			if err != nil || page.Total != 1 || !strings.Contains(page.Items[0].ResponseBody, `"thought_signature_fallback":"skip_thought_signature_validator"`) {
				t.Fatalf("missing failure diagnostic note, rows=%d, err=%v", page.Total, err)
			}
			history, err := usage.History(1, 10)
			if err != nil || len(history.Items) != 1 || !strings.Contains(history.Items[0].ErrorReason, "代理曾自动补签 skip_thought_signature_validator") {
				t.Fatalf("missing request history note, rows=%d, err=%v, reason=%q", len(history.Items), err, func() string {
					if len(history.Items) > 0 {
						return history.Items[0].ErrorReason
					}
					return ""
				}())
			}
		})
	}
}

func TestPublicExpressSignatureFallbackRetriesQueueTimeout(t *testing.T) {
	const nativeInput = `{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"context","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"context","response":{"ok":true}}}]}]}`
	const openAIInput = `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"call-1","type":"function","function":{"name":"context","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call-1","content":"ok"}]}`
	for _, tc := range []struct {
		name, path, body string
	}{
		{"Gemini", "/express/no/cs1/v1beta/models/gemini-4-argon:streamGenerateContent", nativeInput},
		{"OpenAI", "/express/no/cs1/v1/chat/completions", openAIInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				patched := strings.Contains(string(body), transform.SkipThoughtSentinel)
				if patched != (n > 1) {
					t.Errorf("attempt %d patched signature = %t", n, patched)
				}
				w.Header().Set("Content-Type", "application/json")
				switch n {
				case 1:
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts."}}`)
				case 2:
					select {
					case <-r.Context().Done():
					case <-time.After(4 * time.Second):
						t.Error("timed-out upstream attempt was not canceled")
					}
				case 3:
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"fixture quota"}}`)
				case 4:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"recovered after timeout\"}]},\"finishReason\":\"STOP\"}]}\n\n")
				default:
					t.Error("unexpected extra attempt")
					w.WriteHeader(400)
				}
			})
			client := server.Client()
			client.Timeout = 8 * time.Second
			response, err := client.Do(publicTestRequest(http.MethodPost, server.URL+tc.path, "fixture-project", "fixture-key", strings.NewReader(tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || calls.Load() != 4 || !strings.Contains(string(body), "recovered after timeout") {
				t.Fatalf("status=%d attempts=%d err=%v body=%s", response.StatusCode, calls.Load(), err, body)
			}
		})
	}
}
