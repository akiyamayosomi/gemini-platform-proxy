package api

import (
	"bufio"
	"bytes"
	"context"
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
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestECIESKeyRotation_BidirectionalScopeIsolation_AndSettingsRedaction(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "test-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfg.Express.Enabled = true
	cfg.Express.PrivateEnabled = true
	cfg.Express.PrivatePath = "secret-express"
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{
		ID:        "p-acc-1",
		Name:      "Personal Pool 1",
		ProjectID: "personal-pool-proj",
		APIKey:    "hosted-personal-google-key",
	}}
	cfgPath := filepath.Join(dir, "config.json")
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("personal-owner:sk-personal-only-key:personal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()
	resetAdminSessions()

	database, err := db.Open(filepath.Join(dir, "arena.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)
	store := db.NewUsageStore(database)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`)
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
		Public: publicPool,
		VC:     vc,
		Keys:   keys,
		Cfg:    provider,
		Exit:   exitMgr,
		Entry:  entryMgr,
		IR:     irCache,
		Stats:  store,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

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

	// 1. GET /api/settings 返回 public_key，绝不返回 private_key 或 vpriv1.
	settingsReq, _ := http.NewRequest(http.MethodGet, adminBase+"/api/settings", nil)
	settingsReq.AddCookie(adminCookie)
	settingsResp, err := http.DefaultClient.Do(settingsReq)
	if err != nil {
		t.Fatal(err)
	}
	rawSettings, _ := io.ReadAll(settingsResp.Body)
	settingsResp.Body.Close()
	if settingsResp.StatusCode != http.StatusOK || strings.Contains(string(rawSettings), "private_key") || strings.Contains(string(rawSettings), "vpriv1.") {
		t.Fatalf("GET /api/settings leaked private_key: status=%d body=%s", settingsResp.StatusCode, rawSettings)
	}
	initPub := provider.PublicService().PublicKey
	if len(initPub) != 93 || !strings.Contains(string(rawSettings), `"public_key":"`+initPub+`"`) {
		t.Fatalf("GET /api/settings missing 93-char public_key %q: %s", initPub, rawSettings)
	}

	oldBundle, err := sealCredentialBundle(initPub, []credentialAccount{{ProjectID: "visitor-proj", Key: "visitor-gkey"}})
	if err != nil {
		t.Fatal(err)
	}

	// 2. 个人直连密钥与公共服务凭据权限边界校验
	// 2a. 拿着 vpub1. / vpriv1. / vxe1. / vx1. 调个人直连全端点 -> 403 Forbidden
	for _, pubArtifact := range []string{initPub, "vpriv1.FakePrivateKeyScalar1234567890", oldBundle, "vx1.eyJ2IjoxfQ"} {
		for _, ep := range []struct {
			method     string
			path       string
			body       string
			wantOpenAI bool
		}{
			{http.MethodGet, "/v1/models", "", false},
			{http.MethodPost, "/v1/chat/completions", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`, true},
			{http.MethodPost, "/v1beta/models/gemini-4-argon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, false},
		} {
			var bodyReader io.Reader
			if ep.body != "" {
				bodyReader = strings.NewReader(ep.body)
			}
			req, _ := http.NewRequest(ep.method, ts.URL+ep.path, bodyReader)
			req.Header.Set("Authorization", "Bearer "+pubArtifact)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			errBytes, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s %s with %q got %d, want 403 (%s)", ep.method, ep.path, pubArtifact[:10], resp.StatusCode, errBytes)
			}
			if ep.wantOpenAI && !strings.Contains(string(errBytes), `"insufficient_key_scope"`) {
				t.Fatalf("expected OpenAI code insufficient_key_scope, got %s", errBytes)
			}
			if !ep.wantOpenAI && !strings.Contains(string(errBytes), `"PERMISSION_DENIED"`) {
				t.Fatalf("expected Gemini status PERMISSION_DENIED, got %s", errBytes)
			}
		}
	}

	// 2b. 拿着个人专属 sk- 密钥调 /express/yes/...、/{private_path}/yes/...、POST /credentials -> 全部 403 Forbidden
	for _, pubPath := range []string{
		"/express/yes/v1beta/models",
		"/express/yes/v1/chat/completions",
		"/secret-express/yes/v1beta/models",
	} {
		method := http.MethodGet
		var body io.Reader
		if strings.HasSuffix(pubPath, "/chat/completions") {
			method = http.MethodPost
			body = strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)
		}
		req, _ := http.NewRequest(method, ts.URL+pubPath, body)
		req.Header.Set("Authorization", "Bearer sk-personal-only-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with personal sk-key got %d, want 403", method, pubPath, resp.StatusCode)
		}
	}
	nickBody, _ := json.Marshal(map[string]string{"bundle": "sk-personal-only-key", "nickname": "owner"})
	nickResp, err := http.Post(ts.URL+"/credentials", "application/json", bytes.NewReader(nickBody))
	if err != nil {
		t.Fatal(err)
	}
	nickResp.Body.Close()
	if nickResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /credentials with personal sk-key got %d, want 403", nickResp.StatusCode)
	}

	// 2c. 使用不受支持的 vx1. 格式调 /express/yes/... -> 401 Unauthorized
	legacyReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", nil)
	legacyReq.Header.Set("Authorization", "Bearer vx1.eyJ2IjoxfQ")
	legacyResp, err := http.DefaultClient.Do(legacyReq)
	if err != nil {
		t.Fatal(err)
	}
	legacyBytes, _ := io.ReadAll(legacyResp.Body)
	legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(legacyBytes), "生成新的代理密码") || !strings.Contains(string(legacyBytes), "/credentials") {
		t.Fatalf("legacy vx1. bundle should return 401 upgrade notice, got %d: %s", legacyResp.StatusCode, legacyBytes)
	}

	// 3. 轮换密钥前，oldBundle 在公开网关与私用路径别名均 200 放行
	for _, okPath := range []string{"/express/yes/v1beta/models", "/secret-express/yes/v1beta/models"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+okPath, nil)
		req.Header.Set("Authorization", "Bearer "+oldBundle)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("before rotation GET %s got %d, want 200", okPath, resp.StatusCode)
		}
	}

	// 4. 调用 POST /api/public-service/rotate-key 轮换密钥对！
	rotReq, _ := http.NewRequest(http.MethodPost, adminBase+"/api/public-service/rotate-key", strings.NewReader(`{}`))
	rotReq.Header.Set("Content-Type", "application/json")
	rotReq.AddCookie(adminCookie)
	rotResp, err := http.DefaultClient.Do(rotReq)
	if err != nil {
		t.Fatal(err)
	}
	var rotBody struct {
		OK        bool   `json:"ok"`
		PublicKey string `json:"public_key"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&rotBody)
	rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || !rotBody.OK || len(rotBody.PublicKey) != 93 || rotBody.PublicKey == initPub {
		t.Fatalf("rotate-key unexpected response: status=%d body=%+v initPub=%q", rotResp.StatusCode, rotBody, initPub)
	}
	// 确认其他 public_service 开关在轮换后完整保留
	if !provider.PublicService().Enabled || provider.PublicService().PublicKey != rotBody.PublicKey {
		t.Fatalf("public_service state corrupted after rotation: %+v", provider.PublicService())
	}

	// 5. 轮换后旧 vxe1. 包立即失效返回 401（解密缓存按 serverPub 隔离绝不误命中）！
	staleReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", nil)
	staleReq.Header.Set("Authorization", "Bearer "+oldBundle)
	staleResp, err := http.DefaultClient.Do(staleReq)
	if err != nil {
		t.Fatal(err)
	}
	staleBytes, _ := io.ReadAll(staleResp.Body)
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(staleBytes), "重新生成") {
		t.Fatalf("rotated-out vxe1. bundle must immediately return 401, got %d: %s", staleResp.StatusCode, staleBytes)
	}

	// 新公钥加密的新 vxe1. 包立即 200 生效！
	newBundle, err := sealCredentialBundle(rotBody.PublicKey, []credentialAccount{{ProjectID: "visitor-proj", Key: "visitor-gkey"}})
	if err != nil {
		t.Fatal(err)
	}
	freshReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", nil)
	freshReq.Header.Set("Authorization", "Bearer "+newBundle)
	freshResp, err := http.DefaultClient.Do(freshReq)
	if err != nil {
		t.Fatal(err)
	}
	freshResp.Body.Close()
	if freshResp.StatusCode != http.StatusOK {
		t.Fatalf("new vxe1. bundle after rotation got %d, want 200", freshResp.StatusCode)
	}
}

func TestPersonalDirectTrafficZeroTraceStealthInPublicLobbyAndVisibleInAdmin(t *testing.T) {
	stats.Close()
	clearActiveRequestsForPersonalTest()

	dir := t.TempDir()
	activeFields := []string{"username", "model", "state", "first_ms"}
	historyFields := []string{"time", "username", "model", "result", "total_tokens", "cost"}
	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "test-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PublicService.StatusPageEnabled = config.BoolPtr(true)
	cfg.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
	cfg.PersonalGatewayEnabled = config.BoolPtr(true)
	cfg.PublicActiveFields = &activeFields
	cfg.PublicHistoryFields = &historyFields
	cfg.Express.Enabled = true
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
		{
			ID:        "p-1",
			Name:      "Active Personal",
			ProjectID: "personal-stealth-proj",
			APIKey:    "personal-hosted-key",
		},
		{
			ID:        "p-2",
			Name:      "Disabled Personal",
			ProjectID: "disabled-proj",
			APIKey:    "disabled-key",
			Disabled:  true,
		},
	}
	inRate := 1.0
	outRate := 2.0
	cfg.ModelPrices = []config.ModelPrice{{
		Model:            "gemini-4-argon",
		InputPerMillion:  &inRate,
		OutputPerMillion: &outRate,
	}}
	rate := 7.0
	cfg.USDToCNY = &rate

	cfgPath := filepath.Join(dir, "config.json")
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("secret-owner:sk-owner-stealth-key:owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()
	resetAdminSessions()

	database, err := db.Open(filepath.Join(dir, "stealth.db"))
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	stats.SetPublicTrackingEnabled(true)
	t.Cleanup(func() {
		clearActiveRequestsForPersonalTest()
		stats.Close()
		_ = database.Close()
	})
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)

	holdPersonalStream := make(chan struct{})
	var closeHoldOnce sync.Once
	releaseHold := func() { closeHoldOnce.Do(func() { close(holdPersonalStream) }) }
	defer releaseHold()

	personalUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "HOLD_INFLIGHT") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"inflight-chunk"}]}}]}`+"\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-holdPersonalStream:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":50,"totalTokenCount":150}}`+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"personal-finished"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":500,"totalTokenCount":1500}}`)
	}))
	defer personalUpstream.Close()

	publicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"public-finished"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}`)
	}))
	defer publicUpstream.Close()

	provider := config.GetProvider()
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(nil), exitMgr)
	directSvc := express.New(express.Options{
		Direct:   true,
		Endpoint: personalUpstream.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(provider) },
	})
	defer directSvc.Close()
	vc.SetExpressRaceOpeners(directSvc, directSvc)

	publicPool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(provider) },
		Endpoint: publicUpstream.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "NodeA"}} },
	}, "")
	defer publicPool.Close()

	srv := NewServer(ServerDeps{
		Public: publicPool,
		VC:     vc,
		Keys:   keys,
		Cfg:    provider,
		Exit:   exitMgr,
		Entry:  entryMgr,
		IR:     irCache,
		Stats:  store,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. 先跑完 2 条个人直连请求（OpenAI + Gemini）并强制刷盘落库。
	pReq1, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hello personal"}]}`))
	pReq1.Header.Set("Authorization", "Bearer sk-owner-stealth-key")
	pReq1.Header.Set("X-User-Id", "secret-personal-user")
	pResp1, err := http.DefaultClient.Do(pReq1)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(pResp1.Body)
	pResp1.Body.Close()
	if pResp1.StatusCode != http.StatusOK {
		t.Fatalf("personal chat completions status=%d", pResp1.StatusCode)
	}

	pReq2, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello personal 2"}]}]}`))
	pReq2.Header.Set("X-Goog-Api-Key", "sk-owner-stealth-key")
	pResp2, err := http.DefaultClient.Do(pReq2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(pResp2.Body)
	pResp2.Body.Close()
	if pResp2.StatusCode != http.StatusOK {
		t.Fatalf("personal generateContent status=%d", pResp2.StatusCode)
	}

	// 2. 启动 1 条个人直连流式请求并保持在途已出字状态（若未隔离则会进入 active + winners！）。
	firstChunkArrived := make(chan struct{})
	var streamWG sync.WaitGroup
	streamWG.Add(1)
	go func() {
		defer streamWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"HOLD_INFLIGHT"}]}]}`))
		req.Header.Set("Authorization", "Bearer sk-owner-stealth-key")
		req.Header.Set("X-User-Id", "secret-personal-user")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			if strings.Contains(line, "inflight-chunk") {
				select {
				case <-firstChunkArrived:
				default:
					close(firstChunkArrived)
				}
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-firstChunkArrived:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for personal inflight first chunk")
	}

	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	srv.status.invalidateAll()

	// 3. 仅有个人直连流量时，公开 /status/data 不返回任何个人直连记录。
	statusResp, err := http.Get(ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	rawStatusZero, _ := io.ReadAll(statusResp.Body)
	statusResp.Body.Close()
	for _, secretName := range []string{"secret-personal-user", "secret-owner", "personal-stealth-proj"} {
		if strings.Contains(string(rawStatusZero), secretName) {
			t.Fatalf("public /status/data leaked personal identity %q: %s", secretName, rawStatusZero)
		}
	}
	var zeroStatus struct {
		ActiveCount int              `json:"active_count"`
		OutputCount int              `json:"output_count"`
		Active      []map[string]any `json:"active"`
		Winners     []map[string]any `json:"winners"`
		History     []map[string]any `json:"history"`
		HistoryTot  int64            `json:"history_total"`
		Run         struct {
			Requests int64    `json:"requests"`
			Tokens   int64    `json:"tokens"`
			CostUSD  *float64 `json:"cost_usd"`
		} `json:"run"`
		RunToday struct {
			Requests int64    `json:"requests"`
			Tokens   int64    `json:"tokens"`
			CostUSD  *float64 `json:"cost_usd"`
		} `json:"run_today"`
		Hourly struct {
			Buckets []db.PublicHourlySuccessPoint `json:"buckets"`
		} `json:"hourly_success_72h"`
		Leaderboard map[string][]map[string]any `json:"leaderboard"`
	}
	if err := json.Unmarshal(rawStatusZero, &zeroStatus); err != nil {
		t.Fatal(err)
	}
	if zeroStatus.ActiveCount != 0 || zeroStatus.OutputCount != 0 || len(zeroStatus.Active) != 0 || len(zeroStatus.Winners) != 0 ||
		len(zeroStatus.History) != 0 || zeroStatus.HistoryTot != 0 ||
		zeroStatus.Run.Requests != 0 || zeroStatus.Run.Tokens != 0 || zeroStatus.Run.CostUSD != nil ||
		zeroStatus.RunToday.Requests != 0 || zeroStatus.RunToday.Tokens != 0 || zeroStatus.RunToday.CostUSD != nil {
		t.Fatalf("personal traffic left trace in public /status/data: %+v", zeroStatus)
	}
	for _, b := range zeroStatus.Hourly.Buckets {
		if b.Requests != 0 || b.Success != 0 {
			t.Fatalf("personal traffic leaked into hourly_success_72h bucket: %+v", b)
		}
	}
	for board, rows := range zeroStatus.Leaderboard {
		if len(rows) != 0 {
			t.Fatalf("personal traffic leaked into leaderboard.%s: %+v", board, rows)
		}
	}

	// 4. POST /status/personal 查询个人直连身份同样不返回个人直连记录。
	pQueryBody, _ := json.Marshal(map[string]any{
		"queries": []string{"secret-personal-user", "secret-owner", "personal-stealth-proj"},
		"range":   "all",
	})
	pStatusResp, err := http.Post(ts.URL+"/status/personal", "application/json", bytes.NewReader(pQueryBody))
	if err != nil {
		t.Fatal(err)
	}
	var pStatusData struct {
		ActiveCount int              `json:"active_count"`
		HistoryTot  int64            `json:"history_total"`
		Active      []map[string]any `json:"active"`
		History     []map[string]any `json:"history"`
		Summary     struct {
			Requests int64 `json:"requests"`
			Tokens   int64 `json:"tokens"`
		} `json:"summary"`
	}
	_ = json.NewDecoder(pStatusResp.Body).Decode(&pStatusData)
	pStatusResp.Body.Close()
	if pStatusData.ActiveCount != 0 || pStatusData.HistoryTot != 0 || len(pStatusData.Active) != 0 || len(pStatusData.History) != 0 || pStatusData.Summary.Requests != 0 {
		t.Fatalf("personal traffic leaked into POST /status/personal: %+v", pStatusData)
	}

	// 5. 再发 1 条真实公开网关请求，确认公开请求正常计入大厅，而个人请求仍 100% 隐身！
	pubBundle, err := sealCredentialBundle(provider.PublicService().PublicKey, []credentialAccount{{ProjectID: "public-player-1", Key: "visitor-google-key"}})
	if err != nil {
		t.Fatal(err)
	}
	pubReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello arena"}]}]}`))
	pubReq.Header.Set("Authorization", "Bearer "+pubBundle)
	pubResp, err := http.DefaultClient.Do(pubReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(pubResp.Body)
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("public race request failed: %d", pubResp.StatusCode)
	}
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	srv.status.invalidateAll()

	afterPubResp, err := http.Get(ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	var afterPubStatus struct {
		HistoryTot int64 `json:"history_total"`
		Run        struct {
			Requests int64 `json:"requests"`
			Tokens   int64 `json:"tokens"`
		} `json:"run"`
		RunToday struct {
			Requests int64 `json:"requests"`
			Tokens   int64 `json:"tokens"`
		} `json:"run_today"`
	}
	_ = json.NewDecoder(afterPubResp.Body).Decode(&afterPubStatus)
	afterPubResp.Body.Close()
	if afterPubStatus.HistoryTot != 1 || afterPubStatus.Run.Requests != 1 || afterPubStatus.Run.Tokens != 30 || afterPubStatus.RunToday.Requests != 1 || afterPubStatus.RunToday.Tokens != 30 {
		t.Fatalf("public lobby should count ONLY the 1 public request (30 tokens), got %+v", afterPubStatus)
	}

	// 6. 管理员后台 /api/stats/live?monitor=1&resources=1 与 /api/stats/records 完整可见且带 personal_direct: true！
	adminBase := ts.URL + "/" + privateTestName
	loginResp, err := http.Post(adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"test-admin-pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	var adminCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			adminCookie = c
		}
	}
	loginResp.Body.Close()

	liveReq, _ := http.NewRequest(http.MethodGet, adminBase+"/api/stats/live?monitor=1&resources=1", nil)
	liveReq.AddCookie(adminCookie)
	liveResp, err := http.DefaultClient.Do(liveReq)
	if err != nil {
		t.Fatal(err)
	}
	var liveBody struct {
		Run       stats.RunSummary      `json:"run"`
		PublicRun stats.RunSummary      `json:"public_run"`
		Active    []stats.ActiveRequest `json:"active"`
		Resources struct {
			PersonalAccountsActive int `json:"personal_accounts_active"`
		} `json:"resources"`
	}
	_ = json.NewDecoder(liveResp.Body).Decode(&liveBody)
	liveResp.Body.Close()
	if liveBody.Run.Requests != 3 || liveBody.PublicRun.Requests != 1 {
		t.Fatalf("admin live run=%d (want 3) public_run=%d (want 1)", liveBody.Run.Requests, liveBody.PublicRun.Requests)
	}
	if liveBody.Resources.PersonalAccountsActive != 1 {
		t.Fatalf("admin live resources mismatch: %+v", liveBody.Resources)
	}
	var inflightPersonalReqID string
	for _, a := range liveBody.Active {
		if a.PersonalDirect && a.FinishedAt == 0 {
			inflightPersonalReqID = a.ReqID
		}
	}
	if inflightPersonalReqID == "" {
		t.Fatalf("admin live active missing personal_direct=true inflight request: %+v", liveBody.Active)
	}

	// 验证管理员可正常强制停止该个人直连在途请求！
	stopReq, _ := http.NewRequest(http.MethodPost, adminBase+"/api/requests/stop", strings.NewReader(fmt.Sprintf(`{"req_id":%q}`, inflightPersonalReqID)))
	stopReq.Header.Set("Content-Type", "application/json")
	stopReq.AddCookie(adminCookie)
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatal(err)
	}
	stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusOK {
		t.Fatalf("admin stop personal request status=%d", stopResp.StatusCode)
	}
	streamWG.Wait()
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}

	// 验证 /api/stats/records 中个人记录 personal_direct=true、公开记录 personal_direct=false
	recReq, _ := http.NewRequest(http.MethodGet, adminBase+"/api/stats/records?page=1&limit=20", nil)
	recReq.AddCookie(adminCookie)
	recResp, err := http.DefaultClient.Do(recReq)
	if err != nil {
		t.Fatal(err)
	}
	var recBody struct {
		Total int64            `json:"total"`
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(recResp.Body).Decode(&recBody)
	recResp.Body.Close()
	if recBody.Total != 4 || len(recBody.Items) != 4 {
		t.Fatalf("expected 4 total history records (3 personal + 1 public), got total=%d len=%d", recBody.Total, len(recBody.Items))
	}
	personalCnt, publicCnt := 0, 0
	for _, it := range recBody.Items {
		isPers, ok := it["personal_direct"].(bool)
		if !ok {
			t.Fatalf("history record missing boolean personal_direct field: %+v", it)
		}
		if isPers {
			personalCnt++
		} else {
			publicCnt++
		}
	}
	if personalCnt != 3 || publicCnt != 1 {
		t.Fatalf("unexpected personal/public record split: personal=%d public=%d", personalCnt, publicCnt)
	}
}

func TestAdminPathHotUpdateAndSeamlessSessionMigration(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", cfgPath)

	oldPath := "OldAdminPath1234"
	newPath := "NewAdminPath5678"
	cfg := config.DefaultConfig()
	cfg.AdminPath = oldPath
	cfg.AdminPassword = "hot-path-password"
	cfg.Express.PrivatePath = "express1"
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	config.InvalidateCache()

	srv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: NewAPIKeyManager()})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/"+oldPath+"/api/login", "application/json", strings.NewReader(`{"password":"hot-path-password"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: status=%v err=%v", loginResp, err)
	}
	var oldCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName && c.MaxAge > 0 {
			oldCookie = c
		}
	}
	loginResp.Body.Close()
	if oldCookie == nil {
		t.Fatal("missing session cookie on login")
	}

	// 非 16 位路径应被 400 拦截
	badReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+oldPath+"/api/settings", strings.NewReader(`{"settings":{"admin_path":"short"}}`))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.AddCookie(oldCookie)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid admin_path, got %d", badResp.StatusCode)
	}

	// 合法 16 位新路径热修改应成功，并签发 Path=/NewAdminPath5678/ 的延续会话 Cookie
	rotReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+oldPath+"/api/settings", strings.NewReader(fmt.Sprintf(`{"settings":{"admin_path":%q}}`, newPath)))
	rotReq.Header.Set("Content-Type", "application/json")
	rotReq.AddCookie(oldCookie)
	rotResp, err := http.DefaultClient.Do(rotReq)
	if err != nil {
		t.Fatal(err)
	}
	var newCookie *http.Cookie
	for _, c := range rotResp.Cookies() {
		if c.Name == adminCookieName && c.Path == "/"+newPath+"/" && c.MaxAge > 0 {
			newCookie = c
		}
	}
	rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || newCookie == nil {
		t.Fatalf("hot admin_path update failed: status=%d newCookie=%v", rotResp.StatusCode, newCookie)
	}

	// 旧路径必须立即返回 404
	oldPageResp, err := http.Get(ts.URL + "/" + oldPath + "/")
	if err != nil {
		t.Fatal(err)
	}
	oldPageResp.Body.Close()
	if oldPageResp.StatusCode != http.StatusNotFound {
		t.Fatalf("old admin path must immediately return 404, got %d", oldPageResp.StatusCode)
	}

	// 新路径页面与已认证 API 立即生效且免重新登录
	newPageResp, err := http.Get(ts.URL + "/" + newPath + "/")
	if err != nil {
		t.Fatal(err)
	}
	newPageResp.Body.Close()
	if newPageResp.StatusCode != http.StatusOK {
		t.Fatalf("new admin path page expected 200, got %d", newPageResp.StatusCode)
	}
	checkReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/"+newPath+"/api/settings", nil)
	checkReq.AddCookie(newCookie)
	checkResp, err := http.DefaultClient.Do(checkReq)
	if err != nil {
		t.Fatal(err)
	}
	var getBody struct {
		Settings struct {
			AdminPath string `json:"admin_path"`
		} `json:"settings"`
	}
	_ = json.NewDecoder(checkResp.Body).Decode(&getBody)
	checkResp.Body.Close()
	if checkResp.StatusCode != http.StatusOK || getBody.Settings.AdminPath != newPath {
		t.Fatalf("new admin path settings check failed: status=%d admin_path=%q", checkResp.StatusCode, getBody.Settings.AdminPath)
	}
}
