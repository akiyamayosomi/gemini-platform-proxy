package api

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicBadRequestReturnsDetailsAndClosesAllResponseModes(t *testing.T) {
	const detail = `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Unknown name fixture_field. fixture explanation.","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"fixture_field","description":"fixture explanation"}]}]}}`
	for _, mode := range []string{"yes", "no"} {
		for _, tc := range []struct{ name, path, body string }{
			{"native-unary", "/v1beta/models/gemini-4-argon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
			{"native-stream", "/v1beta/models/gemini-4-argon:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
			{"native-aggregate", "/v1beta/models/" + url.PathEscape("假非流-gemini-4-argon") + ":streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
			{"openai-unary", "/v1/chat/completions", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`},
			{"openai-stream", "/v1/chat/completions", `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`},
		} {
			for _, embedded := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/embedded=%t", mode, tc.name, embedded), func(t *testing.T) {
					var calls atomic.Int32
					server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
						_, _ = io.Copy(io.Discard, r.Body)
						calls.Add(1)
						writeParityResponse(w, embedded, strings.Contains(r.URL.Path, ":streamGenerateContent"), 400, detail)
					})
					client := server.Client()
					client.Timeout = 3 * time.Second
					resp, err := client.Do(publicTestRequest(http.MethodPost,
						server.URL+"/express/"+mode+tc.path, "fixture-project", "fixture-key", strings.NewReader(tc.body)))
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					raw, err := io.ReadAll(resp.Body)
					if err != nil || calls.Load() != 1 || !strings.Contains(string(raw), "Unknown name fixture_field") || !strings.Contains(string(raw), "fixture explanation") {
						t.Fatalf("status=%d attempts=%d err=%v body=%s", resp.StatusCode, calls.Load(), err, raw)
					}
					if resp.StatusCode != 400 && !(resp.StatusCode == 200 && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")) {
						t.Fatalf("wrong error transport: status=%d body=%s", resp.StatusCode, raw)
					}
					if strings.HasPrefix(tc.name, "native-") && (!strings.Contains(string(raw), "fieldViolations") || !strings.Contains(string(raw), `"code":400`)) {
						t.Fatalf("lost Google structured error: %s", raw)
					}
				})
			}
		}
	}
}
