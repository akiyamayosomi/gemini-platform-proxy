package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestErrorResponse_FourPartThreePartAndTranslationMatrix(t *testing.T) {
	t.Run("Google ErrorInfo 三层字典与 Gemini error.details 完整保留", func(t *testing.T) {
		cases := []struct {
			name        string
			status      int
			upstream    string
			wantCode    string
			wantTrans   string
			wantPassSub string
			wantDetails int
		}{
			{
				name:        "API_KEY_INVALID",
				status:      401,
				upstream:    `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"API key not valid. Please pass a valid API key.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID","domain":"googleapis.com"},{"@type":"type.googleapis.com/google.rpc.Help","links":[{"url":"https://cloud.google.com"}]}]}}`,
				wantCode:    "upstream_api_key_invalid",
				wantTrans:   "API 密钥无效",
				wantPassSub: "UNAUTHENTICATED: API key not valid.",
				wantDetails: 2,
			},
			{
				name:        "BILLING_DISABLED",
				status:      403,
				upstream:    `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"This API method requires billing to be enabled.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"BILLING_DISABLED","domain":"googleapis.com"}]}}`,
				wantCode:    "upstream_billing_disabled",
				wantTrans:   "结算",
				wantPassSub: "[BILLING_DISABLED]",
				wantDetails: 1,
			},
			{
				name:        "SERVICE_DISABLED",
				status:      403,
				upstream:    `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Vertex AI API has not been used in project visitor-proj before or it is disabled.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED","domain":"googleapis.com"}]}}`,
				wantCode:    "upstream_service_disabled",
				wantTrans:   "尚未启用",
				wantPassSub: "[SERVICE_DISABLED]",
				wantDetails: 1,
			},
			{
				name:        "USER_PROJECT_DENIED",
				status:      403,
				upstream:    `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Caller does not have required permission to use project visitor-proj.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"USER_PROJECT_DENIED","domain":"googleapis.com"}]}}`,
				wantCode:    "upstream_project_denied",
				wantTrans:   "无权访问",
				wantPassSub: "[USER_PROJECT_DENIED]",
				wantDetails: 1,
			},
			{
				name:        "context_length_exceeded",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576)."}}`,
				wantCode:    "context_length_exceeded",
				wantTrans:   "Token 数量超出模型上限",
				wantPassSub: "exceeds the maximum number of tokens",
			},
			{
				name:        "empty_contents",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"contents is required and must not be empty."}}`,
				wantCode:    "empty_messages",
				wantTrans:   "messages/contents 为空",
				wantPassSub: "contents is required",
			},
			{
				name:        "thought_signature_missing",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts."}}`,
				wantCode:    "thought_signature_invalid",
				wantTrans:   "thought_signature",
				wantPassSub: "missing a thought_signature",
			},
			{
				name:        "unsupported_location",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"FAILED_PRECONDITION","message":"User location is not supported for the API use."}}`,
				wantCode:    "unsupported_location",
				wantTrans:   "出口地区不受",
				wantPassSub: "User location is not supported",
			},
			{
				name:        "unsupported_model_turn_ending",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Requests ending with a model turn are not supported."}}`,
				wantCode:    "unsupported_model_turn_ending",
				wantTrans:   "不支持以 assistant / model 消息结尾",
				wantPassSub: "Requests ending with a model turn are not supported",
			},
			{
				name:        "model_not_found",
				status:      404,
				upstream:    `{"error":{"code":404,"status":"NOT_FOUND","message":"Publisher Model projects/visitor-proj/locations/global/publishers/google/models/bad-model was not found."}}`,
				wantCode:    "model_not_found",
				wantTrans:   "模型不存在",
				wantPassSub: "projects/visitor-proj/locations/global",
			},
			{
				name:        "tool_or_schema_invalid",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid JSON payload received in function_declarations response_schema."}}`,
				wantCode:    "invalid_tool_or_schema",
				wantTrans:   "Schema",
				wantPassSub: "function_declarations",
			},
			{
				name:        "multimodal_invalid",
				status:      400,
				upstream:    `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Unable to process input image due to unsupported mime_type."}}`,
				wantCode:    "invalid_multimodal_input",
				wantTrans:   "多模态",
				wantPassSub: "unsupported mime_type",
			},
		}

		pubCtx := withErrorRenderContext(context.Background(), errorRenderContext{MaskProjects: false})
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ve := &vertex.VertexError{
					Code:             tc.status,
					Message:          "upstream failed",
					UpstreamResponse: tc.upstream,
				}
				spec := buildProxyErrorFromVertex(pubCtx, ve)
				msg := spec.formattedMessage()
				parts := strings.Split(msg, " | ")
				if len(parts) != 4 {
					t.Fatalf("expected 4-part format, got %d parts: %q", len(parts), msg)
				}
				if parts[0] != fmt.Sprintf("HTTP %d", tc.status) {
					t.Fatalf("part[0]=%q, want HTTP %d", parts[0], tc.status)
				}
				if spec.errorCode() != tc.wantCode || !strings.Contains(parts[1], tc.wantTrans) {
					t.Fatalf("code=%q trans=%q, want code=%q trans contains %q", spec.errorCode(), parts[1], tc.wantCode, tc.wantTrans)
				}
				if !strings.Contains(parts[3], tc.wantPassSub) {
					t.Fatalf("passthrough=%q missing %q", parts[3], tc.wantPassSub)
				}
				if strings.Contains(msg, `{"error"`) || strings.Contains(msg, "| Raw:") || strings.Contains(msg, "| Upstream:") {
					t.Fatalf("message must not embed raw JSON or legacy Raw/Upstream labels: %q", msg)
				}
				if tc.wantDetails > 0 && len(spec.Details) != tc.wantDetails {
					t.Fatalf("details len=%d, want %d (%v)", len(spec.Details), tc.wantDetails, spec.Details)
				}
			})
		}
	})

	t.Run("无上游原文严格三段式与 504 不再冠以服务内部错误", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			ve     *vertex.VertexError
			status int
		}{
			{"400-local", vertex.NewInvalidArgumentError("缺少必要字段", nil), 400},
			{"403-local", vertex.NewPermissionDeniedError("", nil), 403},
			{"413-local", vertex.NewPayloadTooLargeError("请求体超过限制", nil), 413},
			{"500-local", vertex.NewInternalError("internal server error", nil), 500},
			{"503-admin-stop", vertex.NewUnavailableError("请求已被管理员强制停止", errStoppedByAdmin), 503},
			{"503-update-drain", updateDrainError(), 503},
			{"504-timeout", (&vertex.VertexError{Code: 504, Status: "DEADLINE_EXCEEDED", Kind: "timeout"}).WithCause(context.DeadlineExceeded), 504},
		} {
			t.Run(tc.name, func(t *testing.T) {
				spec := buildProxyErrorFromVertex(context.Background(), tc.ve)
				msg := spec.formattedMessage()
				parts := strings.Split(msg, " | ")
				if len(parts) != 3 {
					t.Fatalf("expected 3-part format when no upstream text, got %d parts: %q", len(parts), msg)
				}
				if parts[0] != fmt.Sprintf("HTTP %d", tc.status) {
					t.Fatalf("part[0]=%q, want HTTP %d", parts[0], tc.status)
				}
				if tc.status == 504 && strings.Contains(msg, "服务内部错误") {
					t.Fatalf("504 must not be labeled 服务内部错误: %q", msg)
				}
			})
		}
	})

	t.Run("OpenAI 401 使用 authentication_error 与 403 使用 permission_error 且透传 429 Retry-After", func(t *testing.T) {
		o := &OpenAIHandler{}
		w401 := httptest.NewRecorder()
		ve401 := &vertex.VertexError{
			Code:             http.StatusUnauthorized,
			Kind:             "auth",
			Status:           vertex.StatusUnauthenticated,
			UpstreamResponse: `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"Request had invalid authentication credentials."}}`,
		}
		st, wrote := o.writeVertexError(w401, context.Background(), ve401)
		if !wrote || st != http.StatusUnauthorized || w401.Code != http.StatusUnauthorized {
			t.Fatalf("401 writeVertexError status=%d http=%d wrote=%v", st, w401.Code, wrote)
		}
		var body401 transform.OpenAIErrorResponse
		if err := json.Unmarshal(w401.Body.Bytes(), &body401); err != nil {
			t.Fatal(err)
		}
		if body401.Error.Type != transform.OpenAIErrTypeAuth {
			t.Fatalf("OpenAI upstream 401 type=%q, want %q", body401.Error.Type, transform.OpenAIErrTypeAuth)
		}
		if w401.Header().Get(proxyErrorCodeHeader) == "" {
			t.Fatal("missing X-Proxy-Error-Code header")
		}

		w429 := httptest.NewRecorder()
		ve429 := vertex.NewRateLimitError("quota", 17, nil)
		ve429.UpstreamResponse = `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource exhausted."}}`
		o.writeVertexError(w429, context.Background(), ve429)
		if w429.Code != http.StatusTooManyRequests || w429.Header().Get("Retry-After") != "17" {
			t.Fatalf("429 expected Retry-After=17, got status=%d Retry-After=%q", w429.Code, w429.Header().Get("Retry-After"))
		}

		wDrain := httptest.NewRecorder()
		o.writeVertexError(wDrain, context.Background(), updateDrainError())
		if wDrain.Code != http.StatusServiceUnavailable || wDrain.Header().Get("Retry-After") != "3" {
			t.Fatalf("OpenAI update drain expected 503 with Retry-After=3, got status=%d Retry-After=%q", wDrain.Code, wDrain.Header().Get("Retry-After"))
		}
	})

	t.Run("超长透传原文按 700 字符截断且不塞原始转义 JSON", func(t *testing.T) {
		longText := strings.Repeat("A", 1200)
		ve := &vertex.VertexError{
			Code:             http.StatusBadRequest,
			UpstreamResponse: fmt.Sprintf(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":%q}}`, longText),
		}
		spec := buildProxyErrorFromVertex(context.Background(), ve)
		if len([]rune(spec.Passthrough)) > maxPassthroughRunes+3 {
			t.Fatalf("passthrough not truncated: runes=%d", len([]rune(spec.Passthrough)))
		}
		if !strings.HasSuffix(spec.Passthrough, "...") {
			t.Fatalf("expected truncated passthrough ending with ..., got %q", spec.Passthrough[len(spec.Passthrough)-20:])
		}
	})
}

func TestErrorResponse_RetryTimeoutFormatAndUsageLogAudit(t *testing.T) {
	ve := &vertex.VertexError{
		Code:               http.StatusGatewayTimeout,
		Status:             "DEADLINE_EXCEEDED",
		Kind:               "timeout",
		RetryCount:         5,
		LastUpstreamStatus: http.StatusTooManyRequests,
		LastUpstreamError:  `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded for projects/visitor-proj/locations/global"}}`,
	}
	pubCtx := withErrorRenderContext(context.Background(), errorRenderContext{MaskProjects: false})
	spec := buildProxyErrorFromVertex(pubCtx, ve)
	msg := spec.formattedMessage()
	parts := strings.Split(msg, " | ")
	if len(parts) != 4 {
		t.Fatalf("retry timeout expected 4-part format, got %q", msg)
	}
	if parts[0] != "HTTP 504" ||
		parts[1] != "多次自动重试后仍未获得上游有效响应，请求已超时（共尝试 5 次，最近状态 HTTP 429）" ||
		!strings.Contains(parts[3], "Quota exceeded for projects/visitor-proj/locations/global") {
		t.Fatalf("unexpected retry timeout message: %q", msg)
	}

	// 验证 requestTerminalError + geminiTerminalResult 在 requestCtx 超时时继承 RetryCount 并保留 usage_log 摘要。
	reqCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	wire, detail := geminiTerminalResult(pubCtx, reqCtx, "", ve)
	if wire == nil || wire.Code != http.StatusGatewayTimeout || wire.RetryCount != 5 || wire.LastUpstreamStatus != 429 {
		t.Fatalf("requestTerminalError lost retry context: %+v", wire)
	}
	if !strings.Contains(detail, "5 attempts") || !strings.Contains(detail, "last HTTP 429") || !strings.Contains(detail, "Quota exceeded") {
		t.Fatalf("usage_log audit detail missing last upstream failure summary: %q", detail)
	}

	// 验证 usage_recorder.recordUsage 在 DeadlineExceeded 时保留该摘要而非覆写为空洞文案。
	database, err := db.Open(filepath.Join(t.TempDir(), "retry-timeout-usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()

	h := &handler{cfg: config.StaticProvider(config.DefaultConfig())}
	resolved := transform.ResolveModel("gemini-2.5-flash", h.cfg)
	h.recordUsageSimple(reqCtx, resolved, nil, false, http.StatusGatewayTimeout, detail, 10, 0, 10, time.Second, 0, time.Second, true, transform.StreamModeTrue, "", "")
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := store.History(1, 5)
	if err != nil || len(hist.Items) != 1 {
		t.Fatalf("history len=%d err=%v", len(hist.Items), err)
	}
	if !strings.Contains(hist.Items[0].ErrorReason, "last HTTP 429") || !strings.Contains(hist.Items[0].ErrorReason, "Quota exceeded") {
		t.Fatalf("usage_log error_reason lost retry summary: %q", hist.Items[0].ErrorReason)
	}
}

func TestErrorResponse_AntiLeakSanitizerAndProjectIDIsolation(t *testing.T) {
	dirty := `Express returned HTTP 500: streamScan failed on [Express] HK-Node-01 proxy_node=nodeA ` +
		`socks5://user:pass@10.0.0.8:1080 dial tcp 127.0.0.1:9000: ` +
		`key=AIzaSySecretKey1234567890abcd AQ.SecretToken1234567890 sk-secret-abc123456789 ` +
		`vxe1.SecretBundle1234567890 dp1.PartOne12345.PartTwo67890 continuationToken="ckpt_secret_xyz" ` +
		`projects/my-secret-proj/locations/global /api/admin/settings /app/internal/api/handler.go:42 ` +
		`SQLITE_BUSY: database is locked goroutine 7 [running]: github.com/akiyamayosomi/gemini-platform-proxy/internal/api.foo()`

	// 1. 个人服务：全量脱敏，且 projects/my-secret-proj -> projects/[REDACTED]
	personalClean := sanitizeOutboundErrorText(dirty, true)
	for _, forbidden := range []string{
		"AIzaSySecret", "AQ.SecretToken", "sk-secret", "vxe1.Secret", "dp1.PartOne",
		"ckpt_secret_xyz", "socks5://", "10.0.0.8", "127.0.0.1", "HK-Node-01",
		"nodeA", "Express returned", "streamScan", "/api/admin", "handler.go:42",
		"SQLITE_BUSY", "database is locked", "goroutine 7", "github.com/akiyamayosomi",
		"my-secret-proj",
	} {
		if strings.Contains(personalClean, forbidden) {
			t.Fatalf("personal sanitizer leaked %q in: %q", forbidden, personalClean)
		}
	}
	if !strings.Contains(personalClean, "projects/[REDACTED]") {
		t.Fatalf("personal sanitizer must replace projects/<id> with projects/[REDACTED], got: %q", personalClean)
	}

	// 2. 公共服务：保留用户自己的 project_id，但依然严格脱敏密钥与其他内部信息
	publicClean := sanitizeOutboundErrorText(dirty, false)
	if !strings.Contains(publicClean, "projects/my-secret-proj") {
		t.Fatalf("public sanitizer must preserve user's own project_id, got: %q", publicClean)
	}
	for _, forbidden := range []string{"AIzaSySecret", "AQ.SecretToken", "sk-secret", "vxe1.Secret", "socks5://", "10.0.0.8", "goroutine 7"} {
		if strings.Contains(publicClean, forbidden) {
			t.Fatalf("public sanitizer leaked secret %q in: %q", forbidden, publicClean)
		}
	}

	// 3. Details 递归脱敏同样区分个人/公共 project_id 规则
	details := []any{
		map[string]any{
			"@type":    "type.googleapis.com/google.rpc.ErrorInfo",
			"reason":   "SERVICE_DISABLED",
			"metadata": map[string]any{"consumer": "projects/my-secret-proj", "api_key": "AIzaSySecretKey1234567890abcd"},
		},
	}
	persDetails := sanitizeErrorDetailsList(details, true)
	persBytes, _ := json.Marshal(persDetails)
	if strings.Contains(string(persBytes), "my-secret-proj") || strings.Contains(string(persBytes), "AIzaSySecret") {
		t.Fatalf("personal details leaked secret/project: %s", persBytes)
	}
	pubDetails := sanitizeErrorDetailsList(details, false)
	pubBytes, _ := json.Marshal(pubDetails)
	if !strings.Contains(string(pubBytes), "projects/my-secret-proj") || strings.Contains(string(pubBytes), "AIzaSySecret") {
		t.Fatalf("public details project/key rules broken: %s", pubBytes)
	}
}

func TestErrorResponse_ThreeModesTakeoverExpressNoAndStatsFidelity(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "test-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PublicService.ExpressGatewayEnabled = config.BoolPtr(true)
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfg.Express.Enabled = true
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{
		ID: "p-1", Name: "Personal", ProjectID: "personal-secret-proj", APIKey: "personal-secret-key",
	}}
	cfgPath := filepath.Join(dir, "config.json")
	cfgBytes, _ := json.MarshalIndent(cfg, "", "  ")
	if err := osWriteFile600(cfgPath, cfgBytes); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := osWriteFile600(keysPath, []byte("owner:sk-owner-mode-test:owner\n")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()

	database, err := db.Open(filepath.Join(dir, "modes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	store := db.NewUsageStore(database)
	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stats.Close)
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)

	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusBadRequest)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		st := int(upstreamStatus.Load())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(st)
		switch st {
		case http.StatusUnauthorized:
			fmt.Fprint(w, `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"API key not valid for projects/personal-secret-proj."}}`)
		default:
			fmt.Fprint(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Bad input on projects/personal-secret-proj/locations/global."}}`)
		}
	}))
	defer upstream.Close()

	provider := config.GetProvider()
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(nil), exitMgr)
	directSvc := express.New(express.Options{
		Direct:   true,
		Endpoint: upstream.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(provider) },
	})
	defer directSvc.Close()
	vc.SetExpressRaceOpeners(directSvc, directSvc)

	publicPool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(provider) },
		Endpoint: upstream.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "NodeA"}} },
	}, "")
	defer publicPool.Close()

	srv := NewServer(ServerDeps{
		Public: publicPool, VC: vc, Keys: keys, Cfg: provider,
		Exit: exitMgr, Entry: entryMgr, IR: irCache, Stats: store,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	pubBundle, err := sealCredentialBundle(provider.PublicService().PublicKey, []credentialAccount{{ProjectID: "visitor-proj", Key: "visitor-key"}})
	if err != nil {
		t.Fatal(err)
	}

	doPost := func(path, auth, body string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(raw)
	}

	// 1. standard（默认）：vxe1 解密失败返回 401，上游 400 返回 400；个人服务脱敏 project_id
	r1, b1 := doPost("/express/yes/v1/chat/completions", "vxe1.InvalidCiphertextPayload123456", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if r1.StatusCode != http.StatusUnauthorized || !strings.Contains(b1, "HTTP 401 |") {
		t.Fatalf("standard vxe1 decrypt fail expected 401, got %d: %s", r1.StatusCode, b1)
	}
	rPers, bPers := doPost("/v1beta/models/gemini-4-argon:generateContent", "sk-owner-mode-test", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	if rPers.StatusCode != http.StatusBadRequest || strings.Contains(bPers, "personal-secret-proj") || !strings.Contains(bPers, "projects/[REDACTED]") {
		t.Fatalf("personal service must mask project_id and return 400, got %d: %s", rPers.StatusCode, bPers)
	}

	// 2. auth_chat_reply：vxe1 解密失败返 200 聊天回复；上游 400 仍返标准 400；/express/no 始终返标准 401
	if err := config.WriteSettings(map[string]any{"error_response_mode": config.ErrorResponseModeAuthChatReply}); err != nil {
		t.Fatal(err)
	}
	r2, b2 := doPost("/express/yes/v1/chat/completions", "vxe1.InvalidCiphertextPayload123456", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if r2.StatusCode != http.StatusOK || !strings.Contains(b2, `"finish_reason":"stop"`) || !strings.Contains(b2, "HTTP 401 |") || strings.Contains(b2, `"error"`) {
		t.Fatalf("auth_chat_reply vxe1 decrypt fail expected 200 chat reply, got %d: %s", r2.StatusCode, b2)
	}
	r2No, b2No := doPost("/express/no/v1/chat/completions", "vxe1.InvalidCiphertextPayload123456", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if r2No.StatusCode != http.StatusUnauthorized || !strings.Contains(b2No, "HTTP 401 |") {
		t.Fatalf("/express/no must stay standard 401 even under auth_chat_reply, got %d: %s", r2No.StatusCode, b2No)
	}
	r2Up, b2Up := doPost("/express/yes/v1/chat/completions", pubBundle, `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if r2Up.StatusCode != http.StatusBadRequest || !strings.Contains(b2Up, "HTTP 400 |") {
		t.Fatalf("auth_chat_reply must keep upstream 400 as standard 400, got %d: %s", r2Up.StatusCode, b2Up)
	}

	// 3. chat_reply：全部 POST 生成接口报错均返 HTTP 200 聊天回复，且 usage_log 仍记录真实失败状态码 400 与 success=false！
	if err := config.WriteSettings(map[string]any{"error_response_mode": config.ErrorResponseModeChatReply}); err != nil {
		t.Fatal(err)
	}
	r3, b3 := doPost("/express/yes/v1/chat/completions", pubBundle, `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if r3.StatusCode != http.StatusOK || !strings.Contains(b3, `"finish_reason":"stop"`) || !strings.Contains(b3, "HTTP 400 |") || strings.Contains(b3, `"error"`) {
		t.Fatalf("chat_reply OpenAI unary expected 200 chat reply, got %d: %s", r3.StatusCode, b3)
	}
	// 流式同样 200 聊天回复 + [DONE]，绝无 error 帧
	r3s, b3s := doPost("/express/yes/v1/chat/completions", pubBundle, `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if r3s.StatusCode != http.StatusOK || !strings.HasSuffix(b3s, "data: [DONE]\n\n") || !strings.Contains(b3s, "HTTP 400 |") || strings.Contains(b3s, `"error"`) {
		t.Fatalf("chat_reply OpenAI stream expected 200 clean chat reply + [DONE], got %d: %s", r3s.StatusCode, b3s)
	}
	// /express/no 即使在 chat_reply 模式下仍保持标准 HTTP 400
	r3No, b3No := doPost("/express/no/v1beta/models/gemini-4-argon:generateContent", pubBundle, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	if r3No.StatusCode != http.StatusBadRequest || !strings.Contains(b3No, "HTTP 400 |") {
		t.Fatalf("/express/no under chat_reply must stay standard 400, got %d: %s", r3No.StatusCode, b3No)
	}
	// 非生成接口（/models, :countTokens, 405）即使在 chat_reply 下也保持标准 HTTP 状态码
	rCount, _ := doPost("/express/yes/v1beta/models/gemini-4-argon:countTokens", pubBundle, `{invalid`)
	if rCount.StatusCode != http.StatusBadRequest {
		t.Fatalf("countTokens under chat_reply must stay standard 400, got %d", rCount.StatusCode)
	}
	getChatReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1/chat/completions", nil)
	getChatReq.Header.Set("Authorization", "Bearer "+pubBundle)
	getChatResp, err := http.DefaultClient.Do(getChatReq)
	if err != nil {
		t.Fatal(err)
	}
	getChatResp.Body.Close()
	if getChatResp.StatusCode != http.StatusMethodNotAllowed || getChatResp.Header.Get("Allow") != http.MethodPost {
		t.Fatalf("GET /v1/chat/completions expected 405 with Allow=POST, got %d Allow=%q", getChatResp.StatusCode, getChatResp.Header.Get("Allow"))
	}

	// 验证统计保真：刚刚 chat_reply 返回 200 的那几条记录，usage_log 必须全部是 success=false 且 status_code=400！
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := store.History(1, 20)
	if err != nil || len(hist.Items) < 3 {
		t.Fatalf("expected >=3 usage records, got %d err=%v", len(hist.Items), err)
	}
	for _, it := range hist.Items {
		if it.Success || it.StatusCode != http.StatusBadRequest {
			t.Fatalf("stats fidelity violated under chat_reply: req=%s success=%v status=%d", it.ReqID, it.Success, it.StatusCode)
		}
	}

	// 4. /takeover-mode 独立配置覆写：常规 standard，takeover chat_reply
	if err := config.WriteSettings(map[string]any{
		"error_response_mode": config.ErrorResponseModeStandard,
		"takeover_mode":       map[string]any{"error_response_mode": config.ErrorResponseModeChatReply},
	}); err != nil {
		t.Fatal(err)
	}
	rReg, _ := doPost("/v1/chat/completions", "sk-owner-mode-test", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if rReg.StatusCode != http.StatusBadRequest {
		t.Fatalf("regular path with standard mode expected 400, got %d", rReg.StatusCode)
	}
	rTake, bTake := doPost("/takeover-mode/v1/chat/completions", "sk-owner-mode-test", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
	if rTake.StatusCode != http.StatusOK || !strings.Contains(bTake, "HTTP 400 |") || !strings.Contains(bTake, "projects/[REDACTED]") {
		t.Fatalf("/takeover-mode with takeover chat_reply expected 200 chat reply with masked project, got %d: %s", rTake.StatusCode, bTake)
	}
}

func TestErrorResponse_PayloadTooLarge413_AndRecoverSSE(t *testing.T) {
	// 1. 413 Payload Too Large（Gemini + OpenAI 精准识别 *http.MaxBytesError）
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("oversized payload must not reach upstream")
		w.WriteHeader(http.StatusOK)
	}, func(c *config.AppConfig) {
		c.MaxRequestMB = 1
	})

	oversized := `{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("x", (1<<20)+4096) + `"}]}]}`
	reqG, _ := http.NewRequest(http.MethodPost, fx.server.URL+"/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(oversized))
	reqG.Header.Set("X-Goog-Api-Key", "sk-test-key")
	respG, err := http.DefaultClient.Do(reqG)
	if err != nil {
		t.Fatal(err)
	}
	rawG, _ := io.ReadAll(respG.Body)
	respG.Body.Close()
	if respG.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(rawG), "HTTP 413 |") {
		t.Fatalf("Gemini oversized body expected 413, got %d: %s", respG.StatusCode, rawG)
	}

	oversizedOAI := `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"` + strings.Repeat("y", (1<<20)+4096) + `"}]}`
	reqO, _ := http.NewRequest(http.MethodPost, fx.server.URL+"/v1/chat/completions", strings.NewReader(oversizedOAI))
	reqO.Header.Set("Authorization", "Bearer sk-test-key")
	respO, err := http.DefaultClient.Do(reqO)
	if err != nil {
		t.Fatal(err)
	}
	rawO, _ := io.ReadAll(respO.Body)
	respO.Body.Close()
	if respO.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(rawO), "HTTP 413 |") || !strings.Contains(string(rawO), `"payload_too_large"`) {
		t.Fatalf("OpenAI oversized body expected 413, got %d: %s", respO.StatusCode, rawO)
	}

	// 2. withRecover 协议不串台 + 已写 SSE 头后改为发 SSE 错误帧
	mw := &middleware{cfg: config.StaticProvider(config.DefaultConfig())}

	// 2a. OpenAI 路径未写头 panic -> 500 OpenAI JSON，且不泄露 panic 文本
	recOAI := httptest.NewRecorder()
	mw.withRecover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("secret-db-password-boom")
	})).ServeHTTP(recOAI, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	if recOAI.Code != http.StatusInternalServerError {
		t.Fatalf("OpenAI panic expected 500, got %d", recOAI.Code)
	}
	var oaiErr transform.OpenAIErrorResponse
	if err := json.Unmarshal(recOAI.Body.Bytes(), &oaiErr); err != nil || oaiErr.Error.Type != transform.OpenAIErrTypeServer ||
		strings.Contains(recOAI.Body.String(), "secret-db-password-boom") || !strings.Contains(oaiErr.Error.Message, "HTTP 500 |") {
		t.Fatalf("OpenAI panic response malformed or leaked: %s", recOAI.Body.String())
	}

	// 2b. OpenAI SSE 已写头后 panic -> 追加 OpenAI error SSE 帧 + [DONE]
	recOAISSE := httptest.NewRecorder()
	mw.withRecover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"1\"}\n\n"))
		panic("mid-stream-panic-secret")
	})).ServeHTTP(recOAISSE, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	bodySSE := recOAISSE.Body.String()
	if recOAISSE.Code != http.StatusOK || !strings.Contains(bodySSE, "HTTP 500 |") || !strings.HasSuffix(bodySSE, "data: [DONE]\n\n") || strings.Contains(bodySSE, "mid-stream-panic-secret") {
		t.Fatalf("OpenAI SSE panic recovery failed: status=%d body=%q", recOAISSE.Code, bodySSE)
	}

	// 2c. Gemini SSE 已写头后 panic -> 追加 Gemini error SSE 帧（无 [DONE]）
	recGemSSE := httptest.NewRecorder()
	mw.withRecover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"candidates\":[]}\n\n"))
		panic("gemini-stream-panic-secret")
	})).ServeHTTP(recGemSSE, httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent", nil))
	gemBodySSE := recGemSSE.Body.String()
	if recGemSSE.Code != http.StatusOK || !strings.Contains(gemBodySSE, "HTTP 500 |") || !strings.Contains(gemBodySSE, `"INTERNAL"`) || strings.Contains(gemBodySSE, "[DONE]") || strings.Contains(gemBodySSE, "gemini-stream-panic-secret") {
		t.Fatalf("Gemini SSE panic recovery failed: status=%d body=%q", recGemSSE.Code, gemBodySSE)
	}
}

func TestProbeGuard_BlocksExternalProbesAndAllowsWhitelist(t *testing.T) {
	var upstreamHits atomic.Int32
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
		c.PersonalGatewayEnabled = config.BoolPtr(true)
		c.ErrorResponseMode = config.ErrorResponseModeChatReply // 即使开启 chat_reply，探测拦截仍必须返 403！
	})

	srv := NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: config.GetProvider()})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	// 1. OpenAI/中继系探测（含 /express/* 与 /takeover-mode/ 变体）全部 403 OpenAI permission_error
	for _, p := range []string{
		"/v1/dashboard/billing/subscription",
		"/v1/dashboard/billing/usage",
		"/v1/billing/credit_grants",
		"/v1/usage",
		"/v1/credits",
		"/v1/me",
		"/v1/organization/users",
		"/v1/api_keys",
		"/v1/token/info",
		"/dashboard/billing",
		"/express/yes/v1/dashboard/billing/subscription",
		"/express/no/v1/usage",
		"/express/yes/takeover-mode/v1/credits",
		"/takeover-mode/v1/billing/usage",
		"/takeover-mode/v1/me",
	} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("OpenAI probe %s status=%d, want 403 (body=%s)", p, resp.StatusCode, raw)
		}
		var body transform.OpenAIErrorResponse
		if err := json.Unmarshal(raw, &body); err != nil || body.Error.Type != transform.OpenAIErrTypePermission ||
			body.Error.Code != "probe_blocked" || len(strings.Split(body.Error.Message, " | ")) != 3 ||
			!strings.HasPrefix(body.Error.Message, "HTTP 403 | ") {
			t.Fatalf("OpenAI probe %s unexpected body: %s", p, raw)
		}
		if resp.Header.Get(proxyErrorCodeHeader) != "probe_blocked" {
			t.Fatalf("probe %s missing X-Proxy-Error-Code=probe_blocked", p)
		}
	}

	// 2. Google/Vertex 元数据系探测全部 403 Gemini PERMISSION_DENIED
	for _, p := range []string{
		"/v1/projects/my-proj/locations/global/quotas",
		"/projects/p1/locations/us-central1",
		"/v1beta/operations/op-123",
		"/v1/locations/global",
		"/v1beta/tunedModels",
		"/v1beta/cachedContents",
		"/v1beta/files",
		"/v1beta/batches",
		"/v1beta/models/gemini-2.5-flash/operations",
		"/express/yes/v1beta/files",
		"/takeover-mode/v1beta/tunedModels",
	} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("Google probe %s status=%d, want 403 (body=%s)", p, resp.StatusCode, raw)
		}
		var body struct {
			Error struct {
				Code    int    `json:"code"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || body.Error.Code != 403 || body.Error.Status != "PERMISSION_DENIED" ||
			len(strings.Split(body.Error.Message, " | ")) != 3 {
			t.Fatalf("Google probe %s unexpected body: %s", p, raw)
		}
	}

	if upstreamHits.Load() != 0 {
		t.Fatalf("probe requests must never hit upstream, got %d hits", upstreamHits.Load())
	}
	if !strings.Contains(logBuf.String(), "[Security] probe blocked") {
		t.Fatalf("expected security audit log for blocked probes, got:\n%s", logBuf.String())
	}

	// 3. 普通未知路径仍返回统一 404（不再是裸 adminErr）
	nfResp, err := http.Get(ts.URL + "/unknown-non-probe-path")
	if err != nil {
		t.Fatal(err)
	}
	nfRaw, _ := io.ReadAll(nfResp.Body)
	nfResp.Body.Close()
	if nfResp.StatusCode != http.StatusNotFound || !strings.Contains(string(nfRaw), "HTTP 404 |") || !strings.Contains(string(nfRaw), `"NOT_FOUND"`) {
		t.Fatalf("unknown path expected unified 404, got %d: %s", nfResp.StatusCode, nfRaw)
	}

	// 4. 合法白名单路径绝不被误拦
	for _, tc := range []struct {
		path string
		auth string
		want int
	}{
		{"/healthz", "", http.StatusOK},
		{"/" + privateTestName + "/api/check-auth", "", http.StatusOK},
		{"/status", "", http.StatusOK},
		{"/status/data", "", http.StatusOK},
		{"/credentials", "", http.StatusOK},
		{"/auth/discord/me", "", http.StatusOK},
		{"/v1/models", "sk-test-key", http.StatusOK},
		{"/v1beta/models", "sk-test-key", http.StatusOK},
	} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+tc.path, nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", "Bearer "+tc.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("whitelist GET %s: %v", tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("whitelist %s got %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestModelsBranding_OwnedByAndDescription(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())

	// /v1/models 混响列表
	wList := httptest.NewRecorder()
	writeModelsList(wList, cfg, true, true)
	var listResp struct {
		Models []map[string]any `json:"models"`
		Data   []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Data) == 0 || len(listResp.Models) == 0 {
		t.Fatal("empty models list")
	}
	if listResp.Data[0]["owned_by"] != "gemini-platform-proxy" {
		t.Fatalf("models list owned_by=%v, want gemini-platform-proxy", listResp.Data[0]["owned_by"])
	}
	if listResp.Models[0]["description"] != "Vertex AI Express model" {
		t.Fatalf("models list description=%v, want Vertex AI Express model", listResp.Models[0]["description"])
	}

	// /v1/models/{id} 详情
	firstID, _ := listResp.Data[0]["id"].(string)
	wInfo := httptest.NewRecorder()
	writeModelInfo(wInfo, cfg, firstID, true, true)
	var infoResp map[string]any
	if err := json.Unmarshal(wInfo.Body.Bytes(), &infoResp); err != nil {
		t.Fatal(err)
	}
	if infoResp["owned_by"] != "gemini-platform-proxy" || infoResp["description"] != "Vertex AI Express model" {
		t.Fatalf("model info branding mismatch: owned_by=%v description=%v", infoResp["owned_by"], infoResp["description"])
	}

	// 不存在模型返回统一三段式 404
	wNF := httptest.NewRecorder()
	writeModelInfo(wNF, cfg, "no-such-model-xyz", true, true)
	if wNF.Code != http.StatusNotFound || !strings.Contains(wNF.Body.String(), "HTTP 404 |") {
		t.Fatalf("missing model expected unified 404, got %d: %s", wNF.Code, wNF.Body.String())
	}
	// 验证 auth_chat_reply 绝不把服务端 DB 503 故障转成 200 聊天回复
	dbErrSpec := proxyError{
		HTTPStatus:  http.StatusServiceUnavailable,
		ErrorCode:   "discord_auth_oauth_failed",
		Translation: "服务端身份状态暂不可用",
		Suggestion:  "请稍后重试",
		AuthGuide:   false,
	}
	if shouldRenderAsChatReply(config.ErrorResponseModeAuthChatReply, true, false, dbErrSpec) {
		t.Fatal("auth_chat_reply must never convert 503 DB failure to 200 chat reply")
	}
	dbErrForcedFlag := dbErrSpec
	dbErrForcedFlag.AuthGuide = true
	if shouldRenderAsChatReply(config.ErrorResponseModeAuthChatReply, true, false, dbErrForcedFlag) {
		t.Fatal("503 status must never be converted under auth_chat_reply even if AuthGuide=true")
	}
}

func TestErrorResponse_ReviewFixRegressions(t *testing.T) {
	t.Run("429 TPM 限流不误归为 context_length_exceeded 且精准匹配无节点与未配置文案", func(t *testing.T) {
		veTPM := &vertex.VertexError{
			Code:             http.StatusTooManyRequests,
			Kind:             "ratelimit",
			Status:           vertex.StatusResourceExhausted,
			UpstreamResponse: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource exhausted: input token count exceeds TPM token limit per minute."}}`,
		}
		specTPM := buildProxyErrorFromVertex(context.Background(), veTPM)
		if specTPM.errorCode() != "rate_limit_exceeded" || !strings.Contains(specTPM.Translation, "配额") {
			t.Fatalf("429 TPM must classify as rate_limit_exceeded, got code=%q trans=%q", specTPM.errorCode(), specTPM.Translation)
		}

		for _, msg := range []string{"当前无可用出口线路", "没有可用的出口代理节点"} {
			specNode := buildProxyErrorFromVertex(context.Background(), vertex.NewUnavailableError(msg, nil))
			if specNode.errorCode() != "no_available_nodes" || !strings.Contains(specNode.Translation, "节点") {
				t.Fatalf("%q expected no_available_nodes, got code=%q trans=%q", msg, specNode.errorCode(), specNode.Translation)
			}
		}

		specNoCfg := buildProxyErrorFromVertex(context.Background(), vertex.NewUnavailableError("服务端暂无可用的上游配置", nil))
		if specNoCfg.errorCode() != "upstream_not_configured" || !strings.Contains(specNoCfg.Translation, "配置") {
			t.Fatalf("expected upstream_not_configured, got code=%q trans=%q", specNoCfg.errorCode(), specNoCfg.Translation)
		}
	})

	t.Run("防泄密正则覆盖含点号 AQ 密钥与 api-key / x-goog-api-key", func(t *testing.T) {
		raw := "leak AQ.Abc123456.Def789012.Tail999 x-goog-api-key: secret-goog-val api-key=secret-dash-val"
		clean := sanitizeOutboundErrorText(raw, true)
		for _, forbidden := range []string{"Abc123456", "Def789012", "Tail999", "secret-goog-val", "secret-dash-val"} {
			if strings.Contains(clean, forbidden) {
				t.Fatalf("sanitizer leaked %q in %q", forbidden, clean)
			}
		}
	})

	t.Run("writeGeminiError 返回真实逻辑状态码与统一错误中心对齐", func(t *testing.T) {
		w := httptest.NewRecorder()
		maxErr := &http.MaxBytesError{Limit: 1024}
		ve := &vertex.VertexError{Code: 0, Kind: "invalid", Message: "too big"}
		ve = ve.WithCause(maxErr)
		gotStatus := writeGeminiError(w, context.Background(), ve)
		if gotStatus != http.StatusRequestEntityTooLarge || w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected logical & wire status 413, got logical=%d wire=%d", gotStatus, w.Code)
		}
	})

	t.Run("chat_reply 下 OpenAI 流式撞排干返回 SSE 聊天回复 + [DONE]", func(t *testing.T) {
		fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("draining server must not hit upstream")
			w.WriteHeader(http.StatusOK)
		}, func(c *config.AppConfig) {
			c.AdminPath = privateTestName
			c.PersonalGatewayEnabled = config.BoolPtr(true)
			c.PublicService.Enabled = config.BoolPtr(true)
			c.PublicService.ExpressGatewayEnabled = config.BoolPtr(true)
			c.Express.Enabled = true
			c.ErrorResponseMode = config.ErrorResponseModeChatReply
		})
		cfg := config.GetProvider()
		pool := express.NewPublicPool(express.Options{
			Settings: func() config.ExpressSettings { return config.PublicExpressSettings(cfg) },
			Dialer:   publicTestDialer{},
			Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "NodeA"}} },
		}, "")
		defer pool.Close()

		srv := NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: cfg, Public: pool})
		srv.update.enterHandover()
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		pubBundle, err := sealCredentialBundle(cfg.PublicService().PublicKey, []credentialAccount{{ProjectID: "visitor-proj", Key: "visitor-key"}})
		if err != nil {
			t.Fatal(err)
		}

		// 1. 公开入口 + 个人入口在 chat_reply 下流式撞排干 -> HTTP 200 text/event-stream + [DONE]，无 error 帧
		for _, tc := range []struct {
			name, path, auth string
		}{
			{"public-openai-stream-drain", "/express/yes/v1/chat/completions", pubBundle},
			{"personal-openai-stream-drain", "/v1/chat/completions", "sk-test-key"},
		} {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+tc.path, strings.NewReader(`{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Authorization", "Bearer "+tc.auth)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body := string(raw)
			if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") ||
				!strings.HasSuffix(body, "data: [DONE]\n\n") || !strings.Contains(body, "HTTP 503 |") ||
				!strings.Contains(body, `"chat.completion.chunk"`) || !strings.Contains(body, `"model":"gemini-4-argon"`) ||
				strings.Contains(body, `"error"`) {
				t.Fatalf("%s expected 200 SSE chat reply + [DONE], got status=%d ct=%q body=%s", tc.name, resp.StatusCode, resp.Header.Get("Content-Type"), body)
			}
		}

		// 2. /express/no 流式撞排干即使在 chat_reply 下也始终标准 HTTP 503 + Retry-After: 3
		reqNo, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/no/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		reqNo.Header.Set("Authorization", "Bearer "+pubBundle)
		reqNo.Header.Set("Content-Type", "application/json")
		respNo, err := http.DefaultClient.Do(reqNo)
		if err != nil {
			t.Fatal(err)
		}
		rawNo, _ := io.ReadAll(respNo.Body)
		respNo.Body.Close()
		if respNo.StatusCode != http.StatusServiceUnavailable || respNo.Header.Get("Retry-After") != "3" || !strings.Contains(string(rawNo), "HTTP 503 |") {
			t.Fatalf("/express/no stream drain expected 503 + Retry-After: 3, got %d Retry-After=%q body=%s", respNo.StatusCode, respNo.Header.Get("Retry-After"), rawNo)
		}
	})
}

func osWriteFile600(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}
