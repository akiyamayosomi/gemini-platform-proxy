package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

// newDynamicFullServer 构造挂载动态 config.GetProvider() 的完整生产 Server.Handler() 测试服。
func newDynamicFullServer(t *testing.T, upstream http.HandlerFunc, cfgMod func(*config.AppConfig)) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	modelsPath := filepath.Join(dir, "models.json")
	t.Setenv("GPP_MODELS", modelsPath)
	config.InvalidateModelsCache()
	t.Cleanup(config.InvalidateModelsCache)

	cfg := config.DefaultConfig()
	cfg.AdminPassword = "test-admin-pw"
	cfg.AdminPath = privateTestName
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PublicService.ExpressGatewayEnabled = config.BoolPtr(true)
	cfg.PublicService.StatusPageEnabled = config.BoolPtr(true)
	cfg.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
	cfg.Express.Enabled = true
	cfg.Express.RetryIntervalSeconds = 1
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{
		ID:        "personal-1",
		Name:      "Personal Project",
		ProjectID: "personal-proj",
		APIKey:    "personal-google-key",
	}}
	if cfgMod != nil {
		cfgMod(&cfg)
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("owner:sk-personal-key:Owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()

	database, err := db.Open(filepath.Join(dir, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	httpLogStore := db.NewHTTPLogStore(database)

	upServer := httptest.NewServer(upstream)
	t.Cleanup(upServer.Close)

	provider := config.GetProvider()
	exitMgr, _, _ := assembleDomainManagers(database)
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(nil), exitMgr)
	directSvc := express.New(express.Options{
		Direct:   true,
		Endpoint: upServer.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(provider) },
	})
	t.Cleanup(directSvc.Close)
	vc.SetExpressRaceOpeners(directSvc, directSvc)

	nodes := []express.Node{
		{URI: "proxy-a", Name: "Node-A"},
		{URI: "proxy-b", Name: "Node-B"},
	}
	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(provider) },
		Endpoint: upServer.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return nodes },
	}, "")
	t.Cleanup(pool.Close)

	resetAdminSessions()
	srv := NewServer(ServerDeps{
		VC:      vc,
		Keys:    keys,
		Cfg:     provider,
		Public:  pool,
		HTTPLog: httpLogStore,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	loginReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/"+privateTestName+"/api/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	defer loginResp.Body.Close()
	var adminCookie string
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			adminCookie = c.Value
		}
	}
	if adminCookie == "" {
		t.Fatalf("admin login failed: status=%d", loginResp.StatusCode)
	}
	return ts, adminCookie
}

// 1. 验证 /models 同时列出原生模型与中文后缀变体（有别名的模型仅展示别名系列），且不支持的能力返回清晰 400。
func TestModelsList_ChineseSuffixVariantsAndCapabilityValidation(t *testing.T) {
	ts, _ := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, nil)

	if err := config.WriteModelsWithSpecs(
		[]string{"gemini-4-argon", "gemini-nano-banana-3", "gemini-no-tools", "gemini-3.1-flash-tts-preview"},
		map[string]string{"NanoBanana3": "gemini-nano-banana-3"},
		map[string]config.ModelSpec{
			"gemini-no-tools": {
				Family:        config.ModelFamilyText,
				AllowSearch:   false,
				SupportsTools: false,
			},
		},
	); err != nil {
		t.Fatal(err)
	}

	// 校验个人直连 /v1/models（adjust=true，混响）
	resp := getWithKey(t, ts.URL+"/v1/models", "sk-personal-key")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d body=%s", resp.StatusCode, raw)
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	var gotIDs []string
	for _, item := range parsed.Data {
		gotIDs = append(gotIDs, item.ID)
	}
	wantYes := []string{
		"gemini-4-argon",
		"gemini-4-argon-假流式",
		"gemini-4-argon-抗截断",
		"gemini-4-argon-搜索",
		"gemini-4-argon-抗截断与搜索",
		"NanoBanana3",
		"NanoBanana3-搜索",
		"gemini-no-tools",
		"gemini-no-tools-假流式",
		"gemini-3.1-flash-tts-preview",
	}
	if !reflect.DeepEqual(gotIDs, wantYes) {
		t.Fatalf("/v1/models 顺序或条目不匹配:\ngot:  %v\nwant: %v", gotIDs, wantYes)
	}

	// 校验公开 /express/no/v1beta/models（adjust=false，仅保留原生与 -假流式）
	noReq := publicTestRequest(http.MethodGet, ts.URL+"/express/no/v1beta/models", "visitor", "gkey", nil)
	noResp, err := http.DefaultClient.Do(noReq)
	if err != nil {
		t.Fatal(err)
	}
	noRaw, _ := io.ReadAll(noResp.Body)
	noResp.Body.Close()
	var noParsed struct {
		Models []struct {
			Version string `json:"version"`
		} `json:"models"`
	}
	_ = json.Unmarshal(noRaw, &noParsed)
	var gotNo []string
	for _, m := range noParsed.Models {
		gotNo = append(gotNo, m.Version)
	}
	wantNo := []string{
		"gemini-4-argon",
		"gemini-4-argon-假流式",
		"NanoBanana3",
		"gemini-no-tools",
		"gemini-no-tools-假流式",
		"gemini-3.1-flash-tts-preview",
	}
	if !reflect.DeepEqual(gotNo, wantNo) {
		t.Fatalf("/express/no/v1beta/models 不匹配:\ngot:  %v\nwant: %v", gotNo, wantNo)
	}

	// 能力边界 400 校验：不支持工具/搜索或处于 /express/no/ 模式均应返回清晰 400
	badCases := []struct {
		path   string
		public bool
	}{
		{"/v1beta/models/" + url.PathEscape("gemini-no-tools-抗截断") + ":generateContent", false},
		{"/v1beta/models/" + url.PathEscape("gemini-no-tools-搜索") + ":generateContent", false},
		{"/v1beta/models/" + url.PathEscape("gemini-no-tools-抗截断与搜索") + ":generateContent", false},
		{"/v1beta/models/" + url.PathEscape("NanoBanana3-抗截断") + ":generateContent", false},
		{"/v1beta/models/" + url.PathEscape("gemini-3.1-flash-tts-preview-搜索") + ":generateContent", false},
		{"/express/no/v1beta/models/" + url.PathEscape("gemini-4-argon-抗截断与搜索") + ":generateContent", true},
		{"/express/no/v1beta/models/" + url.PathEscape("gemini-4-argon-搜索") + ":generateContent", true},
		{"/express/no/v1beta/models/" + url.PathEscape("gemini-4-argon-抗截断") + ":generateContent", true},
	}
	for _, bc := range badCases {
		var req *http.Request
		if bc.public {
			req = publicTestRequest(http.MethodPost, ts.URL+bc.path, "visitor", "gkey", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		} else {
			req, _ = http.NewRequest(http.MethodPost, ts.URL+bc.path, strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			req.Header.Set("Authorization", "Bearer sk-personal-key")
		}
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("path %s expected 400, got %d: %s", bc.path, r.StatusCode, b)
		}
	}
}

// 2. 验证 -抗截断与搜索 同场携带 googleSearch + 抗截断函数声明、mode=="VALIDATED"、streamFunctionCallArguments==false（避免与内置工具 400 冲突），
// 且流式/非流式解包完整保留 groundingMetadata（含独立 grounding 帧）。
func TestCombinedAntiTruncateAndSearch_E2EPayloadAndGrounding(t *testing.T) {
	var mu sync.Mutex
	var capturedPayloads []map[string]any

	ts, _ := newDynamicFullServer(t, func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(rawBody, &payload)
		mu.Lock()
		capturedPayloads = append(capturedPayloads, payload)
		mu.Unlock()

		toolName := syntheticToolNameFrom(t, payload)
		if toolName == "" {
			t.Errorf("expected synthetic anti-truncate tool in payload: %s", rawBody)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		// 帧 1：独立 groundingMetadata 帧（无文本/无工具调用）
		fmt.Fprint(w, `data: {"candidates":[{"index":0,"content":{"role":"model"},"groundingMetadata":{"webSearchQueries":["go 1.27 features"]}}]}`+"\n\n")
		flusher.Flush()
		// 帧 2：标准完整 functionCall.args + STOP
		fmt.Fprintf(w, `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":%q,"args":{"content":"联网查证结果：Go 1.27 已发布！"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8,"totalTokenCount":20}}`+"\n\n", toolName)
		flusher.Flush()
	}, nil)

	// 2a. Gemini 流式请求 gemini-4-argon-抗截断与搜索
	streamURL := ts.URL + "/express/yes/v1beta/models/" + url.PathEscape("gemini-4-argon-抗截断与搜索") + ":streamGenerateContent?alt=sse"
	req := publicTestRequest(http.MethodPost, streamURL, "arena-user", "gkey", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"查一下 Go 1.27"}]}]}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	streamRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", resp.StatusCode, streamRaw)
	}
	streamStr := string(streamRaw)
	if !strings.Contains(streamStr, "联网查证结果：") || !strings.Contains(streamStr, "Go 1.27 已发布！") {
		t.Fatalf("流式解包正文不完整: %s", streamStr)
	}
	if strings.Contains(streamStr, "functionCall") || strings.Contains(streamStr, "partialArgs") {
		t.Fatalf("合成工具调用未干净解包泄露至下游: %s", streamStr)
	}
	if !strings.Contains(streamStr, `"webSearchQueries":["go 1.27 features"]`) {
		t.Fatalf("流式响应丢失了 groundingMetadata: %s", streamStr)
	}

	mu.Lock()
	if len(capturedPayloads) != 1 {
		t.Fatalf("expected 1 upstream call, got %d", len(capturedPayloads))
	}
	firstPayload := capturedPayloads[0]
	capturedPayloads = nil
	mu.Unlock()

	// 验证上游 payload：googleSearch + 合成函数声明 + mode=="VALIDATED" + 不携带 streamFunctionCallArguments:true
	toolsArr, _ := firstPayload["tools"].([]any)
	hasGoogleSearch, hasFuncDecl := false, false
	for _, item := range toolsArr {
		tm, _ := item.(map[string]any)
		if tm["googleSearch"] != nil {
			hasGoogleSearch = true
		}
		if decls, ok := tm["functionDeclarations"].([]any); ok && len(decls) == 1 {
			hasFuncDecl = true
		}
	}
	if !hasGoogleSearch || !hasFuncDecl {
		t.Fatalf("上游 tools 未同时包含 googleSearch 与合成函数声明: %+v", toolsArr)
	}
	tc, _ := firstPayload["toolConfig"].(map[string]any)
	fcc, _ := tc["functionCallingConfig"].(map[string]any)
	if fcc["mode"] != "VALIDATED" || fcc["streamFunctionCallArguments"] == true {
		t.Fatalf("functionCallingConfig 期望 mode=VALIDATED & streamFunctionCallArguments=false, got %+v", fcc)
	}

	// 2b. Gemini 非流式请求 gemini-4-argon-抗截断与搜索（走真流式竞速再聚合并保留 groundingMetadata）
	unaryURL := ts.URL + "/v1beta/models/" + url.PathEscape("gemini-4-argon-抗截断与搜索") + ":generateContent"
	uResp := doPost(t, unaryURL, "sk-personal-key", map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "查一下 Go 1.27"}}}},
	})
	uRaw, _ := io.ReadAll(uResp.Body)
	uResp.Body.Close()
	if uResp.StatusCode != http.StatusOK || !strings.Contains(string(uRaw), "联网查证结果：Go 1.27 已发布！") || !strings.Contains(string(uRaw), `"webSearchQueries":["go 1.27 features"]`) {
		t.Fatalf("非流式组合响应异常: status=%d body=%s", uResp.StatusCode, uRaw)
	}
}

// 3. 验证排队超时 100% 仅对流式请求生效（非流式不触发），优先级 /cs > 单模型 > 全局默认，且 /status/data 返回 model_queue_timeouts。
func TestModelQueueTimeout_StreamOnlyHierarchyAndStatusData(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	firstAttemptDelay := 1300 * time.Millisecond

	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		attempts++
		cur := attempts
		delay := firstAttemptDelay
		mu.Unlock()
		if cur == 1 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"stream-ok"}]},"finishReason":"STOP"}]}`+"\n\n")
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"unary-ok"}]},"finishReason":"STOP"}]}`)
		}
	}, func(c *config.AppConfig) {
		c.Express.AttemptWaitTimeoutSeconds = 5 // 全局默认 5s
	})

	// 通过管理接口 PUT /api/models 配置单模型排队超时：gemini-4-carbon=1s，gemini-nano-banana-3(别名 NanoBanana3)=45s
	putModelsBody, _ := json.Marshal(map[string]any{
		"models":    []string{"gemini-4-argon", "gemini-4-carbon", "gemini-nano-banana-3"},
		"alias_map": map[string]string{"NanoBanana3": "gemini-nano-banana-3"},
		"specs": map[string]any{
			"gemini-4-carbon": map[string]any{
				"family":                   "text",
				"thinking_mechanism":       "level",
				"allowed_levels":           []string{"LOW", "MEDIUM", "HIGH"},
				"allow_search":             true,
				"supports_tools":           true,
				"supports_system":          true,
				"native_tool_protocol":     true,
				"supports_argument_stream": true,
				"express_attempt_wait_sec": 1,
			},
			"gemini-nano-banana-3": map[string]any{
				"family":                   "image",
				"allow_search":             true,
				"search_web_and_image":     true,
				"express_attempt_wait_sec": 45,
			},
		},
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/models", bytes.NewReader(putModelsBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/models status=%d", putResp.StatusCode)
	}

	// 3a. 验证 /status/data 立即返回 policy.model_queue_timeouts（使用别名 NanoBanana3）
	statusResp, err := http.Get(ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	var statusPayload struct {
		Policy struct {
			ModelQueueTimeouts []struct {
				Model   string `json:"model"`
				Seconds int    `json:"seconds"`
			} `json:"model_queue_timeouts"`
		} `json:"policy"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&statusPayload); err != nil {
		t.Fatal(err)
	}
	statusResp.Body.Close()
	if len(statusPayload.Policy.ModelQueueTimeouts) != 2 ||
		statusPayload.Policy.ModelQueueTimeouts[0].Model != "gemini-4-carbon" || statusPayload.Policy.ModelQueueTimeouts[0].Seconds != 1 ||
		statusPayload.Policy.ModelQueueTimeouts[1].Model != "NanoBanana3" || statusPayload.Policy.ModelQueueTimeouts[1].Seconds != 45 {
		t.Fatalf("unexpected model_queue_timeouts: %+v", statusPayload.Policy.ModelQueueTimeouts)
	}

	// 3b. 非流式请求 gemini-4-carbon（单模型配置了 1s，但非流式必须 100% 跳过排队超时，1300ms 一次成功不重试！）
	mu.Lock()
	attempts = 0
	mu.Unlock()
	unaryReq := publicTestRequest(http.MethodPost, ts.URL+"/express/no/v1beta/models/gemini-4-carbon:generateContent", "p1", "k1", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	uResp, err := http.DefaultClient.Do(unaryReq)
	if err != nil {
		t.Fatal(err)
	}
	uBody, _ := io.ReadAll(uResp.Body)
	uResp.Body.Close()
	mu.Lock()
	gotUnaryAttempts := attempts
	mu.Unlock()
	if uResp.StatusCode != http.StatusOK || gotUnaryAttempts != 1 || !strings.Contains(string(uBody), "unary-ok") {
		t.Fatalf("非流式请求不应触发单模型排队超时! status=%d attempts=%d body=%s", uResp.StatusCode, gotUnaryAttempts, uBody)
	}

	// 3c. 流式请求 gemini-4-carbon（无 /cs 时使用单模型 1s > 全局 5s -> 第 1 次 1300ms 超时切第 2 次成功！）
	mu.Lock()
	attempts = 0
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	sReq := publicTestRequest(http.MethodPost, ts.URL+"/express/no/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	sResp, err := http.DefaultClient.Do(sReq.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	sBody, _ := io.ReadAll(sResp.Body)
	sResp.Body.Close()
	mu.Lock()
	gotStreamAttempts := attempts
	mu.Unlock()
	if sResp.StatusCode != http.StatusOK || gotStreamAttempts != 2 || !strings.Contains(string(sBody), "stream-ok") {
		t.Fatalf("流式请求应命中单模型 1s 排队超时重试! status=%d attempts=%d body=%s", sResp.StatusCode, gotStreamAttempts, sBody)
	}

	// 3d. 流式请求带 /cs4（/cs4 > 单模型 1s -> 第 1 次 1300ms 不超时，attempts == 1！）
	mu.Lock()
	attempts = 0
	mu.Unlock()
	csReq := publicTestRequest(http.MethodPost, ts.URL+"/express/no/cs4/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	csResp, err := http.DefaultClient.Do(csReq.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	csBody, _ := io.ReadAll(csResp.Body)
	csResp.Body.Close()
	mu.Lock()
	gotCSAttempts := attempts
	mu.Unlock()
	if csResp.StatusCode != http.StatusOK || gotCSAttempts != 1 || !strings.Contains(string(csBody), "stream-ok") {
		t.Fatalf("/cs4 应覆盖单模型 1s 超时! status=%d attempts=%d body=%s", csResp.StatusCode, gotCSAttempts, csBody)
	}
}

// 4. 验证双层 /v1beta/v1beta 与 /v1/v1 路由防 404，以及 /priority-yes|no 与个人直连 personal_send_priority_headers 请求头控制。
func TestDoubleVersionPathsAndPriorityHeaders(t *testing.T) {
	var mu sync.Mutex
	var lastReqType, lastSharedType string

	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		lastReqType = r.Header.Get("X-Vertex-AI-LLM-Request-Type")
		lastSharedType = r.Header.Get("X-Vertex-AI-LLM-Shared-Request-Type")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}, nil)

	// 4a. 验证双层路径 /v1beta/v1beta、/v1/v1、/v1beta1/v1beta1 模型列表防 404
	for _, listPath := range []string{
		"/express/yes/priority-yes/v1beta/v1beta/models",
		"/express/yes/v1/v1/models",
		"/express/no/v1beta1/v1beta1/models",
	} {
		req := publicTestRequest(http.MethodGet, ts.URL+listPath, "visitor", "gkey", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("double path %s got %d, want 200", listPath, resp.StatusCode)
		}
	}

	// 4b. 公开网关默认 / priority-yes / priority-no（含双层路径）控制请求头
	for _, tc := range []struct {
		path         string
		isOpenAI     bool
		wantPriority bool
	}{
		{"/express/yes/v1beta/v1beta/models/gemini-4-argon:generateContent", false, true},
		{"/express/yes/priority-yes/v1beta/v1beta/models/gemini-4-argon:generateContent", false, true},
		{"/express/yes/priority-no/v1beta/v1beta/models/gemini-4-argon:generateContent", false, false},
		{"/express/yes/priority-no/v1/v1/chat/completions", true, false},
		{"/express/yes/priority-yes/v1/v1/chat/completions", true, true},
	} {
		mu.Lock()
		lastReqType, lastSharedType = "", ""
		mu.Unlock()
		body := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		if tc.isOpenAI {
			body = `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}],"stream":false}`
		}
		req := publicTestRequest(http.MethodPost, ts.URL+tc.path, "visitor", "gkey", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.path, resp.StatusCode, raw)
		}
		mu.Lock()
		gotRT, gotST := lastReqType, lastSharedType
		mu.Unlock()
		if tc.wantPriority && (gotRT != "shared" || gotST != "priority") {
			t.Fatalf("%s expected priority headers (shared/priority), got (%q, %q)", tc.path, gotRT, gotST)
		}
		if !tc.wantPriority && (gotRT != "" || gotST != "") {
			t.Fatalf("%s expected NO priority headers, got (%q, %q)", tc.path, gotRT, gotST)
		}
	}

	// 4c. 个人直连 personal_send_priority_headers 开关（默认 false -> 改 true -> 改回 false）
	mu.Lock()
	lastReqType, lastSharedType = "", ""
	mu.Unlock()
	pResp := doPost(t, ts.URL+"/v1beta/models/gemini-4-argon:generateContent", "sk-personal-key", simpleUserBody())
	pResp.Body.Close()
	mu.Lock()
	if lastReqType != "" || lastSharedType != "" {
		t.Fatalf("personal default should omit priority headers, got (%q, %q)", lastReqType, lastSharedType)
	}
	mu.Unlock()

	putEnableBody, _ := json.Marshal(map[string]any{"settings": map[string]any{"personal_send_priority_headers": true}})
	putEnableReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(putEnableBody))
	putEnableReq.Header.Set("Content-Type", "application/json")
	putEnableReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	putEnableRes, err := http.DefaultClient.Do(putEnableReq)
	if err != nil {
		t.Fatal(err)
	}
	putEnableRes.Body.Close()
	if putEnableRes.StatusCode != http.StatusOK {
		t.Fatalf("PUT personal_send_priority_headers=true status=%d", putEnableRes.StatusCode)
	}

	mu.Lock()
	lastReqType, lastSharedType = "", ""
	mu.Unlock()
	pRespOn := doPost(t, ts.URL+"/v1beta/models/gemini-4-argon:generateContent", "sk-personal-key", simpleUserBody())
	pRespOn.Body.Close()
	mu.Lock()
	if lastReqType != "shared" || lastSharedType != "priority" {
		t.Fatalf("personal_send_priority_headers=true must send priority headers, got (%q, %q)", lastReqType, lastSharedType)
	}
	mu.Unlock()

	putSettingsBody, _ := json.Marshal(map[string]any{"settings": map[string]any{"personal_send_priority_headers": false}})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(putSettingsBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	putRes, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	putRes.Body.Close()
	if putRes.StatusCode != http.StatusOK {
		t.Fatalf("PUT personal_send_priority_headers=false status=%d", putRes.StatusCode)
	}

	mu.Lock()
	lastReqType, lastSharedType = "", ""
	mu.Unlock()
	pResp2 := doPost(t, ts.URL+"/v1beta/models/gemini-4-argon:generateContent", "sk-personal-key", simpleUserBody())
	pResp2.Body.Close()
	mu.Lock()
	if lastReqType != "" || lastSharedType != "" {
		t.Fatalf("personal_send_priority_headers=false must omit priority headers, got (%q, %q)", lastReqType, lastSharedType)
	}
	mu.Unlock()
}

// 5. 验证不受支持的 vx1. 凭据包在 standard 模式下返 401，在 auth_chat_reply 模式下流式返 200 纯聊天回复（不追加 error 帧），GET /models 始终返 401。
func TestLegacyCredentialBundle_DualPromptInStreams(t *testing.T) {
	ts, _ := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("legacy credential must never hit upstream")
		w.WriteHeader(http.StatusInternalServerError)
	}, nil)

	// 5.0 默认 standard 模式下，流式生成也返回标准 HTTP 401 三段式错误
	stdReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	stdReq.Header.Set("Authorization", "Bearer vx1.eyJ2IjoxfQ")
	stdReq.Header.Set("Content-Type", "application/json")
	stdResp, err := http.DefaultClient.Do(stdReq)
	if err != nil {
		t.Fatal(err)
	}
	stdRaw, _ := io.ReadAll(stdResp.Body)
	stdResp.Body.Close()
	if stdResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(stdRaw), "HTTP 401 |") || !strings.Contains(string(stdRaw), ts.URL+"/credentials") {
		t.Fatalf("standard mode legacy cred expected 401 three-part error, got status=%d body=%s", stdResp.StatusCode, stdRaw)
	}

	// 切换为 auth_chat_reply：POST 生成接口返 HTTP 200 纯聊天回复（正常收尾，绝不追加易清空消息的 error 帧）
	if err := config.WriteSettings(map[string]any{"error_response_mode": config.ErrorResponseModeAuthChatReply}); err != nil {
		t.Fatal(err)
	}

	// 5a. Gemini 流式对话 -> 200 单帧 STOP 聊天回复，无 error 帧
	gemReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	gemReq.Header.Set("Authorization", "Bearer vx1.eyJ2IjoxfQ")
	gemReq.Header.Set("Content-Type", "application/json")
	gemResp, err := http.DefaultClient.Do(gemReq)
	if err != nil {
		t.Fatal(err)
	}
	gemFrames := parseSSEDataFrames(t, gemResp)
	gemResp.Body.Close()
	if gemResp.StatusCode != http.StatusOK || len(gemFrames) != 1 {
		t.Fatalf("Gemini stream legacy cred expected 200 with 1 clean STOP SSE frame, got status=%d frames=%v", gemResp.StatusCode, gemFrames)
	}
	if !strings.Contains(gemFrames[0], `"candidates"`) || !strings.Contains(gemFrames[0], `"STOP"`) || !strings.Contains(gemFrames[0], ts.URL+"/credentials") || !strings.Contains(gemFrames[0], "生成新的代理密码") || strings.Contains(gemFrames[0], `"error"`) {
		t.Fatalf("Gemini chat reply frame mismatch: %s", gemFrames[0])
	}

	// 5b. OpenAI 流式对话（双层路径 /v1/v1/chat/completions）-> 200 正文 chunk + stop chunk + [DONE]，绝不追加 error 帧
	oaiReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/yes/v1/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	oaiReq.Header.Set("Authorization", "Bearer vx1.eyJ2IjoxfQ")
	oaiReq.Header.Set("Content-Type", "application/json")
	oaiResp, err := http.DefaultClient.Do(oaiReq)
	if err != nil {
		t.Fatal(err)
	}
	oaiRaw, _ := io.ReadAll(oaiResp.Body)
	oaiResp.Body.Close()
	oaiStr := string(oaiRaw)
	if oaiResp.StatusCode != http.StatusOK || !strings.HasSuffix(oaiStr, "data: [DONE]\n\n") {
		t.Fatalf("OpenAI stream legacy cred expected 200 ending with [DONE], got status=%d body=%s", oaiResp.StatusCode, oaiStr)
	}
	var dataLines []string
	for line := range strings.SplitSeq(oaiStr, "\n") {
		if after, ok := strings.CutPrefix(line, "data: "); ok && strings.TrimSpace(after) != "[DONE]" {
			dataLines = append(dataLines, after)
		}
	}
	if len(dataLines) != 2 ||
		!strings.Contains(dataLines[0], `"chat.completion.chunk"`) || !strings.Contains(dataLines[0], ts.URL+"/credentials") ||
		!strings.Contains(dataLines[1], `"finish_reason":"stop"`) ||
		strings.Contains(oaiStr, `"error"`) {
		t.Fatalf("OpenAI stream chat reply frames mismatch (must finish cleanly without error frame): %v", dataLines)
	}

	// 5c. GET .../models 仍返回 401 JSON 带引导语
	listReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", nil)
	listReq.Header.Set("Authorization", "Bearer vx1.eyJ2IjoxfQ")
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	listRaw, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(listRaw), ts.URL+"/credentials") {
		t.Fatalf("GET models legacy cred got status=%d body=%s", listResp.StatusCode, listRaw)
	}
}

// 6. 验证 16MB 壁纸放行（17MB 拦截）、6 项新外观字段 + 自定义颜色同款推导不改文字色、以及 failure_diagnostic_retention_days 热生效。
func TestAppearance16MBWallpaperCustomPaletteAndDiagnosticRetention(t *testing.T) {
	t.Cleanup(func() { stats.SetFailureDiagnosticRetentionDays(config.DefaultFailureDiagnosticRetentionDays) })
	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(c *config.AppConfig) {
		c.MaxRequestMB = 8 // 即使全局请求体限制为 8MB，壁纸上传接口也必须支持到 16MB
	})

	buildPNG := func(targetBytes int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := range 16 {
			for x := range 16 {
				img.SetRGBA(x, y, color.RGBA{R: 240, G: 245, B: 250, A: 255})
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if buf.Len() < targetBytes {
			buf.Write(make([]byte, targetBytes-buf.Len()))
		}
		return buf.Bytes()
	}

	uploadBg := func(fileBytes []byte) (int, string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "wallpaper.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(fileBytes); err != nil {
			t.Fatal(err)
		}
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/"+privateTestName+"/api/upload-bg", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 6a. 15MB (>10MB, <=16MB) 壁纸上传放行！
	code15, body15 := uploadBg(buildPNG(15 << 20))
	if code15 != http.StatusOK {
		t.Fatalf("15MB wallpaper upload should succeed (limit 16MB), got %d: %s", code15, body15)
	}
	// 6b. 16.2MB (>16MB) 壁纸上传拦截且提示 16MB！
	codeOver, bodyOver := uploadBg(buildPNG((16 << 20) + (200 << 10)))
	if codeOver != http.StatusBadRequest || !strings.Contains(bodyOver, "16MB") {
		t.Fatalf(">16MB wallpaper should fail with 16MB message, got %d: %s", codeOver, bodyOver)
	}

	// 6c. 保存 6 项新外观字段 + 自定义颜色 (#ff3366) + 浅白背景 (#ffffff) + failure_diagnostic_retention_days=9
	settingsBody, _ := json.Marshal(map[string]any{
		"settings": map[string]any{
			"background_image":                  "#ffffff",
			"font_color_type":                   "specified",
			"font_color":                        "#ff3366",
			"bg_brightness":                     85,
			"bg_saturate":                       125,
			"bg_blur":                           6,
			"bg_size":                           "contain",
			"bg_position_x":                     "left",
			"bg_position":                       "top",
			"card_radius":                       22,
			"failure_diagnostic_retention_days": 9,
		},
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(settingsBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT appearance & retention settings failed: status=%d", putResp.StatusCode)
	}

	if stats.FailureDiagnosticRetentionDays() != 9 {
		t.Fatalf("stats.FailureDiagnosticRetentionDays() = %d, want 9", stats.FailureDiagnosticRetentionDays())
	}

	// 6d. 验证三端首屏 HTML 注入新 CSS 变量、--card-rgb / --glass var(--card-alpha)，且浅白底文字色为深棕 #2c1d08 而非彩色 #ff3366！
	for _, pagePath := range []string{"/status", "/credentials", "/" + privateTestName + "/"} {
		r, err := http.Get(ts.URL + pagePath)
		if err != nil {
			t.Fatal(err)
		}
		htmlBytes, _ := io.ReadAll(r.Body)
		r.Body.Close()
		html := string(htmlBytes)
		for _, expectedCSS := range []string{
			"--bg-brightness:0.85",
			"--bg-saturate:1.25",
			"--bg-blur:6px",
			"--bg-size:contain",
			"--bg-pos-x:0%",
			"--bg-pos-y:0%",
			"--bg-pos:0% 0%",
			"--radius:22px",
			"--card-rgb:",
			"--veil-rgb:",
			"--veil-dark-rgb:",
			"var(--card-alpha, 0.46)",
			"--text-custom:#2c1d08",
			"--server-theme:1",
		} {
			if !strings.Contains(html, expectedCSS) {
				t.Fatalf("page %s missing expected CSS %q", pagePath, expectedCSS)
			}
		}
		if strings.Contains(html, "--text-custom:#ff3366") {
			t.Fatalf("page %s must never set --text-custom to user accent color #ff3366", pagePath)
		}
	}

	// 验证 check-auth 返回全部 6 个新外观字段
	caReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/"+privateTestName+"/api/check-auth", nil)
	caReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	caResp, err := http.DefaultClient.Do(caReq)
	if err != nil {
		t.Fatal(err)
	}
	var caBody map[string]any
	_ = json.NewDecoder(caResp.Body).Decode(&caBody)
	caResp.Body.Close()
	if caBody["bg_brightness"] != float64(85) || caBody["bg_saturate"] != float64(125) ||
		caBody["bg_blur"] != float64(6) || caBody["bg_size"] != "contain" ||
		caBody["bg_position_x"] != "left" || caBody["bg_position"] != "top" || caBody["card_radius"] != float64(22) {
		t.Fatalf("check-auth appearance fields mismatch: %+v", caBody)
	}

	// 验证非法 bg_position_x 返回 400
	badPosBody, _ := json.Marshal(map[string]any{"settings": map[string]any{"bg_position_x": "top"}})
	badPosReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(badPosBody))
	badPosReq.Header.Set("Content-Type", "application/json")
	badPosReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	badPosResp, err := http.DefaultClient.Do(badPosReq)
	if err != nil {
		t.Fatal(err)
	}
	badPosResp.Body.Close()
	if badPosResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid bg_position_x should fail with 400, got %d", badPosResp.StatusCode)
	}
}

func TestMaskGoogleKeyAndExpressSettingsCooldownContract(t *testing.T) {
	dots := strings.Repeat("•", 20)
	if got := maskGoogleKey(""); got != "" {
		t.Fatalf("maskGoogleKey empty = %q", got)
	}
	if got := maskGoogleKey("AIzaSyD12345678908f2a"); got != "AIzaSy"+dots+"8f2a" {
		t.Fatalf("maskGoogleKey >=12 = %q", got)
	}
	if got := maskGoogleKey("abcdef12"); got != "ab"+dots+"12" {
		t.Fatalf("maskGoogleKey 6..11 = %q", got)
	}
	if got := maskGoogleKey("short"); got != dots {
		t.Fatalf("maskGoogleKey <6 = %q", got)
	}

	ts, cookie := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, nil)

	doAdmin := func(method, subPath, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+"/"+privateTestName+subPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
		resp, reqErr := http.DefaultClient.Do(req)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. 保存项目组真密钥并读取圆点露位掩码
	realKey := "AIzaSyRealSecretKey99888f2a"
	code, raw := doAdmin(http.MethodPut, "/api/express/race-accounts", `{"accounts":[{"name":"主组","project_id":"my-gcp-proj-1","api_key":"`+realKey+`"}]}`)
	if code != http.StatusOK {
		t.Fatalf("PUT race-accounts failed: %d %s", code, raw)
	}
	code, raw = doAdmin(http.MethodGet, "/api/express/race-accounts", "")
	if code != http.StatusOK || !strings.Contains(raw, "AIzaSy"+dots+"8f2a") || strings.Contains(raw, realKey) {
		t.Fatalf("GET race-accounts mask mismatch: %d %s", code, raw)
	}
	var accResp struct {
		Accounts []struct {
			ID        string `json:"id"`
			KeyMasked string `json:"key_masked"`
		} `json:"accounts"`
	}
	_ = json.Unmarshal([]byte(raw), &accResp)
	accID := accResp.Accounts[0].ID

	// 2. 回传新圆点掩码与旧 4 中点掩码均应自动继承已保存真密钥
	for _, unchangedMask := range []string{accResp.Accounts[0].KeyMasked, legacyMaskGoogleKey(realKey)} {
		payload, _ := json.Marshal(map[string]any{
			"accounts": []map[string]any{{
				"id":         accID,
				"name":       "主组改名",
				"project_id": "my-gcp-proj-1",
				"api_key":    unchangedMask,
			}},
		})
		if c2, r2 := doAdmin(http.MethodPut, "/api/express/race-accounts", string(payload)); c2 != http.StatusOK {
			t.Fatalf("unchanged mask %q should inherit key, got %d %s", unchangedMask, c2, r2)
		}
		if saved := config.ExpressRaceAccounts(config.GetProvider()); len(saved) != 1 || saved[0].APIKey != realKey {
			t.Fatalf("inherited key mismatch: %+v", saved)
		}
	}

	// 3. 提交残损圆点掩码或旧中点掩码（不等于原掩码）必须返回 400 且不覆盖原真密钥
	for _, corrupted := range []string{"AIzaSy••corrupted", "AIza····bad", "AIzaSy\u007fbad"} {
		payload, _ := json.Marshal(map[string]any{
			"accounts": []map[string]any{{
				"id":         accID,
				"name":       "主组",
				"project_id": "my-gcp-proj-1",
				"api_key":    corrupted,
			}},
		})
		if c3, _ := doAdmin(http.MethodPut, "/api/express/race-accounts", string(payload)); c3 != http.StatusBadRequest {
			t.Fatalf("corrupted key %q should be rejected with 400, got %d", corrupted, c3)
		}
	}
	if saved := config.ExpressRaceAccounts(config.GetProvider()); len(saved) != 1 || saved[0].APIKey != realKey {
		t.Fatalf("corrupted PUT overwrote real key: %+v", saved)
	}

	// 4. Express exit_cooldown_seconds 默认 60s、0 合法保留、负数返 400
	code, raw = doAdmin(http.MethodGet, "/api/express/settings", "")
	if code != http.StatusOK || !strings.Contains(raw, `"exit_cooldown_seconds":60`) {
		t.Fatalf("GET express/settings default exit_cooldown_seconds mismatch: %d %s", code, raw)
	}
	if cNeg, rNeg := doAdmin(http.MethodPut, "/api/express/settings", `{"exit_cooldown_seconds":-1}`); cNeg != http.StatusBadRequest || !strings.Contains(rNeg, "节点冷却时间不能为负数") {
		t.Fatalf("negative exit_cooldown_seconds should return 400, got %d %s", cNeg, rNeg)
	}
	if cZero, rZero := doAdmin(http.MethodPut, "/api/express/settings", `{"exit_cooldown_seconds":0}`); cZero != http.StatusOK {
		t.Fatalf("zero exit_cooldown_seconds should succeed, got %d %s", cZero, rZero)
	}
	code, raw = doAdmin(http.MethodGet, "/api/express/settings", "")
	if code != http.StatusOK || !strings.Contains(raw, `"exit_cooldown_seconds":0`) {
		t.Fatalf("GET express/settings zero exit_cooldown_seconds mismatch: %d %s", code, raw)
	}
}

func TestExpressStreamKeepaliveIncludeThoughtsAndStripWithSearch(t *testing.T) {
	var attemptCount atomic.Int32
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		n := attemptCount.Add(1)
		rawBody, _ := io.ReadAll(r.Body)
		bodyStr := string(rawBody)

		// 流式请求（包含抗截断与搜索的非流式入口，因底层走 StreamChatCollect）必须被注入 includeThoughts:true
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			if !strings.Contains(bodyStr, `"includeThoughts":true`) {
				t.Errorf("upstream stream request missing injected includeThoughts:true: %s", bodyStr)
			}
		} else {
			// 普通直连非流式 :generateContent 不注入
			if strings.Contains(bodyStr, `"includeThoughts":true`) {
				t.Errorf("non-stream :generateContent should not inject includeThoughts:true: %s", bodyStr)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"unary ok"}]},"finishReason":"STOP"}]}`)
			return
		}

		// 模拟抗截断请求第 1 次遇到 streamFunctionCallArguments 不支持 400 降级重建请求体：重建后仍应保留 includeThoughts:true 和剥离标记！
		if n == 1 && strings.Contains(bodyStr, `"streamFunctionCallArguments":true`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid JSON payload: Unknown name \"streamFunctionCallArguments\" at 'tool_config.function_calling_config': Cannot find field."}}`)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		// 第 1 帧：纯思考保活帧（应解除排队超时并在交付层被静默吸收，绝不发空 SSE）
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"hidden-keepalive-thought\"}]}}],\"usageMetadata\":{\"promptTokenCount\":12,\"thoughtsTokenCount\":6}}\n\n")
		w.(http.Flusher).Flush()
		// 第 2 帧：思考 + 接地元数据 GroundingMetadata（思考剥离，但 GroundingMetadata 必须保留交付！）
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"search-thought\"}]},\"groundingMetadata\":{\"webSearchQueries\":[\"vertex arena\"]}}]}\n\n")
		w.(http.Flusher).Flush()

		// 若包含强制抗截断合成工具，按合成工具返回正文；否则直接返回普通正文 + 签名
		var parsed struct {
			Tools []struct {
				FunctionDeclarations []struct {
					Name string `json:"name"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(rawBody, &parsed)
		forcedName := ""
		for _, tl := range parsed.Tools {
			for _, fd := range tl.FunctionDeclarations {
				if strings.HasPrefix(fd.Name, config.DefaultForcedToolName) {
					forcedName = fd.Name
				}
			}
		}
		if forcedName != "" {
			_, _ = fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":%q,\"args\":{\"content\":\"anti-trunc-visible\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":9,\"totalTokenCount\":25}}\n\n", forcedName)
		} else {
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"more-hidden\",\"thoughtSignature\":\"sig-preserved\"},{\"text\":\"stream-visible\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":9,\"totalTokenCount\":25}}\n\n")
		}
	})
	client := server.Client()
	client.Timeout = 8 * time.Second

	// Case A: Gemini 流式（不显式要思考）-> 剥离全部隐藏思考，保留 sig-preserved、groundingMetadata 与可见正文
	respA, err := client.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent", "proj-ka", "key-ka", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	rawA, _ := io.ReadAll(respA.Body)
	_ = respA.Body.Close()
	strA := string(rawA)
	for _, forbidden := range []string{"hidden-keepalive-thought", "search-thought", "more-hidden"} {
		if strings.Contains(strA, forbidden) {
			t.Fatalf("Gemini stream leaked injected thought %q:\n%s", forbidden, strA)
		}
	}
	for _, expected := range []string{"webSearchQueries", "sig-preserved", "stream-visible"} {
		if !strings.Contains(strA, expected) {
			t.Fatalf("Gemini stream lost %q:\n%s", expected, strA)
		}
	}

	// Case B: OpenAI 流式 -> 不泄露 reasoning_content，且透传消息级 extra_content.google.thought_signature
	respB, err := client.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "proj-ka", "key-ka", strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	rawB, _ := io.ReadAll(respB.Body)
	_ = respB.Body.Close()
	strB := string(rawB)
	if strings.Contains(strB, "reasoning_content") || strings.Contains(strB, "hidden-keepalive-thought") {
		t.Fatalf("OpenAI stream leaked injected reasoning_content:\n%s", strB)
	}
	if !strings.Contains(strB, "stream-visible") || !strings.Contains(strB, `"thought_signature":"sig-preserved"`) {
		t.Fatalf("OpenAI stream missing visible text or thought_signature:\n%s", strB)
	}

	// Case C: -抗截断与搜索（经历 400 streamFunctionCallArguments 降级重建请求体 + 非流式 StreamChatCollect）
	attemptCount.Store(0)
	respC, err := client.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+url.PathEscape("gemini-4-carbon-抗截断与搜索")+":generateContent", "proj-ka", "key-ka", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"search"}]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	rawC, _ := io.ReadAll(respC.Body)
	_ = respC.Body.Close()
	strC := string(rawC)
	if strings.Contains(strC, "hidden-keepalive-thought") || strings.Contains(strC, "search-thought") {
		t.Fatalf("-抗截断与搜索 leaked injected thoughts after 400 fallback:\n%s", strC)
	}
	if !strings.Contains(strC, "anti-trunc-visible") || !strings.Contains(strC, "webSearchQueries") {
		t.Fatalf("-抗截断与搜索 lost unwrapped text or groundingMetadata:\n%s", strC)
	}
}
