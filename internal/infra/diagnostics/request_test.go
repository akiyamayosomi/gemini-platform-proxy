package diagnostics

import (
	"bytes"
	"compress/gzip"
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

func TestDiagnosticTransparentGzipOutboundBodyAndFallback(t *testing.T) {
	rawJSON := `{
		"model": "gemini-4-carbon",
		"generationConfig": {
			"temperature": 0.65,
			"thinkingConfig": {"thinkingLevel": "HIGH"}
		},
		"contents": [
			{"role": "user", "parts": [{"text": "super-secret-user-prompt-` + strings.Repeat("abcdef", 400) + `"}, {"inlineData": {"mimeType": "image/png", "data": "iVBORw0KGgoAAAANSUhEUgAAAAUA"}}]}
		],
		"thoughtSignature": "secret-sig-value"
	}`

	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(rawJSON)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	gzBytes := gzBuf.Bytes()

	r := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	r, d := Attach(r)

	up, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/projects/p/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent", bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatal(err)
	}
	up.ContentLength = int64(len(gzBytes))
	up.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(gzBytes)), nil
	}
	up.Header.Set("Content-Type", "application/json")
	up.Header.Set("Content-Encoding", "gzip")
	up.Header.Set("X-Goog-Api-Key", "upstream-secret-key")

	_, a := StartAttempt(up.Context(), up, "express", "direct", 0)
	a.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)

	// 顺便测试损坏的 gzip 魔数分段平滑降级，不 panic 且不影响其他段解析。
	corruptGzip := []byte{0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef, 0x00, 0x01, 0x02}
	upCorrupt, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/projects/p/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent", bytes.NewReader(corruptGzip))
	if err != nil {
		t.Fatal(err)
	}
	upCorrupt.ContentLength = int64(len(corruptGzip))
	upCorrupt.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(corruptGzip)), nil
	}
	upCorrupt.Header.Set("Content-Encoding", "gzip")
	_, aCorrupt := StartAttempt(upCorrupt.Context(), upCorrupt, "express", "direct", 1)
	aCorrupt.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)

	// 让最近一次 attempt 仍指向有效 gzip 的 attempt 以便校验 headers & content_length。
	upLast, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/projects/p/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent", bytes.NewReader(gzBytes))
	upLast.ContentLength = int64(len(gzBytes))
	upLast.Header.Set("Content-Type", "application/json")
	upLast.Header.Set("Content-Encoding", "gzip")
	upLast.Header.Set("X-Goog-Api-Key", "upstream-secret-key")
	_, aLast := StartAttempt(upLast.Context(), upLast, "express", "direct", 0)
	aLast.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)

	Finalize(r.Context(), false, 400, "OTHER", "bad_request", 99, false)
	entry, ok := d.Failure(400, nil)
	if !ok {
		t.Fatal("expected failure diagnostic entry")
	}

	var details struct {
		Attempts []struct {
			Headers       map[string]any `json:"headers"`
			ContentLength int64          `json:"content_length"`
		} `json:"attempts"`
		OutboundBodyShapes map[string]any `json:"outbound_body_shapes"`
	}
	if err := json.Unmarshal([]byte(entry.Details), &details); err != nil {
		t.Fatalf("unmarshal details: %v\n%s", err, entry.Details)
	}
	if len(details.Attempts) != 1 {
		t.Fatalf("attempts len = %d, want 1", len(details.Attempts))
	}
	if got := details.Attempts[0].Headers["Content-Encoding"]; got != "gzip" {
		t.Fatalf("attempt Content-Encoding = %v, want gzip", got)
	}
	if got := details.Attempts[0].ContentLength; got != int64(len(gzBytes)) {
		t.Fatalf("attempt content_length = %d, want compressed len %d (raw len %d)", got, len(gzBytes), len(rawJSON))
	}

	seg0JSON, err := json.Marshal(details.OutboundBodyShapes["0"])
	if err != nil {
		t.Fatal(err)
	}
	seg0Text := string(seg0JSON)
	for _, want := range []string{
		`"model":"gemini-4-carbon"`,
		`"temperature":0.65`,
		`"thinkingLevel":"HIGH"`,
		`"[聊天内容已脱敏]"`,
		`"[媒体数据已省略]"`,
		`"thoughtSignature":"[已脱敏]"`,
	} {
		if !strings.Contains(seg0Text, want) {
			t.Fatalf("segment 0 outbound shape missing %s: %s", want, seg0Text)
		}
	}
	for _, forbidden := range []string{"super-secret-user-prompt", "iVBORw0KGgoAAAANSUhEUgAAAAUA", "secret-sig-value", "upstream-secret-key"} {
		if strings.Contains(entry.Details, forbidden) {
			t.Fatalf("sensitive value %q leaked into details: %s", forbidden, entry.Details)
		}
	}

	// 损坏的 gzip 段平滑降级为 incomplete 标记。
	seg1, ok := details.OutboundBodyShapes["1"].(map[string]any)
	if !ok || seg1["incomplete"] != true {
		t.Fatalf("corrupt gzip segment should gracefully fall back to incomplete shape, got: %#v", details.OutboundBodyShapes["1"])
	}
}

func TestDiagnosticSizeLimitFoldAndTruncate(t *testing.T) {
	t.Cleanup(func() { SetMaxEntryKB(DefaultMaxEntryKB) })

	if MaxEntryKB() != DefaultMaxEntryKB {
		t.Fatalf("default MaxEntryKB = %d, want %d", MaxEntryKB(), DefaultMaxEntryKB)
	}

	// 构造含 60 条对话消息的大入站与出站请求体。
	var msgs []map[string]any
	for i := range 60 {
		msgs = append(msgs, map[string]any{
			"role": "user",
			"metadata": map[string]any{
				"index": i,
				"tag":   "turn-" + strings.Repeat("abcdefghij", 20),
			},
			"content": "private-chat",
		})
	}
	payloadBytes, err := json.Marshal(map[string]any{
		"model":    "gemini-4-carbon",
		"messages": msgs,
	})
	if err != nil {
		t.Fatal(err)
	}

	buildFailure := func(maxKB int) Entry {
		SetMaxEntryKB(maxKB)
		r := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
		r, d := Attach(r)
		InboundBody(r.Context(), payloadBytes)
		up, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://example.test/v1/models/gemini-4-carbon:generateContent", bytes.NewReader(payloadBytes))
		up.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payloadBytes)), nil }
		_, a := StartAttempt(up.Context(), up, "express", "direct", 0)
		a.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)
		errJSON := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"core upstream error must survive"}}`
		wb := a.WatchBody(up.Context(), io.NopCloser(strings.NewReader(errJSON)))
		_, _ = io.Copy(io.Discard, wb)
		_ = wb.Close()
		Finalize(r.Context(), false, 400, "OTHER", "bad_request", 1234, false)
		entry, ok := d.Failure(400, nil)
		if !ok {
			t.Fatal("expected failure entry")
		}
		return entry
	}

	// 1. maxKB=0 不限制：保留全部 60 项。
	unlimited := buildFailure(0)
	if !strings.Contains(unlimited.Body, `"index":30`) {
		t.Fatalf("unlimited entry should preserve middle array element")
	}

	// 2. 适中上限（16KB）：触发结构折叠（>8 项保留前3+后3+"[已省略 N 项]"），核心 attempts 与上游错误完整保留。
	folded := buildFailure(16)
	totalFolded := len(folded.Path) + len(folded.Headers) + len(folded.Body) + len(folded.Details)
	if totalFolded > 16*1024 {
		t.Fatalf("folded entry bytes=%d exceeded 16KB", totalFolded)
	}
	if !strings.Contains(folded.Body, "[已省略 54 项]") {
		t.Fatalf("expected folded array marker in body: %s", folded.Body)
	}
	if !strings.Contains(folded.Details, "core upstream error must survive") {
		t.Fatalf("upstream error was lost in folded details: %s", folded.Details)
	}
	var bodyCheck, detailsCheck map[string]any
	if err := json.Unmarshal([]byte(folded.Body), &bodyCheck); err != nil {
		t.Fatalf("folded Body is not valid JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(folded.Details), &detailsCheck); err != nil {
		t.Fatalf("folded Details is not valid JSON: %v", err)
	}

	// 3. 极小上限（2KB）含多字节中文键名：触发 outbound_body_shapes 与 Body 截断为合法 JSON 对象，且不切坏 UTF-8。
	var chineseFields = map[string]any{"model": "gemini-4-carbon"}
	for i := range 80 {
		chineseFields["中文参数说明_"+string(rune('A'+i%26))+strings.Repeat("测", 15)] = strings.Repeat("试", 25)
	}
	cnPayload, _ := json.Marshal(chineseFields)
	SetMaxEntryKB(2)
	r2 := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	r2, d2 := Attach(r2)
	InboundBody(r2.Context(), cnPayload)
	up2, _ := http.NewRequestWithContext(r2.Context(), http.MethodPost, "https://example.test/v1/models/gemini-4-carbon:generateContent", bytes.NewReader(cnPayload))
	up2.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(cnPayload)), nil }
	_, a2 := StartAttempt(up2.Context(), up2, "express", "direct", 0)
	a2.Response(&http.Response{StatusCode: 500, Proto: "HTTP/2.0"}, nil)
	wb2 := a2.WatchBody(up2.Context(), io.NopCloser(strings.NewReader(`{"error":{"code":500,"status":"INTERNAL","message":"keep-me"}}`)))
	_, _ = io.Copy(io.Discard, wb2)
	_ = wb2.Close()
	Finalize(r2.Context(), false, 500, "OTHER", "internal", 5678, false)

	slimEntry, ok := d2.Failure(500, nil)
	if !ok {
		t.Fatal("expected slim entry")
	}
	totalSlim := len(slimEntry.Path) + len(slimEntry.Headers) + len(slimEntry.Body) + len(slimEntry.Details)
	if totalSlim > 2*1024 {
		t.Fatalf("slim entry bytes=%d exceeded 2KB", totalSlim)
	}
	var slimBody map[string]any
	if err := json.Unmarshal([]byte(slimEntry.Body), &slimBody); err != nil {
		t.Fatalf("slim Body is not valid JSON: %v\n%s", err, slimEntry.Body)
	}
	if slimBody["truncated"] != true {
		t.Fatalf("expected truncated body object, got: %v", slimBody)
	}
	var slimDetails map[string]any
	if err := json.Unmarshal([]byte(slimEntry.Details), &slimDetails); err != nil {
		t.Fatalf("slim Details is not valid JSON: %v\n%s", err, slimEntry.Details)
	}
	shapesMap, _ := slimDetails["outbound_body_shapes"].(map[string]any)
	if shapesMap["truncated"] != true {
		t.Fatalf("expected truncated outbound_body_shapes, got: %v", slimDetails["outbound_body_shapes"])
	}
	if !strings.Contains(slimEntry.Details, "keep-me") || slimDetails["attempt_count"] != float64(1) {
		t.Fatalf("core attempts/error lost during truncation: %s", slimEntry.Details)
	}
}

func TestExportedRedactHelpersForHTTPLog(t *testing.T) {
	secrets := []string{"my-custom-api-key-999"}

	u := RedactURL("https://aiplatform.googleapis.com/v1/models/gemini:streamGenerateContent?alt=sse&key=my-custom-api-key-999&token=AIzaSecretToken12345", secrets)
	if strings.Contains(u, "my-custom-api-key-999") || strings.Contains(u, "AIzaSecretToken12345") {
		t.Fatalf("RedactURL leaked secret: %s", u)
	}
	if !strings.Contains(u, "alt=sse") || !strings.Contains(u, "key=[已脱敏]") {
		t.Fatalf("RedactURL unexpected result: %s", u)
	}

	origHdr := http.Header{
		"X-Goog-Api-Key": {"my-custom-api-key-999"},
		"Authorization":  {"Bearer sk-secret123456"},
		"Cookie":         {"sid=abc"},
		"Content-Type":   {"application/json"},
		"X-Custom":       {"plain-value"},
	}
	redactedHdr := RedactHeaderMap(origHdr, secrets)
	if origHdr.Get("X-Goog-Api-Key") != "my-custom-api-key-999" {
		t.Fatal("RedactHeaderMap mutated original headers")
	}
	if redactedHdr.Get("X-Goog-Api-Key") != hidden || redactedHdr.Get("Authorization") != hidden || redactedHdr.Get("Cookie") != hidden {
		t.Fatalf("sensitive headers not redacted: %+v", redactedHdr)
	}
	if redactedHdr.Get("Content-Type") != "application/json" || redactedHdr.Get("X-Custom") != "plain-value" {
		t.Fatalf("non-sensitive headers altered: %+v", redactedHdr)
	}

	text := `{"contents":[{"parts":[{"text":"你好世界，帮我写段代码"}]}],"leak":"my-custom-api-key-999","tok":"AIzaSecretToken12345"}`
	cleaned := RedactTextWithSecrets(text, secrets)
	if strings.Contains(cleaned, "my-custom-api-key-999") || strings.Contains(cleaned, "AIzaSecretToken12345") {
		t.Fatalf("RedactTextWithSecrets leaked secret: %s", cleaned)
	}
	if !strings.Contains(cleaned, "你好世界，帮我写段代码") {
		t.Fatalf("RedactTextWithSecrets should preserve chat body: %s", cleaned)
	}
}

func TestDiagnosticSizeLimit16KBWithLargeUpstreamErrorJSON(t *testing.T) {
	t.Cleanup(func() { SetMaxEntryKB(DefaultMaxEntryKB) })
	SetMaxEntryKB(16)

	// 1. 上游返回含 60 项数组、约 24KB 的 JSON 错误体：通过结构折叠后直接 <= 16KB 且保留核心结构。
	var violations []map[string]any
	for i := range 60 {
		violations = append(violations, map[string]any{
			"field":       "contents.parts",
			"index":       i,
			"description": "validation-error-" + strings.Repeat("v", 320),
		})
	}
	foldableErrJSON, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":    400,
			"status":  "INVALID_ARGUMENT",
			"message": "folded error body survives",
			"details": violations,
		},
	})

	r1 := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	r1, d1 := Attach(r1)
	InboundBody(r1.Context(), []byte(`{"model":"gemini-4-carbon","stream":false}`))
	up1, _ := http.NewRequestWithContext(r1.Context(), http.MethodPost, "https://example.test/v1/models/gemini-4-carbon:generateContent", strings.NewReader(`{"contents":[]}`))
	_, a1 := StartAttempt(up1.Context(), up1, "express", "direct", 0)
	a1.Connected(true)
	a1.Sent(nil)
	a1.Response(&http.Response{StatusCode: 400, Proto: "HTTP/2.0"}, nil)
	wb1 := a1.WatchBody(up1.Context(), io.NopCloser(bytes.NewReader(foldableErrJSON)))
	_, _ = io.Copy(io.Discard, wb1)
	_ = wb1.Close()
	Finalize(r1.Context(), false, 400, "OTHER", "bad_request", 101, false)

	e1, ok := d1.Failure(400, nil)
	if !ok {
		t.Fatal("expected failure entry for foldable error JSON")
	}
	if total := len(e1.Path) + len(e1.Headers) + len(e1.Body) + len(e1.Details); total > 16*1024 {
		t.Fatalf("folded large error entry bytes=%d exceeded 16KB", total)
	}
	if !strings.Contains(e1.Details, "[已省略 54 项]") || !strings.Contains(e1.Details, "folded error body survives") {
		t.Fatalf("expected folded attempt response_body with intact error message: %s", e1.Details)
	}

	// 2. 上游返回不可数组折叠的 36KB 单字段巨型 JSON 错误体：收缩 attempts[0].response_body 为合法 JSON 截断对象，
	// 整条体积严格 <= 16KB，且完整保留 outcome/wire_status/attempt_count 及 attempts 的状态码/错误/全部耗时字段。
	hugeErrJSON, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":    500,
			"status":  "INTERNAL",
			"message": "巨型错误详情：" + strings.Repeat("错误堆栈片段ABC", 1800),
		},
	})
	if len(hugeErrJSON) < 30*1024 {
		t.Fatalf("hugeErrJSON len=%d too small for test", len(hugeErrJSON))
	}

	r2 := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	r2, d2 := Attach(r2)
	InboundBody(r2.Context(), []byte(`{"model":"gemini-4-carbon"}`))
	up2, _ := http.NewRequestWithContext(r2.Context(), http.MethodPost, "https://example.test/v1/models/gemini-4-carbon:generateContent", strings.NewReader(`{"contents":[]}`))
	_, a2 := StartAttempt(up2.Context(), up2, "express", "direct", 0)
	a2.Connected(false)
	a2.Sent(nil)
	a2.Response(&http.Response{StatusCode: 500, Proto: "HTTP/2.0"}, nil)
	wb2 := a2.WatchBody(up2.Context(), io.NopCloser(bytes.NewReader(hugeErrJSON)))
	_, _ = io.Copy(io.Discard, wb2)
	_ = wb2.Close()
	a2.Body(int64(len(hugeErrJSON)), a2.data.StartedAt, errors.New("unexpected EOF"))
	Finalize(r2.Context(), false, 500, "OTHER", "internal_error", 202, false)

	e2, ok := d2.Failure(500, nil)
	if !ok {
		t.Fatal("expected failure entry for huge error JSON")
	}
	if total := len(e2.Path) + len(e2.Headers) + len(e2.Body) + len(e2.Details); total > 16*1024 {
		t.Fatalf("huge error entry bytes=%d exceeded 16KB", total)
	}
	var parsedBody map[string]any
	if err := json.Unmarshal([]byte(e2.Body), &parsedBody); err != nil {
		t.Fatalf("Body is not valid JSON: %v", err)
	}
	var parsedDetails struct {
		Outcome      map[string]any `json:"outcome"`
		WireStatus   int            `json:"wire_status"`
		AttemptCount int            `json:"attempt_count"`
		Attempts     []struct {
			Status       int            `json:"status"`
			NetworkError string         `json:"network_error"`
			ConnectedMs  *int64         `json:"got_connection_ms"`
			SentMs       *int64         `json:"sent_ms"`
			HeaderMs     *int64         `json:"response_headers_ms"`
			FirstByteMs  *int64         `json:"body_first_byte_ms"`
			EndMs        *int64         `json:"end_ms"`
			ResponseBody map[string]any `json:"response_body"`
		} `json:"attempts"`
	}
	if err := json.Unmarshal([]byte(e2.Details), &parsedDetails); err != nil {
		t.Fatalf("Details is not valid JSON: %v\n%s", err, e2.Details)
	}
	if parsedDetails.WireStatus != 500 || parsedDetails.AttemptCount != 1 || len(parsedDetails.Attempts) != 1 {
		t.Fatalf("core details metadata lost: %+v", parsedDetails)
	}
	att := parsedDetails.Attempts[0]
	if att.Status != 500 || att.NetworkError != "unexpected_eof" ||
		att.ConnectedMs == nil || att.SentMs == nil || att.HeaderMs == nil || att.FirstByteMs == nil || att.EndMs == nil {
		t.Fatalf("attempt core fields or timings lost: %+v", att)
	}
	if att.ResponseBody["truncated"] != true {
		t.Fatalf("expected attempts[0].response_body to be truncated JSON object, got: %#v", att.ResponseBody)
	}
	if preview, _ := att.ResponseBody["preview"].(string); !strings.Contains(preview, "巨型错误详情") {
		t.Fatalf("expected attempts[0].response_body preview to retain prefix, got: %q", preview)
	}
}
