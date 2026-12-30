package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestPublicServiceTogglesAndAdminBackgroundDecoupling(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService = config.DefaultPublicServiceSettings() // Enabled = false（个人模式）
		c.Express.Enabled = true
	})
	cfg := config.GetProvider()
	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(cfg) },
	}, "")
	defer pool.Close()
	app := NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: cfg, Public: pool})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. 个人模式下，所有公开页、公开背景、公开 /express/ 和根路径全返回 404，/healthz 返回 200。
	for _, p := range []string{
		"/", "/status", "/status.js", "/status.css", "/status-theme.js",
		"/status/data", "/status/background", "/status/background.jpg?v=" + defaultPublicBackground().version,
		"/credentials", "/credentials.js", "/credentials.css", "/credentials-theme.js",
		"/express/yes/v1beta/models", "/express/no/v1/chat/completions",
	} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("personal mode GET %s status=%d, want 404", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/status/personal", "/credentials"} {
		resp, err := http.Post(ts.URL+p, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("POST %s: %v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("personal mode POST %s status=%d, want 404", p, resp.StatusCode)
		}
	}

	// /healthz 在个人模式下始终 200 {"status":"ok"}
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var healthz map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&healthz)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || healthz["status"] != "ok" {
		t.Fatalf("/healthz unexpected: status=%d body=%+v", resp.StatusCode, healthz)
	}

	// 管理端背景图在关闭 /status 时依然通过 /{admin_path}/background(.jpg)?v=... 正常访问（无需 Cookie）。
	adminBgVerURL := fmt.Sprintf("%s/%s/background.jpg?v=%s", ts.URL, privateTestName, defaultPublicBackground().version)
	for _, u := range []string{ts.URL + "/" + privateTestName + "/background", adminBgVerURL} {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(raw) < 100 {
			t.Fatalf("admin background %s failed: status=%d len=%d", u, resp.StatusCode, len(raw))
		}
	}

	// 2. 仅开启凭据页（关闭状态页与昵称绑定）：/status 404，/credentials 200 且背景可用，POST /credentials 404。
	if err := config.WriteSettings(map[string]any{
		"public_service": map[string]any{
			"enabled":                  true,
			"express_gateway_enabled":  true,
			"status_page_enabled":      false,
			"personal_stats_enabled":   true,
			"credentials_page_enabled": true,
			"nickname_binding_enabled": false,
			"root_redirect_to_status":  true, // status 关闭时不应重定向
			"default_server_url":       "https://arena.example.test",
		},
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/status", "/status/data"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status-disabled GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	// 仅开 /credentials 时 /status/background 仍然放行供凭据页使用！
	resp, err = http.Get(ts.URL + "/status/background")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("credentials-only /status/background = %d, want 200", resp.StatusCode)
	}
	resp, err = http.Get(ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credHTML, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(credHTML), `"status_page_enabled":false`) ||
		!strings.Contains(string(credHTML), `"nickname_binding_enabled":false`) ||
		!strings.Contains(string(credHTML), `"default_server_url":"https://arena.example.test"`) ||
		!strings.Contains(string(credHTML), `"public_key":"`+cfg.PublicService().PublicKey+`"`) {
		t.Fatalf("credentials page missing injected toggles/defaults: status=%d", resp.StatusCode)
	}
	resp, err = http.Post(ts.URL+"/credentials", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("nickname-disabled POST /credentials = %d, want 404", resp.StatusCode)
	}

	// 3. 开启状态页但关闭个人战绩、凭据页与公开 /express 网关，开启根路径重定向。
	if err := config.WriteSettings(map[string]any{
		"public_service": map[string]any{
			"enabled":                  true,
			"express_gateway_enabled":  false,
			"status_page_enabled":      true,
			"personal_stats_enabled":   false,
			"credentials_page_enabled": false,
			"root_redirect_to_status":  true,
			"private_key":              config.Load().PublicService.PrivateKey,
		},
	}); err != nil {
		t.Fatal(err)
	}
	noRedirectClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err = noRedirectClient.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/status" {
		t.Fatalf("GET / redirect mismatch: status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, err = http.Get(ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	var statusPayload struct {
		Features struct {
			CredentialsPage bool `json:"credentials_page"`
			PersonalStats   bool `json:"personal_stats"`
		} `json:"features"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&statusPayload)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || statusPayload.Features.CredentialsPage || statusPayload.Features.PersonalStats {
		t.Fatalf("unexpected /status/data features: status=%d features=%+v", resp.StatusCode, statusPayload.Features)
	}

	resp, err = http.Post(ts.URL+"/status/personal", "application/json", strings.NewReader(`{"queries":["p"]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("personal-stats-disabled POST /status/personal = %d, want 404", resp.StatusCode)
	}

	// ps.Enabled=true 且 express_gateway_enabled=false 时公开 /express/ 返回 503
	req := publicTestRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", "friend", "visitor-key", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("express-gateway-disabled /express/ status=%d, want 503", resp.StatusCode)
	}
}

func TestPersonalGatewayEndToEndAndSecurityIsolation(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "test-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(false)
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfgBytes, _ := json.MarshalIndent(cfg, "", "  ")
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("owner:sk-personal-owner-key:personal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()
	resetAdminSessions()

	database, err := db.Open(filepath.Join(dir, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)
	store := db.NewUsageStore(database)
	stats.Init(store)
	t.Cleanup(stats.Close)

	var mu sync.Mutex
	var hostedSeenKeys []string
	var hostedSeenPaths []string
	var hostedSawAuthHeader bool
	var hostedSawKeyQuery bool

	hostedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		hostedSeenKeys = append(hostedSeenKeys, r.Header.Get("X-Goog-Api-Key"))
		hostedSeenPaths = append(hostedSeenPaths, r.URL.Path)
		if r.Header.Get("Authorization") != "" {
			hostedSawAuthHeader = true
		}
		if r.URL.Query().Has("key") {
			hostedSawKeyQuery = true
		}
		mu.Unlock()
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"personal-stream-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":3,"totalTokenCount":7}}`+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"personal-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":3,"totalTokenCount":7}}`)
	}))
	defer hostedUpstream.Close()

	var publicSeenKeys []string
	publicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		publicSeenKeys = append(publicSeenKeys, r.Header.Get("X-Goog-Api-Key"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"public-ok"}]},"finishReason":"STOP"}]}`)
	}))
	defer publicUpstream.Close()

	provider := config.GetProvider()
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(nil), exitMgr)
	directSvc := express.New(express.Options{
		Direct:   true,
		Endpoint: hostedUpstream.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(provider) },
	})
	defer directSvc.Close()
	vc.SetExpressRaceOpeners(directSvc, directSvc)

	publicPool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(provider) },
		Endpoint: publicUpstream.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "A"}} },
	}, "")
	defer publicPool.Close()

	srv := NewServer(ServerDeps{
		Public:  publicPool,
		VC:      vc,
		Keys:    keys,
		Cfg:     provider,
		Exit:    exitMgr,
		Entry:   entryMgr,
		IR:      irCache,
		Stats:   store,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. 管理员登录并通过 PUT /api/express/race-accounts 配置托管账号池（含 enabled + mode + accounts）。
	adminBase := ts.URL + "/" + privateTestName
	loginResp, err := http.Post(adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"test-admin-pw"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login failed: err=%v resp=%v", err, loginResp)
	}
	var adminCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			adminCookie = c
		}
	}
	loginResp.Body.Close()
	if adminCookie == nil {
		t.Fatal("missing admin cookie")
	}

	putAccounts := func(payload string) *http.Response {
		req, _ := http.NewRequest(http.MethodPut, adminBase+"/api/express/race-accounts", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 误把密钥填在 project_id 必须拒绝
	for _, badProj := range []string{"AIzaDummyTest1234567890", "AQ.Abcdef1234567890", "vxe1.eyJ2IjoxfQ", "vx1.eyJ2IjoxfQ", "vpriv1.secret", "sk-personal-key"} {
		resp := putAccounts(fmt.Sprintf(`{"enabled":true,"mode":"direct","accounts":[{"name":"bad","project_id":%q,"api_key":"hosted-secret-google-key"}]}`, badProj))
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("misplaced key project_id=%q accepted: status=%d", badProj, resp.StatusCode)
		}
	}

	// 保存私人项目池账号
	resp := putAccounts(`{"mode":"direct","accounts":[{"name":"主号","project_id":"my-personal-proj","api_key":"hosted-secret-google-key"}]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save race accounts failed: status=%d", resp.StatusCode)
	}

	// GET /api/admin/express/race-accounts 不回显明文 api_key，仅返回 mode 与脱敏 accounts
	getReq, _ := http.NewRequest(http.MethodGet, adminBase+"/api/express/race-accounts", nil)
	getReq.AddCookie(adminCookie)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	rawAcc, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || strings.Contains(string(rawAcc), "hosted-secret-google-key") {
		t.Fatalf("GET race-accounts failed or leaked key: status=%d body=%s", getResp.StatusCode, rawAcc)
	}
	var accView struct {
		Mode     string           `json:"mode"`
		Accounts []map[string]any `json:"accounts"`
	}
	_ = json.Unmarshal(rawAcc, &accView)
	if accView.Mode != "direct" || len(accView.Accounts) != 1 || accView.Accounts[0]["has_key"] != true || accView.Accounts[0]["key_masked"] == "" {
		t.Fatalf("unexpected race-accounts view: %+v", accView)
	}

	// 按 project_id 匹配（即使不传 id）留空 api_key 编辑名称时，自动继承已存明文 key！
	resp = putAccounts(`{"accounts":[{"name":"主号已改名","project_id":"my-personal-proj"}]}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit by project_id without key failed: status=%d", resp.StatusCode)
	}
	if got := config.ExpressRaceAccounts(provider)[0].APIKey; got != "hosted-secret-google-key" {
		t.Fatalf("key not inherited by project_id: got %q", got)
	}

	// 2. 验证个人直连标准路由：/v1/models、/v1beta/models、:countTokens、/v1/chat/completions、/v1beta/models/:generateContent、/v1/publishers/google/models/:streamGenerateContent
	// 2a. 未携带 key -> 401；携带 vxe1./vx1./vpub1./vpriv1. -> 403 Forbidden
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing key /v1/models = %d, want 401", resp.StatusCode)
	}

	for _, publicTok := range []string{
		publicTestToken("friend", "visitor-key"),
		"vx1.eyJ2IjoxfQ",
		provider.PublicService().PublicKey,
		"vpriv1.DummyPrivateKeyScalarValue123456",
	} {
		req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+publicTok)
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rawErr, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(rawErr), `"insufficient_key_scope"`) {
			t.Fatalf("public artifact %q on personal OpenAI gateway = %d (%s), want 403 insufficient_key_scope", publicTok, resp.StatusCode, rawErr)
		}
	}

	// 2b. GET /v1/models 双协议混响
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-personal-owner-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var v1Models map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&v1Models)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || v1Models["object"] != "list" || v1Models["models"] == nil || v1Models["data"] == nil {
		t.Fatalf("unexpected /v1/models response: status=%d body=%+v", resp.StatusCode, v1Models)
	}

	// 2c. GET /v1beta/models (?key=) 与 /v1/publishers/google/models (X-Goog-Api-Key) 纯 Gemini
	resp, err = http.Get(ts.URL + "/v1beta/models?key=sk-personal-owner-key")
	if err != nil {
		t.Fatal(err)
	}
	var v1betaModels map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&v1betaModels)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || v1betaModels["models"] == nil || v1betaModels["data"] != nil {
		t.Fatalf("unexpected /v1beta/models response: status=%d", resp.StatusCode)
	}

	// 2d. POST :countTokens 离线估算不触达上游
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1beta/models/gemini-4-argon:countTokens", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello world"}]}]}`))
	req.Header.Set("X-Goog-Api-Key", "sk-personal-owner-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ctResp struct {
		TotalTokens int `json:"totalTokens"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&ctResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || ctResp.TotalTokens <= 0 || len(hostedSeenKeys) != 0 {
		t.Fatalf("countTokens failed or called upstream: status=%d tokens=%d calls=%d", resp.StatusCode, ctResp.TotalTokens, len(hostedSeenKeys))
	}

	// 2e. OpenAI /v1/chat/completions
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hello"}]}`))
	req.Header.Set("Authorization", "Bearer sk-personal-owner-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "personal-ok") {
		t.Fatalf("/v1/chat/completions failed: status=%d body=%s", resp.StatusCode, bodyBytes)
	}

	// 2f. Gemini /v1beta/models/gemini-4-argon:generateContent (?key=) & /v1/publishers/google/models/...:streamGenerateContent
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1beta/models/gemini-4-argon:generateContent?key=sk-personal-owner-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "personal-ok") {
		t.Fatalf("/v1beta generateContent failed: status=%d body=%s", resp.StatusCode, bodyBytes)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/publishers/google/models/gemini-4-argon:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("X-Goog-Api-Key", "sk-personal-owner-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "personal-stream-ok") {
		t.Fatalf("/v1/publishers/google streamGenerateContent failed: status=%d body=%s", resp.StatusCode, bodyBytes)
	}

	// 确认上游拿到的全部是后台托管 key，且入站鉴权头与 ?key= 均已剥离。
	mu.Lock()
	if len(hostedSeenKeys) != 3 || hostedSawAuthHeader || hostedSawKeyQuery {
		t.Fatalf("personal upstream auth/stripping violation: calls=%d authHdr=%v keyQuery=%v", len(hostedSeenKeys), hostedSawAuthHeader, hostedSawKeyQuery)
	}
	for i, k := range hostedSeenKeys {
		if k != "hosted-secret-google-key" || !strings.Contains(hostedSeenPaths[i], "/projects/my-personal-proj/") {
			t.Fatalf("call %d used wrong hosted credential: key=%q path=%q", i, k, hostedSeenPaths[i])
		}
	}
	mu.Unlock()

	// 3. 安全红线回归：开启公开服务后，公开 /express/ 入口绝不触碰后台托管的 hosted-secret-google-key！
	if err := config.WriteSettings(map[string]any{
		"express":        map[string]any{"enabled": true},
		"public_service": map[string]any{"enabled": true, "express_gateway_enabled": true, "private_key": config.Load().PublicService.PrivateKey},
	}); err != nil {
		t.Fatal(err)
	}

	// 3a. 公开 /express/ 用个人专属 sk-key 必须返回 403 Forbidden，绝不回退到托管 key！
	hostedBefore := len(hostedSeenKeys)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Authorization", "Bearer sk-personal-owner-key")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(hostedSeenKeys) != hostedBefore {
		t.Fatalf("public /express/ with personal sk-key status=%d (want 403) calls=%d", resp.StatusCode, len(hostedSeenKeys))
	}

	// 3b. 公开 /express/ 用访客公钥加密的 vxe1. 凭据包，只能使用访客 key，绝不触碰托管池！
	visitorBundle, err := sealCredentialBundle(provider.PublicService().PublicKey, []credentialAccount{{ProjectID: "visitor-proj", Key: "visitor-own-google-key"}})
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Authorization", "Bearer "+visitorBundle)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(hostedSeenKeys) != hostedBefore || len(publicSeenKeys) != 1 || publicSeenKeys[0] != "visitor-own-google-key" {
		t.Fatalf("public /express/ isolation broken: status=%d hostedCalls=%d publicKeys=%v", resp.StatusCode, len(hostedSeenKeys)-hostedBefore, publicSeenKeys)
	}

	// 4. 关闭 personal_gateway_enabled 后，标准个人直连路由全部 404！
	if err := config.WriteSettings(map[string]any{"personal_gateway_enabled": false}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/v1/models", "/v1beta/models", "/v1/chat/completions"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
		req.Header.Set("Authorization", "Bearer sk-personal-owner-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("personal_gateway_enabled=false GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
}

func TestPersonalGatewayFailureDiagnostics(t *testing.T) {
	dir := t.TempDir()
	const inboundPersonalKey = "sk-personal-diag-secret-key-9988"
	const hostedGoogleKey = "AIzaSyHostedPersonalSecretKey7766"

	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "test-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(false)
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{
		ID:        "acc-diag-1",
		Name:      "诊断主号",
		ProjectID: "my-personal-diag-proj",
		APIKey:    hostedGoogleKey,
	}}
	cfgBytes, _ := json.MarshalIndent(cfg, "", "  ")
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("owner:"+inboundPersonalKey+":personal\n"), 0o600); err != nil {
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
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)
	usageStore := db.NewUsageStore(database)
	httpLogStore := db.NewHTTPLogStore(database)
	stats.Init(usageStore)
	t.Cleanup(stats.Close)
	stats.InitHTTPLog(httpLogStore)
	t.Cleanup(stats.CloseHTTPLog)

	var mu sync.Mutex
	var upstreamSawInboundSecret bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		mu.Lock()
		if strings.Contains(r.Header.Get("Authorization"), inboundPersonalKey) ||
			strings.Contains(r.URL.RawQuery, inboundPersonalKey) ||
			r.Header.Get("X-Goog-Api-Key") == inboundPersonalKey {
			upstreamSawInboundSecret = true
		}
		mu.Unlock()
		if strings.Contains(string(rawBody), "trigger-fail") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"personal upstream failed with key %s"}}`, hostedGoogleKey)
			return
		}
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"ok-stream"}]},"finishReason":"STOP"}]}`+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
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

	srv := NewServer(ServerDeps{
		VC:      vc,
		Keys:    keys,
		Cfg:     provider,
		Exit:    exitMgr,
		Entry:   entryMgr,
		IR:      irCache,
		Stats:   usageStore,
		HTTPLog: httpLogStore,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, urlStr string, headers map[string]string, body string, wantStatus int) (string, string) {
		t.Helper()
		req, err := http.NewRequest(method, urlStr, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d, want %d, body=%s", method, urlStr, resp.StatusCode, wantStatus, raw)
		}
		return resp.Header.Get("X-Request-Id"), string(raw)
	}

	// 1. 鉴权失败（401）与成功请求（200）都不应写入失败诊断。
	doReq(http.MethodPost, ts.URL+"/v1/chat/completions", map[string]string{"Authorization": "Bearer sk-wrong"}, `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`, http.StatusUnauthorized)
	doReq(http.MethodPost, ts.URL+"/v1/chat/completions", map[string]string{"Authorization": "Bearer " + inboundPersonalKey}, `{"model":"gemini-4-argon","messages":[{"role":"user","content":"normal-ok"}]}`, http.StatusOK)

	// 2. OpenAI /v1/chat/completions 上游 400 失败 -> 写入诊断并脱敏入站密钥、上游密钥与聊天内容。
	openaiFailID, openaiErrBody := doReq(
		http.MethodPost,
		ts.URL+"/v1/chat/completions",
		map[string]string{"Authorization": "Bearer " + inboundPersonalKey},
		`{"model":"gemini-4-argon","messages":[{"role":"user","content":"trigger-fail-private-openai-prompt"}]}`,
		http.StatusBadRequest,
	)
	if openaiFailID == "" || !strings.Contains(openaiErrBody, `"error"`) {
		t.Fatalf("unexpected openai error response: id=%q body=%s", openaiFailID, openaiErrBody)
	}

	// 3. Gemini :generateContent (?key=) 上游 400 失败 -> 写入诊断并脱敏 query key。
	gemFailID, gemErrBody := doReq(
		http.MethodPost,
		ts.URL+"/v1beta/models/gemini-4-argon:generateContent?key="+inboundPersonalKey,
		nil,
		`{"contents":[{"role":"user","parts":[{"text":"trigger-fail-private-gemini-prompt"}]}]}`,
		http.StatusBadRequest,
	)
	if gemFailID == "" || !strings.Contains(gemErrBody, `"error"`) {
		t.Fatalf("unexpected gemini generate error response: id=%q body=%s", gemFailID, gemErrBody)
	}

	// 4. Gemini :streamGenerateContent (X-Goog-Api-Key) 上游 400 失败 -> 写入诊断并脱敏请求头。
	streamFailID, _ := doReq(
		http.MethodPost,
		ts.URL+"/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse",
		map[string]string{"X-Goog-Api-Key": inboundPersonalKey},
		`{"contents":[{"role":"user","parts":[{"text":"trigger-fail-private-stream-prompt"}]}]}`,
		http.StatusBadRequest,
	)
	if streamFailID == "" {
		t.Fatal("missing X-Request-Id for streamGenerateContent")
	}

	// 5. 绕过 withMetrics 直接调用 handlePersonalGateway 时，仍应自动注入 RequestID 并记录失败诊断。
	directReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{invalid json`))
	directReq.Header.Set("Authorization", "Bearer "+inboundPersonalKey)
	directRec := httptest.NewRecorder()
	srv.handlePersonalGateway(directRec, directReq)
	directFailID := directRec.Header().Get("X-Request-Id")
	if directRec.Code != http.StatusBadRequest || directFailID == "" {
		t.Fatalf("direct handlePersonalGateway status=%d reqID=%q", directRec.Code, directFailID)
	}

	// 刷新异步日志队列后断言诊断表记录。
	stats.CloseHTTPLog()

	mu.Lock()
	leakedToUpstream := upstreamSawInboundSecret
	mu.Unlock()
	if leakedToUpstream {
		t.Fatal("inbound personal key leaked to upstream")
	}

	page, err := httpLogStore.History(1, 20, db.HTTPLogFilter{Scope: db.FailureDiagnosticScope})
	if err != nil {
		t.Fatalf("query failure diagnostics: %v", err)
	}
	if page.Total != 4 {
		t.Fatalf("failure diagnostic total=%d, want 4", page.Total)
	}
	byReqID := make(map[string]db.HTTPLogRecord, len(page.Items))
	for _, rec := range page.Items {
		byReqID[rec.RequestID] = rec
		combined := rec.FinalURL + rec.RequestHeaders + rec.RequestBody + rec.ResponseBody
		for _, secret := range []string{
			inboundPersonalKey,
			hostedGoogleKey,
			"trigger-fail-private-openai-prompt",
			"trigger-fail-private-gemini-prompt",
			"trigger-fail-private-stream-prompt",
		} {
			if strings.Contains(combined, secret) {
				t.Fatalf("diagnostic %q leaked sensitive text %q", rec.RequestID, secret)
			}
		}
	}

	for _, id := range []string{openaiFailID, gemFailID, streamFailID} {
		rec, ok := byReqID[id]
		if !ok {
			t.Fatalf("missing diagnostic entry for reqID=%q", id)
		}
		if rec.StatusCode != http.StatusBadRequest ||
			!strings.Contains(rec.ResponseBody, `"attempt_count":1`) ||
			!strings.Contains(rec.RequestBody, `[聊天内容已脱敏]`) {
			t.Fatalf("incomplete diagnostic entry for %q: %+v", id, rec)
		}
	}
	if !strings.Contains(byReqID[gemFailID].RequestHeaders, `"key":"[已脱敏]"`) {
		t.Fatalf("gemini query key not redacted in diagnostic headers: %s", byReqID[gemFailID].RequestHeaders)
	}
	if !strings.Contains(byReqID[openaiFailID].RequestHeaders, `"Authorization":"[已脱敏]"`) {
		t.Fatalf("openai Authorization header not redacted in diagnostic headers: %s", byReqID[openaiFailID].RequestHeaders)
	}
	if _, ok := byReqID[directFailID]; !ok {
		t.Fatalf("missing diagnostic entry for direct call reqID=%q", directFailID)
	}
}
