package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestPublicGeminiCompat_XGoogAPIKeyAuthConflictAndRedaction(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "gemini-compat-diag.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewHTTPLogStore(database)
	stats.InitHTTPLog(store)
	defer stats.CloseHTTPLog()

	var upstreamCalls int
	var seenUpstreamKey, seenUpstreamAuth, seenUpstreamQuery string
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		seenUpstreamKey = r.Header.Get("X-Goog-Api-Key")
		seenUpstreamAuth = r.Header.Get("Authorization")
		seenUpstreamQuery = r.URL.Query().Get("key")
		_, _ = io.Copy(io.Discard, r.Body)
		if seenUpstreamKey == "fail-upstream-key" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad upstream param"}}`)
			return
		}
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"stream-ok\"}]},\"finishReason\":\"STOP\"}]}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"gen-ok"}]},"finishReason":"STOP"}]}`)
	})

	token := publicTestToken("studio-proj", "real-upstream-key")
	otherToken := publicTestToken("other-proj", "other-upstream-key")

	// 1. Standard Gemini GET /models?pageSize=1000 with x-goog-api-key
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/express/no/v1beta/models?pageSize=1000", nil)
	req.Header.Set("x-goog-api-key", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"models/gemini-4-argon"`) {
		t.Fatalf("GET /models via x-goog-api-key failed: %d %s", resp.StatusCode, string(body))
	}

	// 2. generateContent + streamGenerateContent?alt=sse via x-goog-api-key only
	for _, tc := range []struct {
		suffix string
		want   string
	}{
		{"/express/no/v1beta/models/gemini-4-argon:generateContent", "gen-ok"},
		{"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "stream-ok"},
		{"/express/no/v1beta1/publishers/google/models/gemini-4-argon:generateContent", "gen-ok"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+tc.suffix,
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		req.Header.Set("x-goog-api-key", token)
		resp, err := http.DefaultClient.Do(req)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", tc.suffix, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(raw), tc.want) {
			t.Fatalf("%s failed: %d %s", tc.suffix, resp.StatusCode, string(raw))
		}
		if seenUpstreamKey != "real-upstream-key" || seenUpstreamAuth != "" || seenUpstreamQuery != "" {
			t.Fatalf("%s leaked/wrong upstream auth: key=%q auth=%q q=%q", tc.suffix, seenUpstreamKey, seenUpstreamAuth, seenUpstreamQuery)
		}
	}

	// 3. Matching Bearer + x-goog-api-key accepted
	req, _ = http.NewRequest(http.MethodGet, server.URL+"/express/no/v1beta/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-goog-api-key", token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("matching Bearer + x-goog-api-key should succeed, got %d", resp.StatusCode)
	}

	// 4. Conflict & duplicate header checks return standard Gemini 400 JSON
	conflictCases := []struct {
		name    string
		path    string
		headers map[string][]string
	}{
		{"bearer_vs_xgoog", "/express/no/v1beta/models", map[string][]string{"Authorization": {"Bearer " + token}, "X-Goog-Api-Key": {otherToken}}},
		{"xgoog_vs_query", "/express/no/v1beta/models?key=" + url.QueryEscape(otherToken), map[string][]string{"X-Goog-Api-Key": {token}}},
		{"dup_xgoog", "/express/no/v1beta/models", map[string][]string{"X-Goog-Api-Key": {token, token}}},
	}
	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
			for k, vals := range tc.headers {
				for _, v := range vals {
					req.Header.Add(k, v)
				}
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", resp.StatusCode, string(raw))
			}
			var errObj struct {
				Error struct {
					Code    int    `json:"code"`
					Status  string `json:"status"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(raw, &errObj); err != nil || errObj.Error.Code != 400 || errObj.Error.Status != "INVALID_ARGUMENT" || errObj.Error.Message == "" {
				t.Fatalf("expected standard Gemini 400 error body, got: %s", string(raw))
			}
		})
	}

	// 5. Failure diagnostics must redact x-goog-api-key bundle completely
	failToken := publicTestToken("fail-proj", "fail-upstream-key")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	req, _ = http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("x-goog-api-key", failToken)
	resp, err = http.DefaultClient.Do(req)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 from failing upstream, got %d", resp.StatusCode)
	}
	stats.CloseHTTPLog()
	page, err := store.History(1, 10, db.HTTPLogFilter{Scope: db.FailureDiagnosticScope})
	if err != nil || page.Total != 1 {
		t.Fatalf("expected 1 persisted diagnostic entry, got total=%d err=%v", page.Total, err)
	}
	entry := page.Items[0]
	combined := entry.FinalURL + "\n" + entry.RequestHeaders + "\n" + entry.RequestBody + "\n" + entry.ResponseBody
	if !strings.Contains(entry.RequestHeaders, `"X-Goog-Api-Key":"[已脱敏]"`) {
		t.Fatalf("expected redacted X-Goog-Api-Key in diagnostic headers: %s", entry.RequestHeaders)
	}
	for _, secret := range []string{failToken, "fail-upstream-key", "sk-test-key"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("diagnostic log leaked secret %q in %s", secret, combined)
		}
	}
	if upstreamCalls != 4 {
		t.Fatalf("expected 4 upstream calls, got %d", upstreamCalls)
	}
}

func TestPublicGeminiCompat_ModelInfoCountTokensAndCORS(t *testing.T) {
	upstreamCalls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		t.Errorf("metadata/countTokens endpoint should not hit upstream: %s", r.URL.Path)
	})
	token := publicTestToken("meta-proj", "meta-key")

	// 1. CORS OPTIONS includes X-Goog-Api-Key
	optReq, _ := http.NewRequest(http.MethodOptions, server.URL+"/express/no/v1/models", nil)
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatal(err)
	}
	optResp.Body.Close()
	if !strings.Contains(optResp.Header.Get("Access-Control-Allow-Headers"), "X-Goog-Api-Key") {
		t.Fatalf("CORS missing X-Goog-Api-Key: %q", optResp.Header.Get("Access-Control-Allow-Headers"))
	}

	// 2. GET single model info (v1beta pure Gemini & v1 hybrid OpenAI)
	for _, tc := range []struct {
		path       string
		wantStatus int
		wantHybrid bool
	}{
		{"/express/no/v1beta/models/gemini-4-argon", 200, false},
		{"/express/yes/v1/models/gemini-4-argon", 200, true},
		{"/express/yes/v1beta/models/gemini-4-argon-search", 200, false},
		{"/express/no/v1beta/models/gemini-4-argon-search", 404, false},
		{"/express/no/v1beta/models/" + url.PathEscape("抗截断-gemini-4-argon"), 404, false},
		{"/express/no/v1beta/models/does-not-exist", 404, false},
	} {
		req, _ := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
		req.Header.Set("x-goog-api-key", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s: got %d want %d (%s)", tc.path, resp.StatusCode, tc.wantStatus, string(raw))
		}
		if tc.wantStatus == 200 {
			var info map[string]any
			if err := json.Unmarshal(raw, &info); err != nil {
				t.Fatalf("%s invalid json: %v", tc.path, err)
			}
			if _, ok := info["name"].(string); !ok {
				t.Fatalf("%s missing Gemini name field: %s", tc.path, string(raw))
			}
			_, hasID := info["id"]
			if hasID != tc.wantHybrid {
				t.Fatalf("%s hybrid mismatch: hasID=%v want=%v (%s)", tc.path, hasID, tc.wantHybrid, string(raw))
			}
		}
	}

	// 3. Unknown :method rejected with 404
	unkReq, _ := http.NewRequest(http.MethodPost, server.URL+"/express/no/v1beta/models/gemini-4-argon:embedContent", strings.NewReader(`{}`))
	unkReq.Header.Set("x-goog-api-key", token)
	unkResp, err := http.DefaultClient.Do(unkReq)
	if err != nil {
		t.Fatal(err)
	}
	unkResp.Body.Close()
	if unkResp.StatusCode != 404 {
		t.Fatalf("unknown method should return 404, got %d", unkResp.StatusCode)
	}

	// 4. POST :countTokens computes offline tokens without calling upstream or polluting usage_log
	readRunRequests := func() int64 {
		t.Helper()
		r, err := http.Get(server.URL + "/status/data")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var payload struct {
			Run struct {
				Requests int64 `json:"requests"`
			} `json:"run"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		return payload.Run.Requests
	}
	beforeRequests := readRunRequests()

	countBody := `{
		"systemInstruction": {"parts": [{"text": "You are a helpful coding agent."}]},
		"tools": [{"functionDeclarations": [{"name": "read_file", "description": "Read a file", "parametersJsonSchema": {"type": "object", "properties": {"path": {"type": "string"}}}}]}],
		"contents": [
			{"role": "user", "parts": [{"text": "inspect screenshot"}]},
			{"role": "user", "parts": [{"functionResponse": {"name": "screenshot", "response": {"output": "ok"}, "parts": [{"inlineData": {"mimeType": "image/png", "data": "AAAA"}}]}}]}
		]
	}`
	ctReq, _ := http.NewRequest(http.MethodPost, server.URL+"/express/no/v1beta/models/gemini-4-argon:countTokens", strings.NewReader(countBody))
	ctReq.Header.Set("x-goog-api-key", token)
	ctResp, err := http.DefaultClient.Do(ctReq)
	if err != nil {
		t.Fatal(err)
	}
	ctRaw, _ := io.ReadAll(ctResp.Body)
	ctResp.Body.Close()
	if ctResp.StatusCode != 200 {
		t.Fatalf(":countTokens failed: %d %s", ctResp.StatusCode, string(ctRaw))
	}
	var ctOut struct {
		TotalTokens int `json:"totalTokens"`
	}
	if err := json.Unmarshal(ctRaw, &ctOut); err != nil || ctOut.TotalTokens <= 1024 {
		t.Fatalf("expected totalTokens > 1024 (with image in functionResponse.parts), got %s", string(ctRaw))
	}
	if upstreamCalls != 0 {
		t.Fatalf("expected 0 upstream calls, got %d", upstreamCalls)
	}
	if afterRequests := readRunRequests(); afterRequests != beforeRequests {
		t.Fatalf(":countTokens must not pollute public PVP request count: before=%d after=%d", beforeRequests, afterRequests)
	}
}

func TestPublicGeminiCompat_MultimodalToolAndObjectMediaResolution(t *testing.T) {
	for _, mode := range []string{"no", "yes"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			var upstreamBody []byte
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				upstreamBody, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"seen"}]},"finishReason":"STOP"}]}`)
			})
			token := publicTestToken("agent-proj", "agent-key")
			payload := `{
				"systemInstruction": {"parts": [{"text": "system prompt"}]},
				"contents": [
					{"role": "user", "parts": [
						{"text": "check this"},
						{"inlineData": {"mimeType": "image/png", "data": "iVBORw0KGgo="}, "mediaResolution": {"level": "MEDIA_RESOLUTION_HIGH"}}
					]},
					{"role": "model", "parts": [{"functionCall": {"id": "call_1", "name": "capture", "args": {}}, "thoughtSignature": "sig-abc"}]},
					{"role": "user", "parts": [{"functionResponse": {"id": "call_1", "name": "capture", "response": {"output": "captured"}, "parts": [{"inlineData": {"mimeType": "image/jpeg", "data": "/9j/4AAQ"}}]}}]}
				],
				"tools": [{"functionDeclarations": [{"name": "capture", "description": "cap", "parametersJsonSchema": {"type": "object", "properties": {}}}]}],
				"toolConfig": {"functionCallingConfig": {"mode": "VALIDATED"}},
				"generationConfig": {
					"responseMimeType": "application/json",
					"responseJsonSchema": {"type": "object", "properties": {"ok": {"type": "boolean"}}},
					"thinkingConfig": {"includeThoughts": true, "thinkingLevel": "HIGH"}
				}
			}`
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
				server.URL+"/express/"+mode+"/v1beta/models/gemini-4-argon:generateContent",
				strings.NewReader(payload))
			req.Header.Set("x-goog-api-key", token)
			resp, err := http.DefaultClient.Do(req)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(string(raw), "seen") {
				t.Fatalf("mode %s failed: %d %s", mode, resp.StatusCode, string(raw))
			}
			up := string(upstreamBody)
			for _, want := range []string{
				`"MEDIA_RESOLUTION_HIGH"`,
				`"parametersJsonSchema"`,
				`"VALIDATED"`,
				`"responseJsonSchema"`,
				`"/9j/4AAQ"`,
				`"sig-abc"`,
			} {
				if !strings.Contains(up, want) {
					t.Fatalf("mode %s dropped field %s from upstream payload: %s", mode, want, up)
				}
			}
		})
	}
}
