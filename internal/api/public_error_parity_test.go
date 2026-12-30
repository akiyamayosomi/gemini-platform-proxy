package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const parityReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"parity success"}]},"finishReason":"STOP"}]}`

func writeParityResponse(w http.ResponseWriter, embedded, stream bool, status int, body string) {
	if !embedded {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	} else if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", body)
	} else {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}
}

// The carrier must not change the existing policy or discard Google's details.
func TestPublicHTTPAndEmbeddedErrorPolicyParity(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		retry      bool
	}{
		{"invalid-argument", `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Unknown name fixtureField","details":[{"@type":"fixture","value":7}]}}`, 400, false},
		{"unauthenticated", `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"fixture credentials rejected","details":[{"fixtureExtra":true}]}}`, 401, false},
		{"service-disabled", `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"fixture service disabled","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"googleapis.com","reason":"SERVICE_DISABLED"}]}}`, 403, false},
		{"not-found", `{"error":{"code":404,"status":"NOT_FOUND","message":"fixture model missing"}}`, 404, false},
		{"exit-forbidden", `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"fixture exit rejected"}}`, 403, true},
		{"location", `{"error":{"code":400,"status":"FAILED_PRECONDITION","message":"User location is not supported for the API use."}}`, 400, true},
		{"rate-limited", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"fixture quota"}}`, 429, true},
		{"unavailable", `{"error":{"code":503,"status":"UNAVAILABLE","message":"fixture unavailable"}}`, 503, true},
	} {
		for _, stream := range []bool{false, true} {
			for _, embedded := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/embedded=%t", tc.name, stream, embedded), func(t *testing.T) {
					var calls atomic.Int32
					server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
						_, _ = io.Copy(io.Discard, r.Body)
						if calls.Add(1) == 1 || !tc.retry {
							writeParityResponse(w, embedded, stream, tc.status, tc.body)
							return
						}
						writeParityResponse(w, true, stream, 200, parityReply)
					})
					action := "generateContent"
					if stream {
						action = "streamGenerateContent"
					}
					client := server.Client()
					client.Timeout = 5 * time.Second
					resp, err := client.Do(publicTestRequest(http.MethodPost,
						server.URL+"/express/no/v1beta/models/gemini-4-argon:"+action,
						"parity-project", "parity-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					raw, err := io.ReadAll(resp.Body)
					if err != nil {
						t.Fatal(err)
					}
					if tc.retry {
						if calls.Load() != 2 || resp.StatusCode != 200 || !strings.Contains(string(raw), "parity success") {
							t.Fatalf("HTTP %d, calls=%d, body=%s", resp.StatusCode, calls.Load(), raw)
						}
					} else {
						if calls.Load() != 1 || resp.StatusCode != tc.status {
							t.Fatalf("HTTP %d, calls=%d, body=%s", resp.StatusCode, calls.Load(), raw)
						}
						var got struct {
							Error struct {
								Code    int    `json:"code"`
								Status  string `json:"status"`
								Message string `json:"message"`
								Details []any  `json:"details"`
							} `json:"error"`
						}
						var want struct {
							Error struct {
								Status  string `json:"status"`
								Message string `json:"message"`
								Details []any  `json:"details"`
							} `json:"error"`
						}
						if err := json.Unmarshal(raw, &got); err != nil || json.Unmarshal([]byte(tc.body), &want) != nil {
							t.Fatalf("invalid JSON error envelope: err=%v body=%s", err, raw)
						}
						parts := strings.Split(got.Error.Message, " | ")
						if got.Error.Code != tc.status || got.Error.Status != want.Error.Status || len(parts) != 4 ||
							!strings.HasPrefix(parts[0], fmt.Sprintf("HTTP %d", tc.status)) ||
							!strings.Contains(parts[3], want.Error.Message) {
							t.Fatalf("expected 4-part unified error with upstream passthrough, got: %s", raw)
						}
						if len(want.Error.Details) > 0 && len(got.Error.Details) != len(want.Error.Details) {
							t.Fatalf("expected preserved Google details (%d), got %v in %s", len(want.Error.Details), got.Error.Details, raw)
						}
					}
				})
			}
		}
	}
}

func TestPublicHTTPAndEmbeddedProjectCorrectionParity(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprint(embedded), func(t *testing.T) {
			var calls atomic.Int32
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if calls.Add(1) == 1 {
					writeParityResponse(w, embedded, true, 404, `{"error":{"code":404,"status":"NOT_FOUND","message":"missing projects/123456/locations/global/models/test"}}`)
					return
				}
				if !strings.Contains(r.URL.Path, "/projects/123456/locations/global/") {
					t.Errorf("project not corrected: %s", r.URL.Path)
				}
				writeParityResponse(w, true, true, 200, parityReply)
			})
			client := server.Client()
			client.Timeout = 3 * time.Second
			resp, err := client.Do(publicTestRequest(http.MethodPost,
				server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent",
				"supplied-project", "parity-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil || calls.Load() != 2 || !strings.Contains(string(raw), "parity success") {
				t.Fatalf("calls=%d, err=%v, body=%s", calls.Load(), err, raw)
			}
		})
	}
}

func TestPublicEmbeddedMissingSignatureThen429(t *testing.T) {
	const input = `{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"context","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"context","response":{"ok":true}}}]}]}`
	var calls atomic.Int32
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		n := calls.Add(1)
		if strings.Contains(string(raw), "skip_thought_signature_validator") != (n > 1) {
			t.Errorf("wrong signature patch on attempt %d", n)
		}
		switch n {
		case 1:
			writeParityResponse(w, true, true, 400, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts."}}`)
		case 2:
			writeParityResponse(w, true, true, 429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"fixture quota"}}`)
		default:
			writeParityResponse(w, true, true, 200, parityReply)
		}
	})
	client := server.Client()
	client.Timeout = 5 * time.Second
	resp, err := client.Do(publicTestRequest(http.MethodPost,
		server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent",
		"parity-project", "parity-key", strings.NewReader(input)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || calls.Load() != 3 || !strings.Contains(string(raw), "parity success") {
		t.Fatalf("calls=%d, err=%v, body=%s", calls.Load(), err, raw)
	}
}

func TestPublicEmbeddedErrorAfterOutputDoesNotRestartRequest(t *testing.T) {
	for _, status := range []int{400, 404, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				request, _ := io.ReadAll(r.Body)
				n := calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"visible-prefix\"}]}}],\"continuationToken\":\"parity-checkpoint\"}\n\n")
					fmt.Fprintf(w, "data: {\"error\":{\"code\":%d,\"message\":\"fixture error for projects/123456/locations/global/models/test\"}}\n\n", status)
					return
				}
				if status != 503 || !strings.Contains(string(request), `"continuationToken":"parity-checkpoint"`) || !strings.Contains(r.URL.Path, "/projects/supplied-project/") {
					t.Errorf("unexpected restart or project correction: status=%d path=%s", status, r.URL.Path)
				}
				fmt.Fprintf(w, "data: %s\n\n", parityReply)
			})
			client := server.Client()
			client.Timeout = 3 * time.Second
			resp, err := client.Do(publicTestRequest(http.MethodPost,
				server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent",
				"supplied-project", "parity-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			wantCalls := int32(1)
			want := "fixture error"
			if status == 503 {
				wantCalls, want = 2, "parity success"
			}
			if err != nil || calls.Load() != wantCalls || !strings.Contains(string(raw), "visible-prefix") || !strings.Contains(string(raw), want) {
				t.Fatalf("calls=%d err=%v body=%s", calls.Load(), err, raw)
			}
		})
	}
}
