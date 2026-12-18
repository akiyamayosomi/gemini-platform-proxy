package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
)

func TestAdminPutModels_Strict1To1SpacelessAliasValidation(t *testing.T) {
	dir := t.TempDir()
	modelsPath := filepath.Join(dir, "models.json")
	t.Setenv("GPP_MODELS", modelsPath)
	config.InvalidateModelsCache()
	t.Cleanup(config.InvalidateModelsCache)

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }, func(c *config.AppConfig) {
		c.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)

	putModels := func(payload map[string]any) (int, string) {
		resp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, payload)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. 含空格别名 -> 400
	status, msg := putModels(map[string]any{
		"models":    []string{"gemini-nano-banana-3"},
		"alias_map": map[string]string{"Nano Banana 3": "gemini-nano-banana-3"},
	})
	if status != http.StatusBadRequest || !strings.Contains(msg, "空格") {
		t.Fatalf("expected 400 for space in alias, got status=%d body=%s", status, msg)
	}

	// 2. 与模型真实 ID 重名 -> 400
	status, msg = putModels(map[string]any{
		"models":    []string{"gemini-nano-banana-3", "gemini-4-argon"},
		"alias_map": map[string]string{"gemini-4-argon": "gemini-nano-banana-3"},
	})
	if status != http.StatusBadRequest || !strings.Contains(msg, "重名") {
		t.Fatalf("expected 400 for model-ID collision, got status=%d body=%s", status, msg)
	}

	// 3. 同一模型设置多个不同别名 -> 400
	status, msg = putModels(map[string]any{
		"models": []string{"gemini-nano-banana-3"},
		"alias_map": map[string]string{
			"NanoBanana3":    "gemini-nano-banana-3",
			"NanoBanana3Alt": "gemini-nano-banana-3",
		},
	})
	if status != http.StatusBadRequest || !strings.Contains(msg, "唯一别名") {
		t.Fatalf("expected 400 for duplicate target aliases, got status=%d body=%s", status, msg)
	}

	// 4. 合法 1:1 无空格别名 -> 200
	status, msg = putModels(map[string]any{
		"models":    []string{"gemini-nano-banana-3", "gemini-4-argon"},
		"alias_map": map[string]string{"NanoBanana3": "gemini-nano-banana-3"},
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200 for valid 1:1 alias, got status=%d body=%s", status, msg)
	}
}

func TestAdminFingerprintVerifyEndpoint_LoopbackTLSAndHeaders(t *testing.T) {
	t.Cleanup(func() { _, _ = fingerprint.Apply(fingerprint.Selection{}) })
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }, func(c *config.AppConfig) {
		c.AdminPassword = "test-admin-pw"
		c.Express.UpstreamHeaderMode = config.ExpressHeadersBrowser
		c.BrowserFingerprintPreset = "chrome_158"
	})
	cookie := adminLogin(t, fx.server.URL)

	req, _ := http.NewRequest(http.MethodPost, fx.server.URL+"/api/admin/fingerprint/verify", nil)
	req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /fingerprint/verify: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
	var report struct {
		OK          bool              `json:"ok"`
		Mode        string            `json:"mode"`
		TLSVersion  string            `json:"tls_version"`
		ALPN        string            `json:"alpn"`
		CipherSuite string            `json:"cipher_suite"`
		Headers     map[string]string `json:"headers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.Mode != "browser" || report.TLSVersion != "TLS 1.3" || report.ALPN != "h2" || report.CipherSuite == "" {
		t.Fatalf("unexpected verify report: %+v", report)
	}
	if !strings.Contains(report.Headers["User-Agent"], "Chrome/158.0.0.0") || report.Headers["Sec-Fetch-Site"] != "cross-site" {
		t.Fatalf("missing modern Chrome headers: %+v", report.Headers)
	}
}

func TestAdminStatsWindowDaysAndMultiDimensionalMetrics(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().Unix()
	usdRecent := 0.25
	cnyRecent := 1.80
	usdOld := 1.00
	cnyOld := 7.20
	if err := store.InsertBatch([]db.UsageRecord{
		{
			TS:             now - 3600,
			ReqID:          "recent-1",
			Model:          "gemini-4-argon",
			APIKeyName:     "owner",
			NodeName:       "Tokyo",
			NodeURI:        "vless://tokyo",
			Success:        true,
			StatusCode:     200,
			PromptTokens:   100,
			TotalTokens:    300,
			UpstreamTTFBMs: 420,
			RateLimits:     3,
			UsageAccounting: db.UsageAccounting{
				Channel: "express",
				CostUSD: &usdRecent,
				CostCNY: &cnyRecent,
			},
		},
		{
			TS:             now - 20*86400,
			ReqID:          "old-1",
			Model:          "gemini-4-carbon",
			APIKeyName:     "legacy-key",
			NodeName:       "US",
			NodeURI:        "vless://us",
			Success:        true,
			StatusCode:     200,
			PromptTokens:   500,
			TotalTokens:    1000,
			UpstreamTTFBMs: 1200,
			RateLimits:     5,
			UsageAccounting: db.UsageAccounting{
				Channel: "express",
				CostUSD: &usdOld,
				CostCNY: &cnyOld,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	adm := &AdminHandler{handler: handler{cfg: config.StaticProvider(config.DefaultConfig()), deps: ServerDeps{Stats: store}}}
	w7 := httptest.NewRecorder()
	adm.adminGetStats(w7, httptest.NewRequest(http.MethodGet, "/api/admin/stats?days=7", nil))
	if w7.Code != http.StatusOK {
		t.Fatalf("stats?days=7 status=%d body=%s", w7.Code, w7.Body.String())
	}
	var res7 struct {
		Days          int64           `json:"days"`
		WindowSummary db.UsageSummary `json:"window_summary"`
		ByModel       []db.UsageRow   `json:"by_model"`
		ByKey         []db.UsageRow   `json:"by_key"`
		ByNode        []db.UsageRow   `json:"by_node"`
		History       []db.UsagePoint `json:"history"`
	}
	if err := json.Unmarshal(w7.Body.Bytes(), &res7); err != nil {
		t.Fatal(err)
	}
	if res7.Days != 7 || res7.WindowSummary.Requests != 1 || res7.WindowSummary.RateLimits != 3 || len(res7.ByModel) != 1 {
		t.Fatalf("days=7 window filtering mismatch: %+v", res7)
	}
	m := res7.ByModel[0]
	if m.RateLimits != 3 || m.AvgUpstreamTTFBMs != 420 || m.CostUSD == nil || *m.CostUSD != 0.25 || m.CostCNY == nil || *m.CostCNY != 1.80 {
		t.Fatalf("by_model multi-dimensional fields mismatch: %+v", m)
	}
	if len(res7.History) != 1 || res7.History[0].RateLimits != 3 || res7.History[0].AvgUpstreamTTFBMs != 420 || res7.History[0].CostUSD == nil || *res7.History[0].CostUSD != 0.25 {
		t.Fatalf("history series multi-dimensional fields mismatch: %+v", res7.History)
	}

	// days=30 包含两条记录
	w30 := httptest.NewRecorder()
	adm.adminGetStats(w30, httptest.NewRequest(http.MethodGet, "/api/admin/stats?days=30", nil))
	var res30 struct {
		WindowSummary db.UsageSummary `json:"window_summary"`
		ByModel       []db.UsageRow   `json:"by_model"`
	}
	_ = json.Unmarshal(w30.Body.Bytes(), &res30)
	if res30.WindowSummary.Requests != 2 || res30.WindowSummary.RateLimits != 8 || len(res30.ByModel) != 2 {
		t.Fatalf("days=30 window summary mismatch: %+v", res30)
	}
}

func TestAppearanceThemeCSSInjectionAndStartupBanner(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.VeilOpacity = config.IntPtr(22)
	cfg.CardOpacity = config.IntPtr(68)
	cfg.GlassBlur = config.IntPtr(19)
	cfg.BackgroundImage = "#1a2b3c"
	p := config.StaticProvider(cfg)

	rendered := string(injectPageThemeStyleFor([]byte("<html><head></head><body></body></html>"), p, `"#1a2b3c"`))
	for _, want := range []string{"--veil-alpha:0.22", "--card-alpha:0.68", "--glass-blur:19px"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing CSS variable %q in injected HTML: %s", want, rendered)
		}
	}

	// 验证首次启动输出初始密码明文与完整 URL，后续常规重启隐藏密码只提示路径
	var firstBuf bytes.Buffer
	EmitAdminStartupBanner(&firstBuf, "0.0.0.0:2156", "AbCdEfGh12345678", "initSecretPw99", true)
	firstOut := firstBuf.String()
	if !strings.Contains(firstOut, "http://127.0.0.1:2156/AbCdEfGh12345678/") || !strings.Contains(firstOut, "initSecretPw99") {
		t.Fatalf("first-run banner missing URL or initial password: %s", firstOut)
	}

	subsequent := FormatAdminStartupBanner("192.168.1.50:9000", "AbCdEfGh12345678", "", false)
	if !strings.Contains(subsequent, "http://192.168.1.50:9000/AbCdEfGh12345678/") || strings.Contains(subsequent, "initSecretPw99") || strings.Contains(subsequent, "初始密码") {
		t.Fatalf("subsequent restart banner leaked password or missed custom host: %s", subsequent)
	}
}

func TestPersonalGeminiStreamEmitsIdleHeartbeat(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"first\"}]}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(1150 * time.Millisecond)
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"second\"}]},\"finishReason\":\"STOP\"}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}, func(c *config.AppConfig) {
		c.StreamHeartbeatSeconds = 1
	})

	resp := doPost(t, fx.server.URL+"/v1beta/models/gemini-2.5-flash:streamGenerateContent", "sk-test-key", simpleUserBody())
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), ": keep-alive") || !strings.Contains(string(raw), "second") {
		t.Fatalf("expected personal Gemini stream to emit : keep-alive during idle pause, got:\n%s", raw)
	}
}
