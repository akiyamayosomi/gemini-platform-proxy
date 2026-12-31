package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestErrorWordingAdjustmentsAndPreservedEasterEgg(t *testing.T) {
	// A3-s2：修复 -> 修正
	veA3 := &vertex.VertexError{
		Code:               http.StatusGatewayTimeout,
		Kind:               "timeout",
		RetryCount:         3,
		LastUpstreamStatus: http.StatusForbidden,
		LastUpstreamError:  `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"disabled","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED"}]}}`,
	}
	specA3 := buildProxyErrorFromVertex(context.Background(), veA3)
	if specA3.Suggestion != "请先修正项目服务、结算或 API Key 配置后再重新发起请求" {
		t.Fatalf("A3-s2 suggestion=%q", specA3.Suggestion)
	}

	// A4-1 与 A4-2：减少预期输出内容
	for _, ve := range []*vertex.VertexError{
		(&vertex.VertexError{Code: http.StatusGatewayTimeout, Kind: "timeout"}).WithCause(context.DeadlineExceeded),
		{Code: http.StatusGatewayTimeout, Kind: "timeout"},
	} {
		spec := buildProxyErrorFromVertex(context.Background(), ve)
		if spec.Suggestion != "请稍后重新发起请求，或减少预期输出内容以缩短生成耗时" {
			t.Fatalf("A4 suggestion=%q", spec.Suggestion)
		}
	}

	// D10：HTTP 504 兜底建议
	_, d10Sg := defaultTranslationAndSuggestion(http.StatusGatewayTimeout)
	if d10Sg != "请稍后重新发起请求，或减少预期输出内容以缩短生成耗时" {
		t.Fatalf("D10 suggestion=%q", d10Sg)
	}

	// C1：流式意外中断建议精简为「请重新发起请求」
	_, c1Sg, c1Code := translateByThreeLayers(http.StatusBadGateway, "network", nil, "stream ended without finish reason", true)
	if c1Code != "upstream_stream_truncated" || c1Sg != "请重新发起请求" {
		t.Fatalf("C1 code=%q sg=%q", c1Code, c1Sg)
	}

	// A2：保留 (╥﹏╥) 彩蛋
	specA2 := buildProxyErrorFromVertex(context.Background(), updateDrainError())
	if !strings.Contains(specA2.Translation, "(╥﹏╥)") {
		t.Fatalf("A2 lost kaomoji easter egg: %q", specA2.Translation)
	}

	// E1：缺少代理密码第 2 段精简为「缺少代理密码」，第 3 段保留 <origin>/credentials 引导
	req := httptest.NewRequest(http.MethodPost, "https://proxy.example/express/yes/v1/chat/completions", strings.NewReader(`{}`))
	req.Host = "proxy.example"
	_, st, msg, legacy := extractPublicCredentialToken(req, nil)
	if st != http.StatusUnauthorized || msg != "缺少代理密码" || legacy {
		t.Fatalf("E1 extractPublicCredentialToken got status=%d msg=%q legacy=%v", st, msg, legacy)
	}
	w := httptest.NewRecorder()
	writeAuthErrorWithOptions(w, req, "invalid_api_key", msg, "请前往 "+requestOriginForNotice(req)+"/credentials 生成有效代理密码并在请求头填写", false)
	var errResp transform.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	wantE1 := "HTTP 401 | 缺少代理密码 | 请前往 https://proxy.example/credentials 生成有效代理密码并在请求头填写"
	if errResp.Error.Message != wantE1 {
		t.Fatalf("E1 message=%q, want %q", errResp.Error.Message, wantE1)
	}
}

func TestPublicStatusFourPartFinishReasonAndCompat(t *testing.T) {
	// 1. PVP 状态文案
	if got := publicPVPStatus(stats.ActiveRequest{Status: "请求非法"}); got != "请求非法 (｀д´)" {
		t.Fatalf("请求非法 PVP status=%q", got)
	}
	if got := publicPVPStatus(stats.ActiveRequest{Status: "超时收尾"}); got != "超时收尾 (¬_¬)" {
		t.Fatalf("超时收尾 PVP status=%q", got)
	}
	if got := publicPVPStatus(stats.ActiveRequest{Status: "成功", FinishReason: "TIMEOUT_STOP"}); got != "超时收尾 (¬_¬)" {
		t.Fatalf("成功+TIMEOUT_STOP PVP status=%q", got)
	}
	if got := publicDisplayValue("raw_status", "请求非法", ""); got != "请求非法 (｀д´)" {
		t.Fatalf("raw_status 请求非法=%v", got)
	}
	if got := publicDisplayValue("raw_status", "超时收尾", ""); got != "超时收尾 (¬_¬)" {
		t.Fatalf("raw_status 超时收尾=%v", got)
	}

	// 2. 超时收尾 / 请求非法 / 正常完成 / 主动取消 / 安全拦截
	gt := publicDisplayValue("finish_reason", `{"reason":"TIMEOUT_STOP","status":200,"error":"已达到服务端设定的最大处理时长（595 秒），已主动结束并附加提示","graceful_timeout":true,"local_intercept":false}`, "").(map[string]any)
	if gt["label"] != "超时收尾" || !strings.Contains(fmt.Sprint(gt["detail"]), "595 秒") {
		t.Fatalf("graceful_timeout finish_reason=%+v", gt)
	}

	li := publicDisplayValue("finish_reason", `{"reason":"","status":403,"error":"HTTP 403 | 请求触发拦截规则，已终止处理 | 请调整输入内容后重新发起请求","graceful_timeout":false,"local_intercept":true}`, "").(map[string]any)
	if li["label"] != "请求非法" || li["detail"] != "HTTP 403 | 请求触发拦截规则，已终止处理 | 请调整输入内容后重新发起请求" {
		t.Fatalf("local_intercept finish_reason=%+v", li)
	}

	// 正常完成与 499 取消不硬套 HTTP xxx | ...
	stopFR := publicFinishReasonFull("STOP", 200, "", false, false, false, false).(map[string]any)
	if stopFR["label"] != "正常完成" || strings.Contains(fmt.Sprint(stopFR["detail"]), "HTTP ") {
		t.Fatalf("STOP should stay concise: %+v", stopFR)
	}
	cancelFR := publicFinishReasonFull("", 499, "client canceled request", false, false, false, false).(map[string]any)
	if cancelFR["label"] != "用户取消" || strings.Contains(fmt.Sprint(cancelFR["detail"]), "HTTP 499 |") {
		t.Fatalf("499 should not force HTTP 499 |: %+v", cancelFR)
	}

	// 3. 新记录标准四段式：保留公共 project_id、严格脱敏敏感信息、透传控长 ~320 字
	longTail := strings.Repeat("Z", 500)
	dirtyNew := `HTTP 403 | Google Cloud 项目未启用结算账号或结算已停用 | 请前往 Google Cloud 控制台启用结算 | projects/public-user-proj/locations/global key=AIzaSySecretKey1234567890abcd socks5://u:p@10.0.0.2:1080 /api/admin/settings ` + longTail
	newFR := publicFinishReasonFull("", 403, dirtyNew, false, false, false, false).(map[string]any)
	newDetail := fmt.Sprint(newFR["detail"])
	newParts := strings.Split(newDetail, " | ")
	if newFR["label"] != "HTTP 403" || len(newParts) != 4 {
		t.Fatalf("new 4-part error malformed: %+v", newFR)
	}
	if !strings.Contains(newParts[3], "projects/public-user-proj") {
		t.Fatalf("public status must preserve project_id, got %q", newParts[3])
	}
	for _, forbidden := range []string{"AIzaSySecret", "socks5://", "10.0.0.2", "/api/admin"} {
		if strings.Contains(newDetail, forbidden) {
			t.Fatalf("public status leaked %q in %q", forbidden, newDetail)
		}
	}
	if utf8.RuneCountInString(newParts[3]) > maxPublicStatusPassthroughRunes+3 {
		t.Fatalf("passthrough too long: %d runes", utf8.RuneCountInString(newParts[3]))
	}

	// 4. 老记录动态转四段式（JSON 上游错误、重试超时、管理员取消、版本更新）
	legacyJSON := `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Vertex AI API has not been used in project legacy-pub-proj before or it is disabled. key=AQ.SecretLeak0123456789012","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED"}]}}`
	legacyFR := publicFinishReasonFull("", 403, legacyJSON, false, false, false, false).(map[string]any)
	legacyDetail := fmt.Sprint(legacyFR["detail"])
	legacyParts := strings.Split(legacyDetail, " | ")
	if len(legacyParts) != 4 || legacyParts[0] != "HTTP 403" || !strings.Contains(legacyParts[1], "尚未启用") || !strings.Contains(legacyParts[3], "legacy-pub-proj") || strings.Contains(legacyDetail, "SecretLeak") {
		t.Fatalf("legacy JSON error conversion failed: %+v", legacyFR)
	}

	legacyRetry := `request deadline exceeded after 4 attempts (last HTTP 429): Quota exceeded for projects/legacy-pub-proj/locations/global`
	retryFR := publicFinishReasonFull("", 504, legacyRetry, false, false, false, false).(map[string]any)
	retryDetail := fmt.Sprint(retryFR["detail"])
	if retryFR["label"] != "HTTP 504" || !strings.HasPrefix(retryDetail, "HTTP 504 | 多次自动重试后仍未获得上游有效响应") || !strings.Contains(retryDetail, "共尝试 4 次，最近状态 HTTP 429") || !strings.Contains(retryDetail, "projects/legacy-pub-proj") {
		t.Fatalf("legacy retry timeout conversion failed: %+v", retryFR)
	}

	adminFR := publicFinishReasonFull("", 499, errStoppedByAdmin.Error(), false, false, false, false).(map[string]any)
	if adminFR["label"] != "管理员取消" || !strings.HasPrefix(fmt.Sprint(adminFR["detail"]), "HTTP 503 | 请求已被管理员强制停止 |") {
		t.Fatalf("admin stop finish_reason=%+v", adminFR)
	}
	drainFR := publicFinishReasonFull("", 503, errUpdateDrain.Error(), false, false, false, false).(map[string]any)
	if drainFR["label"] != "版本更新" || !strings.HasPrefix(fmt.Sprint(drainFR["detail"]), "HTTP 503 | (╥﹏╥) 服务正在进行版本更新") {
		t.Fatalf("update drain finish_reason=%+v", drainFR)
	}
}

func TestInputGuard_KeywordBlockAndMaxInputLimitDualProtocolAndIsolation(t *testing.T) {
	const (
		secretKW  = "ForbiddenPhraseXYZ"
		projGuard = "proj-input-guard"
	)

	var upstreamHits atomic.Int32
	app, ts, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"upstream-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14}}`)
	}, func(c *config.AppConfig) {
		c.ErrorResponseMode = config.ErrorResponseModeChatReply // 全局开 chat_reply，验证输入拦截选 standard 时不受覆盖
		c.KeywordBlockEnabled = true
		c.KeywordBlockRules = secretKW + "\nOtherBadWord"
		c.KeywordBlockMode = config.InterceptModeStandard
		c.MaxInputTokens = 30
		c.MaxInputChars = 100
		c.MaxInputMode = config.InterceptModeStandard
		c.PublicHistoryFields = &[]string{"record_id", "raw_status", "finish_reason", "error_reason", "status", "local_intercept", "username"}
	})
	pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projGuard, Key: "AQ.DummyGuardKey00001"}}, "")

	post := func(path, auth, body string) (*http.Response, string) {
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(raw)
	}

	// 1. 关键词拦截 standard 模式（OpenAI + Gemini，含 \uXXXX JSON 转义绕过测试）
	escapedKW := `\u0046orbiddenPhraseXYZ`
	r1, b1 := post("/express/yes/v1/chat/completions", pubToken, fmt.Sprintf(`{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"hello %s"}]}`, escapedKW))
	if r1.StatusCode != http.StatusForbidden || r1.Header.Get(proxyErrorCodeHeader) != "keyword_blocked" || !strings.Contains(b1, "HTTP 403 |") || strings.Contains(b1, secretKW) {
		t.Fatalf("OpenAI keyword standard failed: status=%d hdr=%q body=%s", r1.StatusCode, r1.Header.Get(proxyErrorCodeHeader), b1)
	}
	r2, b2 := post("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken, `{"contents":[{"role":"user","parts":[{"text":"ok"}]}],"tools":[{"functionDeclarations":[{"name":"helper","description":"contains `+secretKW+`"}]}]}`)
	if r2.StatusCode != http.StatusForbidden || r2.Header.Get(proxyErrorCodeHeader) != "keyword_blocked" || !strings.Contains(b2, "HTTP 403 |") || strings.Contains(b2, secretKW) {
		t.Fatalf("Gemini tool keyword standard failed: status=%d body=%s", r2.StatusCode, b2)
	}

	// 2. 最大输入限制 standard 模式（Token + 字符同时超限）
	longMsg := strings.Repeat("这是一段用于触发长度限制的中文测试内容", 12)
	r3, b3 := post("/express/yes/v1/chat/completions", pubToken, fmt.Sprintf(`{"model":"gemini-2.5-pro","messages":[{"role":"user","content":%q}]}`, longMsg))
	if r3.StatusCode != http.StatusBadRequest || r3.Header.Get(proxyErrorCodeHeader) != "input_limit_exceeded" || !strings.Contains(b3, "HTTP 400 |") || !strings.Contains(b3, "已超过服务端限制") {
		t.Fatalf("OpenAI max input standard failed: status=%d body=%s", r3.StatusCode, b3)
	}
	r4, b4 := post("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken, fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":%q}]}]}`, longMsg))
	if r4.StatusCode != http.StatusBadRequest || r4.Header.Get(proxyErrorCodeHeader) != "input_limit_exceeded" || !strings.Contains(b4, "HTTP 400 |") {
		t.Fatalf("Gemini max input standard failed: status=%d body=%s", r4.StatusCode, b4)
	}

	// 3. 切换 chat_reply 模式：OpenAI 流式/非流式 + Gemini 流式/非流式返回 HTTP 200 正常聊天回复 + 估算 usage + [DONE]
	if err := config.WriteSettings(map[string]any{
		"keyword_block_mode": config.InterceptModeChatReply,
		"max_input_mode":     config.InterceptModeChatReply,
	}); err != nil {
		t.Fatal(err)
	}

	// OpenAI 流式关键词拦截 chat_reply
	r5, b5 := post("/express/yes/v1/chat/completions", pubToken, `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"say `+secretKW+`"}]}`)
	if r5.StatusCode != http.StatusOK || !strings.HasSuffix(b5, "data: [DONE]\n\n") || !strings.Contains(b5, `"finish_reason":"stop"`) || !strings.Contains(b5, `"prompt_tokens":`) || !strings.Contains(b5, `"completion_tokens":`) || !strings.Contains(b5, defaultKeywordBlockMessage) || strings.Contains(b5, secretKW) {
		t.Fatalf("OpenAI stream keyword chat_reply failed: status=%d body=%s", r5.StatusCode, b5)
	}
	// OpenAI 非流式超限 chat_reply
	r6, b6 := post("/express/yes/v1/chat/completions", pubToken, fmt.Sprintf(`{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":%q}]}`, longMsg))
	if r6.StatusCode != http.StatusOK || !strings.Contains(b6, `"finish_reason":"stop"`) || !strings.Contains(b6, `"prompt_tokens":`) || !strings.Contains(b6, "已超过服务端限制") {
		t.Fatalf("OpenAI unary max input chat_reply failed: status=%d body=%s", r6.StatusCode, b6)
	}
	// Gemini 流式关键词拦截 chat_reply
	r7, b7 := post("/express/yes/v1beta/models/gemini-2.5-pro:streamGenerateContent", pubToken, `{"contents":[{"role":"user","parts":[{"text":"hit `+secretKW+`"}]}]}`)
	if r7.StatusCode != http.StatusOK || !strings.Contains(b7, `"finishReason":"STOP"`) || !strings.Contains(b7, `"promptTokenCount":`) || !strings.Contains(b7, `"candidatesTokenCount":`) || !strings.Contains(b7, defaultKeywordBlockMessage) || strings.Contains(b7, secretKW) {
		t.Fatalf("Gemini stream keyword chat_reply failed: status=%d body=%s", r7.StatusCode, b7)
	}
	// Gemini 非流式超限 chat_reply
	r8, b8 := post("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken, fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":%q}]}]}`, longMsg))
	if r8.StatusCode != http.StatusOK || !strings.Contains(b8, `"finishReason":"STOP"`) || !strings.Contains(b8, `"usageMetadata":`) || !strings.Contains(b8, "已超过服务端限制") {
		t.Fatalf("Gemini unary max input chat_reply failed: status=%d body=%s", r8.StatusCode, b8)
	}

	if upstreamHits.Load() != 0 {
		t.Fatalf("blocked requests must never hit upstream, got %d hits", upstreamHits.Load())
	}

	// 4. /express/no 跳过所有输入拦截；/takeover-mode 独立配置（takeover 下默认关闭，应放行直达上游）
	rNo, bNo := post("/express/no/v1beta/models/gemini-2.5-pro:generateContent", pubToken, `{"contents":[{"role":"user","parts":[{"text":"`+secretKW+`"}]}]}`)
	if rNo.StatusCode != http.StatusOK || !strings.Contains(bNo, "upstream-ok") {
		t.Fatalf("/express/no must bypass input guard: status=%d body=%s", rNo.StatusCode, bNo)
	}
	rTake, bTake := post("/express/yes/takeover-mode/v1/chat/completions", pubToken, `{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"`+secretKW+`"}]}`)
	if rTake.StatusCode != http.StatusOK || !strings.Contains(bTake, "upstream-ok") {
		t.Fatalf("/takeover-mode with independent default off must bypass regular rules: status=%d body=%s", rTake.StatusCode, bTake)
	}
	if upstreamHits.Load() != 2 {
		t.Fatalf("expected exactly 2 upstream hits (/express/no + /takeover-mode), got %d", upstreamHits.Load())
	}

	// 5. 验证本地记账与 /status：全部 8 条拦截（含 chat_reply）均为 local_intercept=1，403/400 精准保真，不泄露命中关键词！
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := store.History(1, 50)
	if err != nil {
		t.Fatal(err)
	}
	intercept403, intercept400 := 0, 0
	for _, it := range hist.Items {
		if strings.Contains(it.ErrorReason, secretKW) {
			t.Fatalf("usage_log.error_reason leaked matched keyword: %q", it.ErrorReason)
		}
		if it.LocalIntercept {
			if it.Success {
				t.Fatalf("intercepted record must have Success=false: %+v", it)
			}
			switch it.StatusCode {
			case http.StatusForbidden:
				intercept403++
			case http.StatusBadRequest:
				intercept400++
			}
		}
	}
	if intercept403 != 4 || intercept400 != 4 {
		t.Fatalf("expected 4x 403 and 4x 400 local intercepts, got 403=%d 400=%d", intercept403, intercept400)
	}

	app.status.invalidateAll()
	rawStatus := string(app.publicStatusPageJSON(false, 1, 50))
	if strings.Contains(rawStatus, secretKW) {
		t.Fatalf("/status/data leaked matched keyword %q!", secretKW)
	}
	if !strings.Contains(rawStatus, "请求非法 (｀д´)") {
		t.Fatalf("/status/data missing 请求非法 (｀д´): %s", rawStatus)
	}
}

func TestGracefulMaxDuration_StreamAggregateUnaryContinuationAndStatus(t *testing.T) {
	const projDur = "proj-graceful-dur"

	var upstreamAttempts atomic.Int32
	var upstreamCanceled atomic.Int32

	app, _, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamAttempts.Add(1)
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			// 先发一小段思考 + 小段短正文（验证 StreamTokenEstimator 无损累加 & 思考/正文分离），随后阻塞等待超时取消。
			frames := []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"先思考第一步方案"}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"ab"}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"cd"}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"你好世界"}]}}],"continuationToken":"ckpt-must-not-continue"}`,
			}
			for _, f := range frames {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", f)
				if flusher != nil {
					flusher.Flush()
				}
			}
			select {
			case <-r.Context().Done():
				upstreamCanceled.Add(1)
				return
			case <-time.After(5 * time.Second):
				return
			}
		}
		// 非流式阻塞直到上游被 genCtx 取消
		select {
		case <-r.Context().Done():
			upstreamCanceled.Add(1)
			return
		case <-time.After(5 * time.Second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"too-late"}]},"finishReason":"STOP"}]}`)
		}
	}, func(c *config.AppConfig) {
		c.ForceReturnThoughts = true
		c.MaxDurationSeconds = 10
		c.PublicActiveFields = &[]string{"id", "state", "raw_status", "finish_reason", "http_status", "username", "output_tokens"}
		c.PublicHistoryFields = &[]string{"record_id", "raw_status", "finish_reason", "status", "success", "username", "output_tokens"}
	})
	pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projDur, Key: "AQ.DummyDurKey00001"}}, "")

	// 通过注入 reqStartKey 模拟请求已进入 9.82 秒（剩余 180ms 触发 10s 阈值），零 10 秒等待！
	callWithElapsed := func(path, body string, elapsed time.Duration) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+pubToken)
		req.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(req.Context(), reqStartKey{}, time.Now().Add(-elapsed))
		ctx = context.WithValue(ctx, vertex.RequestIDKey{}, reqID24())
		w := httptest.NewRecorder()
		app.handlePublicRace(w, req.WithContext(ctx))
		return w
	}

	// 1a. OpenAI 真流式 + include_usage：先输出思考与多段短文本，超时收尾附带提示（保留前导空行）、finish_reason="stop"、估算 usage（含 reasoning_tokens）+ [DONE]
	upstreamAttempts.Store(0)
	upstreamCanceled.Store(0)
	wOAIStream := callWithElapsed("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"请写长文"}]}`, 9820*time.Millisecond)
	oaiStreamBody := wOAIStream.Body.String()
	if wOAIStream.Code != http.StatusOK ||
		!strings.Contains(oaiStreamBody, "你好世界") ||
		!strings.Contains(oaiStreamBody, `\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]`) ||
		!strings.Contains(oaiStreamBody, `"finish_reason":"stop"`) ||
		!strings.Contains(oaiStreamBody, `"reasoning_tokens":`) ||
		!strings.HasSuffix(oaiStreamBody, "data: [DONE]\n\n") {
		t.Fatalf("OpenAI stream graceful timeout failed: code=%d body=%s", wOAIStream.Code, oaiStreamBody)
	}
	if upstreamAttempts.Load() != 1 {
		t.Fatalf("graceful timeout must not retry or continue, got %d attempts", upstreamAttempts.Load())
	}

	// 1b. 抗截断模式遇到 continuationToken 时，超时收尾必须直接终止续传（绝不发起第 2 次续传请求）
	upstreamAttempts.Store(0)
	wAntiTrunc := callWithElapsed("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro-抗截断","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"请写长文"}]}`, 9850*time.Millisecond)
	if wAntiTrunc.Code != http.StatusOK ||
		!strings.Contains(wAntiTrunc.Body.String(), "[提示：请求已达到服务端最大处理时长，已自动结束输出]") ||
		!strings.Contains(wAntiTrunc.Body.String(), `"finish_reason":"stop"`) ||
		!strings.HasSuffix(wAntiTrunc.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("anti-truncate graceful timeout failed: code=%d body=%s", wAntiTrunc.Code, wAntiTrunc.Body.String())
	}
	if upstreamAttempts.Load() != 1 {
		t.Fatalf("graceful timeout must terminate anti-truncate continuation, got %d attempts", upstreamAttempts.Load())
	}

	// 2. Gemini 真流式（请求 includeThoughts=true）：应输出思考、正文、notice、finishReason="STOP"、估算 usageMetadata（含 thoughtsTokenCount）
	wGemStream := callWithElapsed("/express/yes/v1beta/models/gemini-2.5-pro:streamGenerateContent", `{"generationConfig":{"thinkingConfig":{"includeThoughts":true}},"contents":[{"role":"user","parts":[{"text":"请写长文"}]}]}`, 9820*time.Millisecond)
	gemStreamBody := wGemStream.Body.String()
	if wGemStream.Code != http.StatusOK ||
		!strings.Contains(gemStreamBody, "[提示：请求已达到服务端最大处理时长，已自动结束输出]") ||
		!strings.Contains(gemStreamBody, `"finishReason":"STOP"`) ||
		!strings.Contains(gemStreamBody, `"thoughtsTokenCount":`) ||
		!strings.Contains(gemStreamBody, `"candidatesTokenCount":`) {
		t.Fatalf("Gemini stream graceful timeout failed: code=%d body=%s", wGemStream.Code, gemStreamBody)
	}

	// 3. OpenAI 假流式（聚合模式）无输出超时收尾：去掉开头空行、正常 [DONE]
	wOAIFake := callWithElapsed("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro-假流式","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"wait"}]}`, 9920*time.Millisecond)
	oaiFakeBody := wOAIFake.Body.String()
	if wOAIFake.Code != http.StatusOK ||
		!strings.Contains(oaiFakeBody, `"[提示：请求已达到服务端最大处理时长，已自动结束输出]"`) ||
		strings.Contains(oaiFakeBody, `\n\n[提示：`) ||
		!strings.Contains(oaiFakeBody, `"finish_reason":"stop"`) ||
		!strings.HasSuffix(oaiFakeBody, "data: [DONE]\n\n") {
		t.Fatalf("OpenAI aggregate graceful timeout failed: code=%d body=%s", wOAIFake.Code, oaiFakeBody)
	}

	// 4. Gemini 非流式无输出超时收尾（含剩余时间 <= 0 立即触发）
	wGemUnary := callWithElapsed("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", `{"contents":[{"role":"user","parts":[{"text":"wait"}]}]}`, 10500*time.Millisecond)
	gemUnaryBody := wGemUnary.Body.String()
	if wGemUnary.Code != http.StatusOK ||
		!strings.Contains(gemUnaryBody, `"[提示：请求已达到服务端最大处理时长，已自动结束输出]"`) ||
		!strings.Contains(gemUnaryBody, `"finishReason":"STOP"`) ||
		!strings.Contains(gemUnaryBody, `"usageMetadata":`) {
		t.Fatalf("Gemini unary graceful timeout failed: code=%d body=%s", wGemUnary.Code, gemUnaryBody)
	}

	// 5. OpenAI 非流式无输出超时收尾
	wOAIUnary := callWithElapsed("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"wait"}]}`, 10500*time.Millisecond)
	oaiUnaryBody := wOAIUnary.Body.String()
	if wOAIUnary.Code != http.StatusOK ||
		!strings.Contains(oaiUnaryBody, `"[提示：请求已达到服务端最大处理时长，已自动结束输出]"`) ||
		!strings.Contains(oaiUnaryBody, `"finish_reason":"stop"`) ||
		!strings.Contains(oaiUnaryBody, `"total_tokens":`) {
		t.Fatalf("OpenAI unary graceful timeout failed: code=%d body=%s", wOAIUnary.Code, oaiUnaryBody)
	}

	// 6. 验证活跃完成区、DB 记账与 /status 历史渲染全部为「超时收尾 (¬_¬)」+ finish_reason.label="超时收尾"
	app.status.invalidateAll()
	rawActive := string(app.publicStatusPageJSON(true, 1, 20))
	if !strings.Contains(rawActive, "超时收尾 (¬_¬)") || !strings.Contains(rawActive, `"label":"超时收尾"`) {
		t.Fatalf("/status active missing 超时收尾 (¬_¬): %s", rawActive)
	}

	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := store.History(1, 20)
	if err != nil || len(hist.Items) < 5 {
		t.Fatalf("expected >=5 usage records, got %d err=%v", len(hist.Items), err)
	}
	for _, it := range hist.Items {
		if !it.Success || it.StatusCode != http.StatusOK || it.FinishReason != "TIMEOUT_STOP" ||
			!strings.Contains(it.ToolTransportAudit, `"graceful_timeout":true`) ||
			!strings.Contains(it.ToolTransportAudit, `"graceful_timeout_seconds":10`) ||
			it.CandidatesTokens <= 0 {
			t.Fatalf("graceful timeout usage_log mismatch: %+v", it)
		}
	}

	app.status.invalidateAll()
	var statusResp struct {
		History []map[string]any `json:"history"`
	}
	rawFull := app.publicStatusPageJSON(false, 1, 20)
	if err := json.Unmarshal(rawFull, &statusResp); err != nil {
		t.Fatal(err)
	}
	if len(statusResp.History) < 5 {
		t.Fatalf("expected >=5 history rows, got %d", len(statusResp.History))
	}
	for _, row := range statusResp.History {
		if row["raw_status"] != "超时收尾 (¬_¬)" {
			t.Fatalf("history raw_status=%v, want 超时收尾 (¬_¬)", row["raw_status"])
		}
		fr, _ := row["finish_reason"].(map[string]any)
		if fr == nil || fr["label"] != "超时收尾" || !strings.Contains(fmt.Sprint(fr["detail"]), "10 秒") {
			t.Fatalf("history finish_reason=%+v", row["finish_reason"])
		}
	}
}

func TestAdminSettings_InputGuardAndMaxDurationRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)

	// 1. GET 默认值（常规 + takeover_mode + recommended 全部默认关闭）
	body := adminGetSettingsRaw(t, fx.server.URL, cookie)
	settings := body["settings"].(map[string]any)
	if settings["keyword_block_enabled"] != false ||
		settings["keyword_block_rules"] != "" ||
		settings["keyword_block_mode"] != config.InterceptModeStandard ||
		settings["keyword_block_message"] != "" ||
		settings["max_input_tokens"] != float64(0) ||
		settings["max_input_chars"] != float64(0) ||
		settings["max_input_mode"] != config.InterceptModeStandard ||
		settings["max_input_message"] != "" ||
		settings["max_duration_seconds"] != float64(0) ||
		settings["max_duration_mode"] != config.DefaultMaxDurationMode ||
		settings["max_duration_notice"] != "" {
		t.Fatalf("regular guard/duration defaults mismatch: %+v", settings)
	}
	tm := settings["takeover_mode"].(map[string]any)
	if tm["keyword_block_enabled"] != false || tm["max_input_tokens"] != float64(0) ||
		tm["max_duration_seconds"] != float64(0) || tm["max_duration_mode"] != config.DefaultMaxDurationMode {
		t.Fatalf("takeover guard/duration defaults mismatch: %+v", tm)
	}

	// 2. 非法参数全部 400
	for _, bad := range []map[string]any{
		{"keyword_block_mode": "invalid"},
		{"max_input_mode": "auth_chat_reply"},
		{"max_input_tokens": -1},
		{"max_input_chars": -5},
		{"max_duration_seconds": -1},
		{"max_duration_seconds": 1},
		{"max_duration_seconds": 9},
		{"max_duration_seconds": 3601},
		{"max_duration_mode": "bad_mode"},
		{"takeover_mode": map[string]any{"keyword_block_mode": "bad"}},
		{"takeover_mode": map[string]any{"max_input_mode": "bad"}},
		{"takeover_mode": map[string]any{"max_input_tokens": -1}},
		{"takeover_mode": map[string]any{"max_input_chars": -1}},
		{"takeover_mode": map[string]any{"max_duration_seconds": 5}},
		{"takeover_mode": map[string]any{"max_duration_seconds": 4000}},
		{"takeover_mode": map[string]any{"max_duration_mode": "auth_chat_reply"}},
	} {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": bad})
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid guard setting %v accepted: status=%d", bad, resp.StatusCode)
		}
	}

	// 3. 常规与 takeover_mode 独立写入、持久化、热生效
	putResp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
		"settings": map[string]any{
			"keyword_block_enabled": true,
			"keyword_block_rules":   "bad1\r\n\r\n bad2 \n",
			"keyword_block_mode":    "chat_reply",
			"keyword_block_message": "自定义常规拦截",
			"max_input_tokens":      12000,
			"max_input_chars":       40000,
			"max_input_mode":        "chat_reply",
			"max_input_message":     "常规超限提示",
			"max_duration_seconds":  595,
			"max_duration_mode":     "standard",
			"max_duration_notice":   "\n[常规超时]",
			"takeover_mode": map[string]any{
				"keyword_block_enabled": true,
				"keyword_block_rules":   "tk1\ntk2",
				"keyword_block_mode":    "standard",
				"keyword_block_message": "接管拦截",
				"max_input_tokens":      8000,
				"max_input_chars":       20000,
				"max_input_mode":        "standard",
				"max_input_message":     "接管超限",
				"max_duration_seconds":  300,
				"max_duration_mode":     "chat_reply",
				"max_duration_notice":   "[接管超时]",
			},
		},
	})
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("valid guard settings PUT status=%d", putResp.StatusCode)
	}

	config.InvalidateCache()
	p := config.GetProvider()
	if !p.KeywordBlockEnabled() || p.KeywordBlockRules() != "bad1\nbad2" || p.KeywordBlockMode() != config.InterceptModeChatReply ||
		p.KeywordBlockMessage() != "自定义常规拦截" || p.MaxInputTokens() != 12000 || p.MaxInputChars() != 40000 ||
		p.MaxInputMode() != config.InterceptModeChatReply || p.MaxInputMessage() != "常规超限提示" ||
		p.MaxDurationSeconds() != 595 || p.MaxDurationMode() != config.InterceptModeStandard || p.MaxDurationNotice() != "\n[常规超时]" {
		t.Fatalf("regular policy persistence mismatch: %+v", p.RequestPolicy())
	}
	tk := p.TakeoverModeSettings()
	if !tk.KeywordBlockEnabled || tk.KeywordBlockRules != "tk1\ntk2" || tk.KeywordBlockMode != config.InterceptModeStandard ||
		tk.KeywordBlockMessage != "接管拦截" || tk.MaxInputTokens != 8000 || tk.MaxInputChars != 20000 ||
		tk.MaxInputMode != config.InterceptModeStandard || tk.MaxInputMessage != "接管超限" ||
		tk.MaxDurationSeconds != 300 || tk.MaxDurationMode != config.InterceptModeChatReply || tk.MaxDurationNotice != "[接管超时]" {
		t.Fatalf("takeover policy persistence mismatch: %+v", tk)
	}
}

func TestGracefulMaxDuration_ReviewFixRegressions(t *testing.T) {
	t.Run("聚合与非流式路径已收部分内容后触发超时仍完整交付并记为超时收尾", func(t *testing.T) {
		const projPart = "proj-partial-collect"
		app, _, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			// 模拟上游先发局部 usageMetadata（candidatesTokenCount=0）+ 思考帧 + 正文帧，随后阻塞至 genCtx 到期。
			// StreamChatCollect 在此场景返回 (partialResp, truncated=true, err=nil)！
			frames := []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"先分析问题核心步骤"}]}}],"usageMetadata":{"promptTokenCount":42,"candidatesTokenCount":0,"totalTokenCount":42}}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"已经生成的部分正文内容"}]}}]}`,
			}
			for _, f := range frames {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", f)
				if flusher != nil {
					flusher.Flush()
				}
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				return
			}
		}, func(c *config.AppConfig) {
			c.ForceReturnThoughts = true
			c.NonStreamMode = config.NonStreamModeUpstreamStream
			c.MaxDurationSeconds = 10
		})
		pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projPart, Key: "AQ.DummyPartKey00001"}}, "")

		call := func(path, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+pubToken)
			req.Header.Set("Content-Type", "application/json")
			ctx := context.WithValue(req.Context(), reqStartKey{}, time.Now().Add(-9820*time.Millisecond))
			ctx = context.WithValue(ctx, vertex.RequestIDKey{}, reqID24())
			w := httptest.NewRecorder()
			app.handlePublicRace(w, req.WithContext(ctx))
			return w
		}

		// 1. OpenAI 非流式（upstream_stream 走 StreamChatCollect 返回 partialResp, err=nil）
		wOAIUnary := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"分析一下"}]}`)
		bodyOAIUnary := wOAIUnary.Body.String()
		if wOAIUnary.Code != http.StatusOK ||
			!strings.Contains(bodyOAIUnary, "已经生成的部分正文内容") ||
			!strings.Contains(bodyOAIUnary, `\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]`) ||
			!strings.Contains(bodyOAIUnary, `"finish_reason":"stop"`) ||
			!strings.Contains(bodyOAIUnary, `"prompt_tokens":42`) ||
			!strings.Contains(bodyOAIUnary, `"reasoning_tokens":`) {
			t.Fatalf("OpenAI upstream_stream partial graceful timeout failed: code=%d body=%s", wOAIUnary.Code, bodyOAIUnary)
		}

		// 2. OpenAI 假流式聚合（-假流式 走 StreamChatCollect）
		wOAIFake := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro-假流式","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"分析一下"}]}`)
		bodyOAIFake := wOAIFake.Body.String()
		if wOAIFake.Code != http.StatusOK ||
			!strings.Contains(bodyOAIFake, "已经生成的部分正文内容") ||
			!strings.Contains(bodyOAIFake, `\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]`) ||
			!strings.Contains(bodyOAIFake, `"finish_reason":"stop"`) ||
			!strings.Contains(bodyOAIFake, `"prompt_tokens":42`) ||
			!strings.Contains(bodyOAIFake, `"reasoning_tokens":`) ||
			!strings.HasSuffix(bodyOAIFake, "data: [DONE]\n\n") {
			t.Fatalf("OpenAI fake-stream partial graceful timeout failed: code=%d body=%s", wOAIFake.Code, bodyOAIFake)
		}

		// 3. Gemini 非流式（upstream_stream 走 StreamChatCollect）
		wGemUnary := call("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", `{"generationConfig":{"thinkingConfig":{"includeThoughts":true}},"contents":[{"role":"user","parts":[{"text":"分析一下"}]}]}`)
		bodyGemUnary := wGemUnary.Body.String()
		if wGemUnary.Code != http.StatusOK ||
			!strings.Contains(bodyGemUnary, "已经生成的部分正文内容") ||
			!strings.Contains(bodyGemUnary, `\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]`) ||
			!strings.Contains(bodyGemUnary, `"finishReason":"STOP"`) ||
			!strings.Contains(bodyGemUnary, `"promptTokenCount":42`) ||
			!strings.Contains(bodyGemUnary, `"thoughtsTokenCount":`) {
			t.Fatalf("Gemini upstream_stream partial graceful timeout failed: code=%d body=%s", wGemUnary.Code, bodyGemUnary)
		}

		// 4. Gemini 假流式聚合（-假流式 走 StreamChatCollect）
		wGemFake := call("/express/yes/v1beta/models/gemini-2.5-pro-假流式:streamGenerateContent", `{"generationConfig":{"thinkingConfig":{"includeThoughts":true}},"contents":[{"role":"user","parts":[{"text":"分析一下"}]}]}`)
		bodyGemFake := wGemFake.Body.String()
		if wGemFake.Code != http.StatusOK ||
			!strings.Contains(bodyGemFake, "已经生成的部分正文内容") ||
			!strings.Contains(bodyGemFake, `\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]`) ||
			!strings.Contains(bodyGemFake, `"finishReason":"STOP"`) ||
			!strings.Contains(bodyGemFake, `"promptTokenCount":42`) ||
			!strings.Contains(bodyGemFake, `"thoughtsTokenCount":`) {
			t.Fatalf("Gemini fake-stream partial graceful timeout failed: code=%d body=%s", wGemFake.Code, bodyGemFake)
		}

		// 5. OpenAI 真流式带中途局部 usageMetadata（prompt=42, candidates=0）+ 思考帧：
		// 核验本地记账绝不被中间 0 覆盖、UsageSource="estimated"、思考 token 不双重计入、总账闭合！
		wOAIReal := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"分析一下"}]}`)
		if wOAIReal.Code != http.StatusOK || !strings.Contains(wOAIReal.Body.String(), `"prompt_tokens":42`) {
			t.Fatalf("OpenAI real stream with partial usageMetadata failed: code=%d body=%s", wOAIReal.Code, wOAIReal.Body.String())
		}

		if err := stats.FlushNow(); err != nil {
			t.Fatal(err)
		}
		hist, err := store.History(1, 20)
		if err != nil || len(hist.Items) < 5 {
			t.Fatalf("expected >=5 records, got %d err=%v", len(hist.Items), err)
		}
		wantContentEst := vertex.NewStreamTokenEstimator()
		wantContentEst.ObserveText("已经生成的部分正文内容")
		wantContentEst.ObserveText(defaultMaxDurationNotice)
		wantThoughtEst := vertex.NewStreamTokenEstimator()
		wantThoughtEst.ObserveParts([]transform.Part{{Thought: true, Text: "先分析问题核心步骤"}})
		for _, it := range hist.Items {
			if !it.Success || it.StatusCode != http.StatusOK || it.FinishReason != "TIMEOUT_STOP" ||
				!strings.Contains(it.ToolTransportAudit, `"graceful_timeout":true`) {
				t.Fatalf("partial graceful timeout record status wrong: %+v", it)
			}
			if it.Channel != "express" || it.UsageSource != "estimated" {
				t.Fatalf("graceful timeout must keep channel=express & usage_source=estimated, got channel=%q source=%q", it.Channel, it.UsageSource)
			}
			if it.PromptTokens != 42 {
				t.Fatalf("expected upstream prompt_tokens=42, got %d", it.PromptTokens)
			}
			if it.CandidatesTokens != wantContentEst.ContentTokens() {
				t.Fatalf("CandidatesTokens=%d, want non-thought content tokens %d (must not double-count thoughts)", it.CandidatesTokens, wantContentEst.ContentTokens())
			}
			if it.ThoughtTokens != wantThoughtEst.ThoughtTokens() || it.ThoughtTokens <= 0 {
				t.Fatalf("ThoughtTokens=%d, want %d", it.ThoughtTokens, wantThoughtEst.ThoughtTokens())
			}
			if it.TotalTokens != it.PromptTokens+it.CandidatesTokens+it.ThoughtTokens {
				t.Fatalf("TotalTokens not closed: total=%d prompt=%d cand=%d thought=%d", it.TotalTokens, it.PromptTokens, it.CandidatesTokens, it.ThoughtTokens)
			}
		}
	})

	t.Run("交付 200 超时收尾后客户端立即断连（ctx canceled）仍准确记为 200 TIMEOUT_STOP", func(t *testing.T) {
		_, _, store, _ := newTestServerWithStoreAndPublic(t, nil, nil)
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		reqID := reqID24()
		canceledCtx = context.WithValue(canceledCtx, vertex.RequestIDKey{}, reqID)
		canceledCtx = withGracefulTimeoutAudit(canceledCtx, 10, 7)

		h := &handler{cfg: config.GetProvider()}
		resolved := transform.ResolveModel("gemini-2.5-pro", h.cfg)
		h.recordUsageSimpleWithIntercept(
			canceledCtx, resolved, nil,
			true, http.StatusOK, formatGracefulTimeoutReason(10),
			20, 15, 42,
			100*time.Millisecond, 50*time.Millisecond, 150*time.Millisecond,
			true, transform.StreamModeTrue, "TIMEOUT_STOP", "", false,
		)
		if err := stats.FlushNow(); err != nil {
			t.Fatal(err)
		}
		hist, err := store.History(1, 5)
		if err != nil || len(hist.Items) != 1 {
			t.Fatalf("expected 1 usage record, got %d err=%v", len(hist.Items), err)
		}
		got := hist.Items[0]
		if !got.Success || got.StatusCode != http.StatusOK || got.FinishReason != "TIMEOUT_STOP" ||
			strings.Contains(got.ErrorReason, "client canceled") ||
			!strings.Contains(got.ToolTransportAudit, `"graceful_timeout":true`) ||
			got.PromptTokens != 20 || got.CandidatesTokens != 15 || got.ThoughtTokens != 7 || got.TotalTokens != 42 {
			t.Fatalf("post-delivery client disconnect corrupted graceful timeout record: %+v", got)
		}
	})
}

func TestMaxDuration_StandardMode(t *testing.T) {
	const projStd = "proj-maxdur-standard"
	app, _, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"先输出一部分内容\"}]}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"too-late"}]},"finishReason":"STOP"}]}`)
		}
	}, func(c *config.AppConfig) {
		// 故意开启全局 chat_reply，核验 max_duration_mode=standard 严格返回标准 504 错误而不被改写为 HTTP 200。
		c.ErrorResponseMode = config.ErrorResponseModeChatReply
		c.MaxDurationSeconds = 10
		c.MaxDurationMode = config.InterceptModeStandard
		c.PublicHistoryFields = &[]string{"record_id", "raw_status", "finish_reason", "status", "success"}
	})
	pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projStd, Key: "AQ.DummyStdKey00001"}}, "")

	call := func(path, body string, elapsed time.Duration) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+pubToken)
		req.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(req.Context(), reqStartKey{}, time.Now().Add(-elapsed))
		ctx = context.WithValue(ctx, vertex.RequestIDKey{}, reqID24())
		w := httptest.NewRecorder()
		app.handlePublicRace(w, req.WithContext(ctx))
		return w
	}

	// 1. OpenAI 非流式：直接返回标准 HTTP 504 JSON
	wOAIUnary := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"wait"}]}`, 10500*time.Millisecond)
	if wOAIUnary.Code != http.StatusGatewayTimeout ||
		!strings.Contains(wOAIUnary.Body.String(), `"code":"max_duration_exceeded"`) ||
		!strings.Contains(wOAIUnary.Body.String(), "HTTP 504 | 请求已达到服务端设定的最大处理时长（10 秒），处理已终止") {
		t.Fatalf("OpenAI unary standard max_duration failed: code=%d body=%s", wOAIUnary.Code, wOAIUnary.Body.String())
	}

	// 2. Gemini 非流式：直接返回标准 HTTP 504 JSON
	wGemUnary := call("/express/yes/v1beta/models/gemini-2.5-pro:generateContent", `{"contents":[{"role":"user","parts":[{"text":"wait"}]}]}`, 10500*time.Millisecond)
	if wGemUnary.Code != http.StatusGatewayTimeout ||
		!strings.Contains(wGemUnary.Body.String(), `"status":"DEADLINE_EXCEEDED"`) ||
		!strings.Contains(wGemUnary.Body.String(), "HTTP 504 | 请求已达到服务端设定的最大处理时长（10 秒），处理已终止") {
		t.Fatalf("Gemini unary standard max_duration failed: code=%d body=%s", wGemUnary.Code, wGemUnary.Body.String())
	}

	// 3. OpenAI 假流式聚合（未写 SSE 响应头）：直接返回标准 HTTP 504 JSON
	wOAIFake := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro-假流式","stream":true,"messages":[{"role":"user","content":"wait"}]}`, 9850*time.Millisecond)
	if wOAIFake.Code != http.StatusGatewayTimeout ||
		!strings.Contains(wOAIFake.Body.String(), `"code":"max_duration_exceeded"`) ||
		strings.Contains(wOAIFake.Body.String(), "先输出一部分内容") {
		t.Fatalf("OpenAI aggregate standard max_duration failed: code=%d body=%s", wOAIFake.Code, wOAIFake.Body.String())
	}

	// 4. Gemini 假流式聚合（未写 SSE 响应头）：直接返回标准 HTTP 504 JSON
	wGemFake := call("/express/yes/v1beta/models/gemini-2.5-pro-假流式:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"wait"}]}]}`, 9850*time.Millisecond)
	if wGemFake.Code != http.StatusGatewayTimeout ||
		!strings.Contains(wGemFake.Body.String(), `"status":"DEADLINE_EXCEEDED"`) ||
		strings.Contains(wGemFake.Body.String(), "先输出一部分内容") {
		t.Fatalf("Gemini aggregate standard max_duration failed: code=%d body=%s", wGemFake.Code, wGemFake.Body.String())
	}

	// 5. OpenAI 真流式（已写 SSE 响应头）：输出 504 错误帧 + [DONE]，不伪造 finish_reason="stop" 且不附带收尾提示
	wOAIStream := call("/express/yes/v1/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"stream"}]}`, 9850*time.Millisecond)
	oaiStreamBody := wOAIStream.Body.String()
	if wOAIStream.Code != http.StatusOK ||
		!strings.Contains(oaiStreamBody, "先输出一部分内容") ||
		!strings.Contains(oaiStreamBody, `"code":"max_duration_exceeded"`) ||
		!strings.Contains(oaiStreamBody, "HTTP 504 | 请求已达到服务端设定的最大处理时长（10 秒），处理已终止") ||
		strings.Contains(oaiStreamBody, `"finish_reason":"stop"`) ||
		strings.Contains(oaiStreamBody, "已自动结束输出") ||
		!strings.HasSuffix(oaiStreamBody, "data: [DONE]\n\n") {
		t.Fatalf("OpenAI stream standard max_duration failed: code=%d body=%s", wOAIStream.Code, oaiStreamBody)
	}

	// 6. Gemini 真流式（已写 SSE 响应头）：输出 504 错误帧，不伪造 finishReason="STOP"
	wGemStream := call("/express/yes/v1beta/models/gemini-2.5-pro:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"stream"}]}]}`, 9850*time.Millisecond)
	gemStreamBody := wGemStream.Body.String()
	if wGemStream.Code != http.StatusOK ||
		!strings.Contains(gemStreamBody, "先输出一部分内容") ||
		!strings.Contains(gemStreamBody, `"status":"DEADLINE_EXCEEDED"`) ||
		!strings.Contains(gemStreamBody, "HTTP 504 | 请求已达到服务端设定的最大处理时长（10 秒），处理已终止") ||
		strings.Contains(gemStreamBody, `"finishReason":"STOP"`) ||
		strings.Contains(gemStreamBody, "已自动结束输出") {
		t.Fatalf("Gemini stream standard max_duration failed: code=%d body=%s", wGemStream.Code, gemStreamBody)
	}

	// 7. 核验 DB usage_log 与 /status 历史渲染均为 504 失败而非「超时收尾」
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := store.History(1, 20)
	if err != nil || len(hist.Items) < 6 {
		t.Fatalf("expected >=6 records, got %d err=%v", len(hist.Items), err)
	}
	for _, it := range hist.Items {
		if it.Success || it.StatusCode != http.StatusGatewayTimeout || it.FinishReason == "TIMEOUT_STOP" ||
			strings.Contains(it.ToolTransportAudit, `"graceful_timeout":true`) ||
			!strings.Contains(it.ErrorReason, "HTTP 504 |") {
			t.Fatalf("standard max_duration usage_log mismatch: %+v", it)
		}
	}

	app.status.invalidateAll()
	var statusResp struct {
		History []map[string]any `json:"history"`
	}
	if err := json.Unmarshal(app.publicStatusPageJSON(false, 1, 20), &statusResp); err != nil {
		t.Fatal(err)
	}
	if len(statusResp.History) < 6 {
		t.Fatalf("expected >=6 history rows, got %d", len(statusResp.History))
	}
	for _, row := range statusResp.History {
		if row["raw_status"] == "超时收尾 (¬_¬)" || row["success"] != false || row["status"] != float64(http.StatusGatewayTimeout) {
			t.Fatalf("standard max_duration /status row mismatch: %+v", row)
		}
	}
}
