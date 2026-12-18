package diagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDiagnosticBlacklistRedactsCredentialsAndChatWhilePreservingConfigAndErrors(t *testing.T) {
	raw := `{
		"stream": true,
		"model": "gemini-4-carbon",
		"generationConfig": {
			"temperature": 0.8,
			"maxOutputTokens": 65536,
			"thinkingConfig": {"thinkingLevel": "HIGH"},
			"imageConfig": {"aspectRatio": "16:9", "imageSize": "8K"},
			"responseModalities": ["TEXT", "IMAGE"],
			"responseSchema": {"type": "object", "properties": {"answer": {"type": "string"}}}
		},
		"tools": [{"functionDeclarations": [{"name": "search_docs", "description": "search docs", "parameters": {"type": "object", "properties": {"query": {"type": "string"}}}}]}],
		"messages": [
			{"role": "user", "content": "user-private-prompt"},
			{"role": "assistant", "extra_content": {"google": {"thought_signature": "private-openai-extra-sig"}}, "tool_calls": [{"id": "vtx4.secretSignature", "extra_content": {"google": {"thought_signature": "private-tool-extra-sig"}}, "function": {"name": "search_docs", "arguments": {"query": "private-tool-args"}}}]}
		],
		"contents": [
			{"role": "user", "parts": [{"text": "gemini-private-prompt"}, {"inlineData": {"mimeType": "image/png", "data": "iVBORw0KGgoAAAANSUhEUgAAAAUA"}}]},
			{"role": "model", "parts": [{"thought": true, "text": "private-chain-of-thought"}, {"functionResponse": {"name": "search_docs", "response": {"result": "private-tool-output"}}}]}
		],
		"thoughtSignature": "private-thought-signature",
		"continuationToken": "private-continuation-token"
	}`
	r := httptest.NewRequest("POST", "/express/yes/cs120/v1/chat/completions?key=client-secret&alt=sse&trace_tag=debug-42", nil)
	r.Header.Set("Authorization", "Bearer auth-secret")
	r.Header.Set("Cookie", "cookie-secret")
	r.Header.Set("User-Agent", "deepseek-harness/0.3.0-rc.1")
	r.Header.Set("X-Goog-Api-Client", "google-genai-sdk/3.6.1 gl-node/v24.22.3")
	r, d := Attach(r)
	InboundBody(r.Context(), []byte(raw))

	const attemptCount = 3
	for i := 0; i < attemptCount; i++ {
		up, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/projects/my-debug-project/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent?alt=sse", strings.NewReader(raw))
		up.Header.Set("X-Goog-Api-Key", "upstream-secret")
		up.Header.Set("User-Agent", "Mozilla/5.0 Chrome/158.0.0.0")
		up.Header.Set("Sec-CH-UA", `"Not;A=Brand";v="99", "Chromium";v="158", "Google Chrome";v="158"`)
		up, a := StartAttempt(up.Context(), up, "express", "protocol://password@proxy.test", i%2)
		if i != attemptCount-1 {
			a.Response(&http.Response{StatusCode: 429, Proto: "HTTP/2.0"}, nil)
			continue
		}
		a.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)
		errJSON := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid value at generationConfig.temperature with key upstream-secret and AIzaRealGoogleKey1234567890"}}`
		body := a.WatchBody(up.Context(), io.NopCloser(strings.NewReader(errJSON)))
		_, _ = io.Copy(io.Discard, body)
		_ = body.Close()
		a.Body(int64(len(errJSON)), a.data.StartedAt, errors.New("unexpected EOF: key=embedded-secret"))
	}
	Finalize(r.Context(), false, 400, "MALFORMED_FUNCTION_CALL", "incomplete", 38977, false)
	entry, ok := d.Failure(400, nil)
	if !ok || entry.Status != 400 {
		t.Fatalf("missing failure: %+v", entry)
	}

	combined := entry.Path + "\n" + entry.Headers + "\n" + entry.Body + "\n" + entry.Details
	for _, forbidden := range []string{
		"client-secret", "auth-secret", "cookie-secret", "upstream-secret", "AIzaRealGoogleKey1234567890",
		"password@proxy", "user-private-prompt", "gemini-private-prompt", "private-chain-of-thought",
		"vtx4.secretSignature", "private-tool-args", "private-tool-output",
		"private-thought-signature", "private-openai-extra-sig", "private-tool-extra-sig",
		"private-continuation-token", "iVBORw0KGgoAAAANSUhEUgAAAAUA",
	} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("found an unsanitized sensitive value %q in:\n%s", forbidden, combined)
		}
	}

	for _, expected := range []string{
		`/express/yes/cs120/v1/chat/completions`,
		`/v1/projects/my-debug-project/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent`,
		`"alt":"sse"`,
		`"trace_tag":"debug-42"`,
		`"Authorization":"[已脱敏]"`,
		`"Cookie":"[已脱敏]"`,
		`"X-Goog-Api-Key":"[已脱敏]"`,
		`"User-Agent":"deepseek-harness/0.3.0-rc.1"`,
		`"X-Goog-Api-Client":"google-genai-sdk/3.6.1 gl-node/v24.22.3"`,
		`"aspectRatio":"16:9"`,
		`"imageSize":"8K"`,
		`"search_docs"`,
		`"thoughtSignature":"[已脱敏]"`,
		`"thought_signature":"[已脱敏]"`,
		`"continuationToken":"[已脱敏]"`,
		`"[聊天内容已脱敏]"`,
		`"[媒体数据已省略]"`,
		`"arena_encoded_id":true`,
		`"INVALID_ARGUMENT"`,
		`Invalid value at generationConfig.temperature`,
	} {
		if !strings.Contains(combined, expected) {
			t.Fatalf("missing retained diagnostic field %s in:\n%s", expected, combined)
		}
	}
}

func TestOnlyAbnormalFinalOutcomeGetsDiagnostic(t *testing.T) {
	r, d := Attach(httptest.NewRequest("POST", "/express/no/v1/chat/completions", nil))
	Finalize(r.Context(), true, 200, "STOP", "complete", 1, false)
	if _, ok := d.Failure(200, nil); ok {
		t.Fatal("normal completion should not be recorded")
	}
	Finalize(r.Context(), true, 200, "SAFETY", "content_filter", 2, true)
	if entry, ok := d.Failure(200, nil); !ok || entry.Status != 200 || !strings.Contains(entry.Details, "SAFETY") {
		t.Fatalf("safety frame in HTTP 200 was not recorded: %+v", entry)
	}
}

func TestDiagnosticRedactsVX1CredentialBundles(t *testing.T) {
	for _, secretToken := range []string{
		"vxe1.SuperSecretEncryptedBundlePayload_1234567890",
		"vx1.SuperSecretBundlePayload_1234567890",
		"vpriv1.SuperSecretServerPrivateKeyScalar_1234567890",
	} {
		if got := RedactText("failed with " + secretToken + " in query"); strings.Contains(got, secretToken) || !strings.Contains(got, hidden) {
			t.Fatalf("RedactText failed to scrub token %q: %q", secretToken, got)
		}
	}
	for _, shortSecret := range []string{"vxe1.short", "vx1.short", "vpriv1.short"} {
		if got := RedactText(shortSecret); got != hidden {
			t.Fatalf("RedactText failed to scrub short secret %q: %q", shortSecret, got)
		}
	}
	pubToken := "vpub1.BPublicUncompressedPointKeyMaterial_1234567890"
	if got := RedactText("using public key " + pubToken); !strings.Contains(got, pubToken) {
		t.Fatalf("public key vpub1. should not be treated as a secret in free text: %q", got)
	}

	vx1Token := "vxe1.SuperSecretBundlePayload_1234567890"
	privToken := "vpriv1.ServerPrivateScalarMaterial_1234567890"
	raw := `{"` + vx1Token + `":"val","model":"` + vx1Token + `","role":"user","text":"contains ` + vx1Token + `"}`
	r := httptest.NewRequest("POST", "/"+vx1Token+"/v1/chat/completions?bundle="+vx1Token+"&"+vx1Token+"=1", nil)
	r.Header.Set("Authorization", "Bearer "+vx1Token)
	r.Header.Set("Content-Type", privToken)
	r.Header.Set(vx1Token, "secret-header")
	r, d := Attach(r)
	InboundBody(r.Context(), []byte(raw))
	up, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/projects/p/locations/"+vx1Token+"/publishers/google/models/gemini-4-carbon:generateContent", strings.NewReader(raw))
	up.Header.Set("X-Bundle", privToken)
	_, a := StartAttempt(up.Context(), up, "express", "socks5://"+vx1Token+"@proxy.test", 0)
	a.Response(&http.Response{StatusCode: 500, Proto: "HTTP/2.0", Header: http.Header{"X-Echo": {vx1Token, privToken}}}, nil)
	Finalize(r.Context(), false, 500, "OTHER", "integrity-"+vx1Token+"-"+privToken, 7, false)

	entry, ok := d.Failure(500, nil)
	if !ok {
		t.Fatal("expected failure diagnostic")
	}
	combined := entry.Path + entry.Headers + entry.Body + entry.Details
	for _, forbidden := range []string{vx1Token, privToken, "vxe1.", "vpriv1."} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("secret %q leaked into diagnostic entry: %s", forbidden, combined)
		}
	}
}

func TestDiagnosticLazyParsingAndSliceIsolation(t *testing.T) {
	buf := []byte(`{"stream":true,"model":"gemini-4-carbon","generationConfig":{"temperature":0.7}}`)
	r := httptest.NewRequest("POST", "/express/no/v1/chat/completions?alt=sse", nil)
	r.Header.Set("Authorization", "Bearer original-secret")
	r, d := Attach(r)
	r.Header.Del("Authorization")

	InboundBody(r.Context(), buf)
	copy(buf, bytes.Repeat([]byte("X"), len(buf)))

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			up, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/models/gemini-4-carbon:streamGenerateContent", strings.NewReader(`{"stream":true}`))
			_, a := StartAttempt(up.Context(), up, "express", "socks5://proxy.test", 0)
			a.Response(&http.Response{StatusCode: 200, Proto: "HTTP/2.0"}, nil)
			wb := a.WatchBody(up.Context(), io.NopCloser(strings.NewReader("chunk-1-chunk-2")))
			var chunk [4]byte
			for {
				_, err := wb.Read(chunk[:])
				if err != nil {
					break
				}
			}
			_ = wb.Close()
		}()
	}
	wg.Wait()

	Finalize(r.Context(), false, 502, "OTHER", "incomplete", 42, false)
	entry, ok := d.Failure(502, nil)
	if !ok {
		t.Fatal("expected failure entry")
	}
	var hdrObj map[string]any
	if err := json.Unmarshal([]byte(entry.Headers), &hdrObj); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entry.Headers, "Authorization") || strings.Contains(entry.Headers, "original-secret") {
		t.Fatalf("captured header lost or leaked: %s", entry.Headers)
	}
	if !strings.Contains(entry.Body, `"temperature":0.7`) || !strings.Contains(entry.Body, `"gemini-4-carbon"`) {
		t.Fatalf("lazy body snapshot was corrupted by caller mutation: %s", entry.Body)
	}
	if !strings.Contains(entry.Details, `"body_bytes":15`) {
		t.Fatalf("atomic observedBody bytes mismatch: %s", entry.Details)
	}
}
