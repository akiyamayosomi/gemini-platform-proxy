package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
)

// testFixture 封装集成测试用到的依赖。
type testFixture struct {
	server       *httptest.Server
	mockUpstream *httptest.Server
	keys         *APIKeyManager
	vc           *vertex.VertexAIClient
}

// assembleDomainManagers 构造测试专用的领域成品实例（与 main.go 装配链同构，
// 但使用独立 IRCache 与传入 DB，实现用例间完全隔离）。
func assembleDomainManagers(database *sql.DB) (*exitpool.Manager, *entrypool.EntryManager, *transport.IRCache) {
	irCache := transport.NewIRCache()
	resolver := transport.NewIdentityResolver(irCache)
	exitMgr := exitpool.NewManager(database, resolver, exitpool.Hooks{
		InvalidateParsed: irCache.InvalidateBatch,
	}, nil)
	entryMgr := entrypool.NewEntryManager(database, resolver, entrypool.EntryHooks{
		InvalidateParsed: irCache.InvalidateOne,
	}, nil)
	return exitMgr, entryMgr, irCache
}

// testVCConfig 为测试中的 VertexAIClient 构造默认直连 Express 账号配置，
// 不修改写入磁盘的 config.json，避免影响 admin 设置与账户兼容性测试。
func testVCConfig(cfg config.AppConfig) config.AppConfig {
	vcCfg := cfg
	if len(vcCfg.ExpressRaceAccounts) == 0 {
		vcCfg.ExpressRaceMode = "direct"
		vcCfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{
			ID:        "test-acc",
			Name:      "Test Express",
			ProjectID: "test-project",
			APIKey:    "test-express-key",
		}}
	}
	return vcCfg
}

type healthTestProbe = func(context.Context, *transport.Session) error

func testFastNodeDownload(context.Context, *transport.Session, int64) (float64, error) {
	return 10.0, nil
}

func healthDeps(t *testing.T, cfg config.ConfigProvider, probe healthTestProbe) ServerDeps {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "health-deps.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)
	dialer := transport.NewSingDialer(cfg, transport.DialerDeps{Cache: irCache, Namer: exitMgr, Entries: entryMgr})
	t.Cleanup(dialer.StopAll)
	vc := vertex.NewVertexAIClient(cfg, transport.NewNetworkClient(dialer), exitMgr)
	exitMgr.StartHealthWorker()
	t.Cleanup(exitMgr.StopHealthWorker)
	return ServerDeps{
		VC:                vc,
		Cfg:               cfg,
		Exit:              exitMgr,
		Entry:             entryMgr,
		Dialer:            dialer,
		IR:                irCache,
		Imports:           importer.NewService(),
		ConnectivityProbe: probe,
		NodeDownload:      testFastNodeDownload,
	}
}

func waitHealthSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-t.Context().Done():
		t.Fatal("timed out waiting for test signal")
	}
}

func testOKConnectivityProbe(context.Context, *transport.Session) error {
	return nil
}

// pipelineTestHandler 挂载真实生产 handlePersonalGateway + handleHealthz + admin 路由，
// 供协议管道与管理端集成测试复用；公开门控由 TestPublicAPI* 经 srv.Handler() 验证。
func (s *Server) pipelineTestHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handlePersonalGateway)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/admin", s.admin.handleAdminPage)
	mux.HandleFunc("/admin/", s.admin.handleAdminPage)
	mux.HandleFunc("/api/admin/", s.admin.handleAdminAPI)
	m := &middleware{cfg: s.mw.cfg, keys: s.mw.keys}
	return m.withRecover(m.withCORS(m.withConcurrencyLimit(m.withMetrics(m.withBodyLimit(mux)))))
}

// newTestServer 创建完整的测试服务器。
//
// 设置临时 config.json、api_keys.txt、内存 DB 与 mock Vertex Express 上游，
// 通过 ExpressRaceOpeners 指向 mock 服务，默认注入直通连通性探针。
func newTestServer(t *testing.T) *testFixture {
	t.Helper()
	return newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(geminiNonStreamingResponse()))
	}, nil)
}

// newTestServerCustomMock 创建带自定义 mock upstream handler 的测试服务器。
// 同时允许调用方修改 config 后再创建 VertexAIClient。
// dialers 为可选的 dialer 参数，用于并行池测试。
func newTestServerCustomMock(t *testing.T, mockHandler http.HandlerFunc, cfgMod func(*config.AppConfig), dialers ...transport.ProxyDialer) *testFixture {
	t.Helper()

	dir := t.TempDir()

	// ── 基础 config ──
	cfg := config.DefaultConfig()
	cfg.AdminPassword = "test-admin-pw"
	if cfgMod != nil {
		cfgMod(&cfg)
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), cfgBytes, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("GPP_CONFIG", filepath.Join(dir, "config.json"))
	config.InvalidateCache()

	// ── api_keys.txt ──
	keysContent := "test:sk-test-key:Test Key\n"
	if err := os.WriteFile(filepath.Join(dir, "api_keys.txt"), []byte(keysContent), 0o644); err != nil {
		t.Fatalf("write api_keys: %v", err)
	}
	t.Setenv("GPP_API_KEYS", filepath.Join(dir, "api_keys.txt"))

	// ── DB ──
	database, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)

	// ── mock upstream 使用可取消 BaseContext ──
	// 当 handler 阻塞（如 upstream_hang 测试）时，cleanup 先取消 baseCtx，
	// 使所有活跃 handler 的 r.Context().Done() 立即触发，避免 httptest.Server.Close()
	// 因等待 handler 返回而长时间挂起。
	mockUpstreamCtx, mockUpstreamCancel := context.WithCancel(context.Background())
	mockUpstream := httptest.NewUnstartedServer(http.HandlerFunc(mockHandler))
	mockUpstream.Config.BaseContext = func(net.Listener) context.Context {
		return mockUpstreamCtx
	}
	mockUpstream.Start()

	// ── VertexAIClient + Express Opener ──
	var dialer transport.ProxyDialer
	if len(dialers) > 0 {
		dialer = dialers[0]
	}
	vcCfg := testVCConfig(cfg)
	netClient := transport.NewNetworkClient(dialer)
	vc := vertex.NewVertexAIClient(config.StaticProvider(vcCfg), netClient, exitMgr)
	directSvc := express.New(express.Options{
		Direct:   true,
		Endpoint: mockUpstream.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(config.StaticProvider(vcCfg)) },
	})
	vc.SetExpressRaceOpeners(directSvc, directSvc)

	// ── 恢复全局状态 ──
	resetAdminSessions()
	stats.SetPublicTrackingEnabled(config.StaticProvider(cfg).PublicService().StatusPageEnabled)
	keys := NewAPIKeyManager()
	keys.LoadKeys()

	// ── HTTP server ──
	srv := NewServer(ServerDeps{
		VC:                vc,
		Keys:              keys,
		Cfg:               config.StaticProvider(cfg),
		Exit:              exitMgr,
		Entry:             entryMgr,
		Dialer:            dialer,
		Imports:           importer.NewService(),
		ConnectivityProbe: testOKConnectivityProbe,
		NodeDownload:      testFastNodeDownload,
		IR:                irCache,
	})
	ts := httptest.NewServer(srv.pipelineTestHandler())

	t.Cleanup(func() {
		ts.Close()
		directSvc.Close()
		mockUpstreamCancel()
		mockUpstream.Close()
		_ = database.Close()
		config.InvalidateCache()
	})

	return &testFixture{
		server:       ts,
		mockUpstream: mockUpstream,
		keys:         keys,
		vc:           vc,
	}
}

// doPost 发送 POST 请求，body 自动 JSON 序列化。apiKey 为空时省略 Authorization 头。
func doPost(t *testing.T, url, apiKey string, body any) *http.Response {
	t.Helper()
	var buf io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		buf = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(http.MethodPost, url, buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	return resp
}

// geminiNonStreamingResponse 返回标准 Gemini 非流式响应的 JSON。
func geminiNonStreamingResponse() string {
	return `{"candidates":[{"content":{"parts":[{"text":"Hello! How can I help you today?"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}`
}
