package express

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func setupExpressHTTPLogTestStore(t *testing.T) *db.HTTPLogStore {
	t.Helper()
	stats.CloseHTTPLog()
	store, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	stats.InitHTTPLog(store)
	stats.SetHTTPLogEnabled(false)
	stats.SetHTTPLogIncludeProbe(false)
	stats.SetHTTPLogRedactSensitive(true)
	stats.SetHTTPLogBodyCapBytes(0)
	t.Cleanup(func() {
		stats.SetHTTPLogEnabled(false)
		stats.SetHTTPLogIncludeProbe(false)
		stats.SetHTTPLogRedactSensitive(true)
		stats.SetHTTPLogBodyCapBytes(0)
		stats.CloseHTTPLog()
		_ = store.Close()
	})
	return store
}

func flushAndFetchHTTPLogs(t *testing.T, store *db.HTTPLogStore) []db.HTTPLogRecord {
	t.Helper()
	stats.CloseHTTPLog()
	pg, err := store.History(1, 50, db.HTTPLogFilter{})
	if err != nil {
		t.Fatalf("store.History: %v", err)
	}
	return pg.Items
}

func TestExpressHTTPLogDisabledZeroCapture(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(false)

	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}]}`)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	resp, _, err := s.Open(context.Background(), Request{
		SingleAttempt: true,
		RequestID:     "req-disabled-1",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:         "gemini-test",
		Action:        "generateContent",
		Body:          payload(t, `{"contents":[{"parts":[{"text":"hi"}]}]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	if items := flushAndFetchHTTPLogs(t, store); len(items) != 0 {
		t.Fatalf("开关关闭时不应捕获日志，got %d", len(items))
	}
}

func TestExpressHTTPLogNonStreamGzipPlaintextAndDiagTraceCompose(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)
	stats.SetHTTPLogRedactSensitive(true)

	// 构造 >= 2048 字节的明文请求体（触发 Express 自动 gzip 预压缩发送给上游），
	// 验证日志落库的是压缩前的明文请求体与谷歌 gzip 响应解压后的明文 JSON，且不覆盖 diagnostics 的 httptrace。
	largeReqJSON := makeLargeJSON(4096)
	googleReply := `{"candidates":[{"content":{"role":"model","parts":[{"text":"这是谷歌返回的完整中文正文"}]},"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":42}}`

	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("expected outbound gzip request, got %q", r.Header.Get("Content-Encoding"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Set-Cookie", "sid=super-secret-cookie")
		zw := gzip.NewWriter(w)
		_, _ = io.WriteString(zw, googleReply)
		_ = zw.Close()
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	inReq := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	inReq, diag := diagnostics.Attach(inReq)

	resp, _, err := s.Open(inReq.Context(), Request{
		SingleAttempt:  true,
		RequestID:      "req-nonstream-1",
		UpstreamAPIKey: "AIzaNonStreamSecretKey123456",
		Path:           "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:          "gemini-test",
		Action:         "generateContent",
		Body:           payload(t, largeReqJSON),
		Headers:        http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	gotBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(gotBody) != googleReply {
		t.Fatalf("response mismatch: err=%v body=%q", err, string(gotBody))
	}

	// 验证 diagnostics 的 httptrace 未被覆盖（故意触发一次 Failure 检查 got_connection_ms 是否存在）。
	diagnostics.Finalize(inReq.Context(), false, 200, "SAFETY", "content_filter", 1, true)
	diagEntry, ok := diag.Failure(200, nil)
	if !ok || !strings.Contains(diagEntry.Details, `"got_connection_ms"`) {
		t.Fatalf("diagnostics httptrace GotConn 应仍生效: ok=%v details=%s", ok, diagEntry.Details)
	}

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 1 {
		t.Fatalf("expected 1 record, got %d", len(items))
	}
	rec := items[0]
	if rec.Scope != "express" || rec.RequestID != "req-nonstream-1" || rec.StatusCode != 200 || !rec.Success {
		t.Fatalf("record meta mismatch: %+v", rec)
	}
	if rec.PeerIP == "" || rec.HTTPVersion == "" {
		t.Fatalf("network metadata missing: peer=%q ver=%q", rec.PeerIP, rec.HTTPVersion)
	}
	if rec.ResponseResult != "STOP" || rec.ResponseCode != 0 {
		t.Fatalf("response meta mismatch: code=%d result=%q", rec.ResponseCode, rec.ResponseResult)
	}
	// 请求体为明文 JSON（非二进制 gzip），响应体为解压后的谷歌返回 JSON。
	if rec.RequestBody != largeReqJSON {
		t.Fatalf("RequestBody 应为压缩前明文 JSON (len=%d vs %d)", len(rec.RequestBody), len(largeReqJSON))
	}
	if rec.ResponseBody != googleReply {
		t.Fatalf("ResponseBody 应为解压后的谷歌返回 JSON: %q", rec.ResponseBody)
	}
	// 脱敏开启时，API Key 与 Set-Cookie 已脱敏，但对话与谷歌返回正文完整保留。
	if strings.Contains(rec.RequestHeaders, "AIzaNonStreamSecretKey123456") || !strings.Contains(rec.RequestHeaders, "[已脱敏]") {
		t.Fatalf("RequestHeaders 敏感头未脱敏: %s", rec.RequestHeaders)
	}
	if strings.Contains(rec.ResponseHeaders, "super-secret-cookie") || !strings.Contains(rec.ResponseHeaders, "[已脱敏]") {
		t.Fatalf("ResponseHeaders 敏感头未脱敏: %s", rec.ResponseHeaders)
	}
}

func TestExpressHTTPLogStreamSSEAndAborted(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"你好，"}]}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"世界！"}]},"finishReason":"STOP"}]}`,
		``,
	}, "\n")

	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if r.URL.Query().Get("abort") == "1" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"半截流\"}]}}]}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, sseBody)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	// 1. 完整流式 SSE 200。
	resp, _, err := s.Open(context.Background(), Request{
		SingleAttempt: true,
		RequestID:     "req-sse-ok",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:streamGenerateContent",
		Model:         "gemini-test",
		Action:        "streamGenerateContent",
		Body:          payload(t, `{"contents":[{"parts":[{"text":"打个招呼"}]}]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open SSE: %v", err)
	}
	gotSSE, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(gotSSE) != sseBody {
		t.Fatalf("SSE read mismatch: err=%v body=%q", err, string(gotSSE))
	}

	// 2. 流式中途取消/关闭（模拟 499 中止）。
	ctxAbort, cancelAbort := context.WithCancel(context.Background())
	resp2, _, err := s.Open(ctxAbort, Request{
		SingleAttempt: true,
		RequestID:     "req-sse-abort",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:streamGenerateContent",
		Model:         "gemini-test",
		Action:        "streamGenerateContent",
		Query:         map[string][]string{"abort": {"1"}},
		Body:          payload(t, `{"contents":[{"parts":[{"text":"取消测试"}]}]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open abort SSE: %v", err)
	}
	var gotPartial strings.Builder
	buf := make([]byte, 128)
	for !strings.Contains(gotPartial.String(), "\n\n") {
		n, rerr := resp2.Body.Read(buf)
		if n > 0 {
			gotPartial.Write(buf[:n])
		}
		if rerr != nil {
			break
		}
	}
	cancelAbort()
	_ = resp2.Body.Close()

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 2 {
		t.Fatalf("expected 2 SSE records, got %d", len(items))
	}
	byID := map[string]db.HTTPLogRecord{}
	for _, it := range items {
		byID[it.RequestID] = it
	}

	okRec := byID["req-sse-ok"]
	if !okRec.Success || okRec.StatusCode != 200 || okRec.ResponseResult != "STOP" || okRec.ResponseBody != sseBody {
		t.Fatalf("SSE ok record mismatch: %+v", okRec)
	}
	abortRec := byID["req-sse-abort"]
	if abortRec.Success || abortRec.StatusCode != 200 || abortRec.Error == "" || !strings.Contains(abortRec.ResponseBody, "半截流") {
		t.Fatalf("SSE abort record mismatch: %+v", abortRec)
	}
}

func TestExpressHTTPLogErrors429And400(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)

	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("code") == "429" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota limit reached"}}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad field"}}`)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	for _, code := range []string{"429", "400"} {
		_, _, err := s.Open(context.Background(), Request{
			SingleAttempt: true,
			RequestID:     "req-err-" + code,
			Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
			Model:         "gemini-test",
			Action:        "generateContent",
			Query:         map[string][]string{"code": {code}},
			Body:          payload(t, `{"contents":[]}`),
			Headers:       http.Header{"Content-Type": {"application/json"}},
		})
		if err == nil {
			t.Fatalf("expected error for status %s", code)
		}
	}

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 2 {
		t.Fatalf("expected 2 error records, got %d", len(items))
	}
	byID := map[string]db.HTTPLogRecord{}
	for _, it := range items {
		byID[it.RequestID] = it
	}
	r429 := byID["req-err-429"]
	if r429.Success || r429.StatusCode != 429 || r429.ResponseCode != 429 || r429.ResponseErrorType != "RESOURCE_EXHAUSTED" || !strings.Contains(r429.ResponseBody, "quota limit reached") {
		t.Fatalf("429 record mismatch: %+v", r429)
	}
	r400 := byID["req-err-400"]
	if r400.Success || r400.StatusCode != 400 || r400.ResponseCode != 400 || r400.ResponseErrorType != "INVALID_ARGUMENT" || !strings.Contains(r400.ResponseBody, "bad field") {
		t.Fatalf("400 record mismatch: %+v", r400)
	}
}

func TestExpressHTTPLogLarge4xxErrorBodyUsesHTTPStatusNotAborted(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)

	// 构造 > 32KB 的 400 错误体，使 Open() 的 io.LimitReader(32KB) 读满后提前 Close()。
	hugeErrBody := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"` + strings.Repeat("x", 40*1024) + `"}}`
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, hugeErrBody)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	_, _, err := s.Open(context.Background(), Request{
		SingleAttempt: true,
		RequestID:     "req-large-400",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:         "gemini-test",
		Action:        "generateContent",
		Body:          payload(t, `{"contents":[]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err == nil {
		t.Fatal("expected 400 error")
	}

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 1 {
		t.Fatalf("expected 1 record, got %d", len(items))
	}
	rec := items[0]
	if rec.Success || rec.StatusCode != 400 || rec.Error != "http status 400" {
		t.Fatalf("large 400 error mismatch: success=%v status=%d error=%q (want \"http status 400\")", rec.Success, rec.StatusCode, rec.Error)
	}
}

func TestExpressHTTPLogRedactOnOffBodyCapAndRaceReqID(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)

	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"谷歌回复正文-保留内容-`+strings.Repeat("Z", 30)+`"}]},"finishReason":"STOP"}]}`)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	apiKey := "AIzaExpressSecretKey987654321"
	reqJSON := `{"contents":[{"parts":[{"text":"用户对话原文-包含密钥` + apiKey + `与普通句子"}]}]}`

	// 1. 脱敏开启 + /race 后缀归一化（仅 RequestID="race-parent/race"）。
	stats.SetHTTPLogRedactSensitive(true)
	stats.SetHTTPLogBodyCapBytes(0)
	resp, _, err := s.Open(context.Background(), Request{
		SingleAttempt:  true,
		RequestID:      "race-parent/race",
		UpstreamAPIKey: apiKey,
		Path:           "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:          "gemini-test",
		Action:         "generateContent",
		Query:          map[string][]string{"alt": {"sse"}, "token": {"secret-query-tok"}},
		Body:           payload(t, reqJSON),
		Headers:        http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open redacted: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	// 2. 脱敏关闭 + ProgressRequestID 优先覆盖。
	stats.SetHTTPLogRedactSensitive(false)
	resp2, _, err := s.Open(context.Background(), Request{
		SingleAttempt:     true,
		RequestID:         "ignored-child/race",
		ProgressRequestID: "raw-parent-id",
		UpstreamAPIKey:    apiKey,
		Path:              "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:             "gemini-test",
		Action:            "generateContent",
		Query:             map[string][]string{"alt": {"sse"}, "token": {"secret-query-tok"}},
		Body:              payload(t, reqJSON),
		Headers:           http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open raw: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()

	// 3. bodyCap 截断验证（24 字节）。
	stats.SetHTTPLogRedactSensitive(true)
	stats.SetHTTPLogBodyCapBytes(24)
	resp3, _, err := s.Open(context.Background(), Request{
		SingleAttempt:  true,
		RequestID:      "cap-req",
		UpstreamAPIKey: apiKey,
		Path:           "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:          "gemini-test",
		Action:         "generateContent",
		Body:           payload(t, `{"contents":[{"parts":[{"text":"abcdefghijklmnopqrstuvwxyz0123456789"}]}]}`),
		Headers:        http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open capped: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp3.Body)
	_ = resp3.Body.Close()

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 3 {
		t.Fatalf("expected 3 records, got %d", len(items))
	}
	byID := map[string]db.HTTPLogRecord{}
	for _, it := range items {
		byID[it.RequestID] = it
	}

	// 验证脱敏开启 + /race 归一化。
	redRec, ok := byID["race-parent"]
	if !ok {
		t.Fatalf("RequestID 应去掉 /race 后缀归为 race-parent, got keys: %+v", items)
	}
	if strings.Contains(redRec.FinalURL, "secret-query-tok") || !strings.Contains(redRec.FinalURL, "alt=sse") {
		t.Fatalf("FinalURL 脱敏异常: %s", redRec.FinalURL)
	}
	if strings.Contains(redRec.RequestHeaders, apiKey) || strings.Contains(redRec.RequestBody, apiKey) {
		t.Fatalf("脱敏开启时不应残留 apiKey: hdr=%s body=%s", redRec.RequestHeaders, redRec.RequestBody)
	}
	if !strings.Contains(redRec.RequestBody, "用户对话原文") || !strings.Contains(redRec.ResponseBody, "谷歌回复正文-保留内容") {
		t.Fatalf("脱敏开启时应保留对话正文与谷歌返回内容: req=%s resp=%s", redRec.RequestBody, redRec.ResponseBody)
	}

	// 验证脱敏关闭 + ProgressRequestID 优先。
	rawRec, ok := byID["raw-parent-id"]
	if !ok {
		t.Fatalf("ProgressRequestID 未优先作为 RequestID, got: %+v", items)
	}
	if !strings.Contains(rawRec.FinalURL, "secret-query-tok") || !strings.Contains(rawRec.RequestHeaders, apiKey) || !strings.Contains(rawRec.RequestBody, apiKey) {
		t.Fatalf("脱敏关闭时应保留原文密钥: url=%s hdr=%s body=%s", rawRec.FinalURL, rawRec.RequestHeaders, rawRec.RequestBody)
	}

	// 验证 bodyCap 截断。
	capRec := byID["cap-req"]
	if !strings.HasSuffix(capRec.RequestBody, expressTruncMarker) || len(capRec.RequestBody) > 24+len(expressTruncMarker) {
		t.Fatalf("RequestBody 未按 24 字节截断: %q", capRec.RequestBody)
	}
	if !strings.HasSuffix(capRec.ResponseBody, expressTruncMarker) || len(capRec.ResponseBody) > 24+len(expressTruncMarker) {
		t.Fatalf("ResponseBody 未按 24 字节截断: %q", capRec.ResponseBody)
	}

	// 验证 ListByReqID 能精确查到归一化后的记录。
	found, err := store.ListByReqID("race-parent", 10)
	if err != nil || len(found) != 1 {
		t.Fatalf("ListByReqID(race-parent) got len=%d err=%v, want 1", len(found), err)
	}
}

func TestExpressHTTPLogDecodeAndNetworkFailure(t *testing.T) {
	store := setupExpressHTTPLogTestStore(t)
	stats.SetHTTPLogEnabled(true)

	// 1. 响应解压失败（声明 gzip 但返回非 gzip 乱码）-> 记录 status_code=200, success=false, error 非空。
	s, _, settings := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not-valid-gzip-bytes")
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	_, _, err := s.Open(context.Background(), Request{
		SingleAttempt: true,
		RequestID:     "req-decode-err",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:         "gemini-test",
		Action:        "generateContent",
		Body:          payload(t, `{"contents":[]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err == nil {
		t.Fatal("expected decode error")
	}

	// 2. 网络错误（已关闭的服务端）-> 记录 status_code=0, success=false, error 非空。
	deadSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()

	sDead := New(Options{
		Direct:        true,
		DefaultAPIKey: "test-key",
		Endpoint:      deadURL + "/v1/publishers/google/models/",
		Settings:      func() config.ExpressSettings { return config.NormalizeExpressSettings(config.ExpressSettings{Enabled: true}) },
	})
	defer sDead.Close()

	_, _, err = sDead.Open(context.Background(), Request{
		SingleAttempt: true,
		RequestID:     "req-net-err",
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:         "gemini-test",
		Action:        "generateContent",
		Body:          payload(t, `{"contents":[]}`),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err == nil {
		t.Fatal("expected network error")
	}

	items := flushAndFetchHTTPLogs(t, store)
	if len(items) != 2 {
		t.Fatalf("expected 2 failure records, got %d", len(items))
	}
	byID := map[string]db.HTTPLogRecord{}
	for _, it := range items {
		byID[it.RequestID] = it
	}
	decRec := byID["req-decode-err"]
	if decRec.Success || decRec.StatusCode != 200 || !strings.Contains(decRec.Error, "decode Express response") {
		t.Fatalf("decode error record mismatch: %+v", decRec)
	}
	netRec := byID["req-net-err"]
	if netRec.Success || netRec.StatusCode != 0 || netRec.Error == "" {
		t.Fatalf("network error record mismatch: %+v", netRec)
	}
}

func TestExtractExpressResponseMetaJSONAndSSE(t *testing.T) {
	// 确认大 JSON 响应（>64KB）仍能提取末尾的 finishReason。
	largeText := strings.Repeat("a", 80*1024)
	bigJSON, _ := json.Marshal(map[string]any{
		"candidates": []map[string]any{{
			"content":      map[string]any{"parts": []map[string]any{{"text": largeText}}},
			"finishReason": "MAX_TOKENS",
		}},
	})
	code, res, errType, _ := extractExpressResponseMeta(string(bigJSON), 200)
	if code != 0 || res != "MAX_TOKENS" || errType != "" {
		t.Fatalf("big JSON meta = (%d,%q,%q), want (0,MAX_TOKENS,\"\")", code, res, errType)
	}

	// SSE 多帧提取末帧 finishReason。
	sse := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"1\"}]}}]}\n\ndata: {\"candidates\":[{\"finishReason\":\"SAFETY\"}]}\n\n"
	code, res, errType, _ = extractExpressResponseMeta(sse, 200)
	if code != 0 || res != "SAFETY" || errType != "" {
		t.Fatalf("SSE meta = (%d,%q,%q), want (0,SAFETY,\"\")", code, res, errType)
	}
}
