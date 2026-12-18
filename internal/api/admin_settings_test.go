package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func adminGetSettingsRaw(t *testing.T, srvURL, cookie string) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srvURL+"/api/admin/settings", nil)
	if err != nil {
		t.Fatalf("adminGetSettingsRaw new request: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("adminGetSettingsRaw do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("adminGetSettingsRaw status=%d, want 200", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("adminGetSettingsRaw decode: %v", err)
	}
	return body
}

func TestAdminSettings_IPv6PolicyRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[{"results":[{"data":{}}]}]`))
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})

	cookie := adminLogin(t, fx.server.URL)

	t.Run("PUT 持久化三个 IPv6 字段", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"force_node_ipv6":     true,
				"host_ipv6_interface": "eth0",
				"host_ipv6_address":   "2001:db8::1",
			},
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT status=%d, want 200", resp.StatusCode)
		}

		config.InvalidateCache()
		got := config.Load()
		if !got.ForceNodeIPv6 {
			t.Error("PUT 后 ForceNodeIPv6=false, want true")
		}
		if got.HostIPv6Interface != "eth0" {
			t.Errorf("PUT 后 HostIPv6Interface=%q, want eth0", got.HostIPv6Interface)
		}
		if got.HostIPv6Address != "2001:db8::1" {
			t.Errorf("PUT 后 HostIPv6Address=%q, want 2001:db8::1", got.HostIPv6Address)
		}
	})

	t.Run("GET 返回三个 IPv6 字段", func(t *testing.T) {
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings, ok := body["settings"].(map[string]any)
		if !ok {
			t.Fatalf("响应缺少 settings 对象: %v", body)
		}
		if _, ok := settings["force_node_ipv6"]; !ok {
			t.Error("settings 缺少 force_node_ipv6")
		}
		if _, ok := settings["host_ipv6_interface"]; !ok {
			t.Error("settings 缺少 host_ipv6_interface")
		}
		if _, ok := settings["host_ipv6_address"]; !ok {
			t.Error("settings 缺少 host_ipv6_address")
		}
	})
}

// TestAdminSettings_SpecCoversGETResponse 锁定 PUT 规格表与 GET 响应的键集合一致。
func TestAdminSettings_SpecCoversGETResponse(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[{"results":[{"data":{}}]}]`))
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})

	cookie := adminLogin(t, fx.server.URL)
	body := adminGetSettingsRaw(t, fx.server.URL, cookie)
	settings, ok := body["settings"].(map[string]any)
	if !ok {
		t.Fatalf("GET /settings 响应缺少 settings 对象: %v", body)
	}

	getKeys := make(map[string]bool, len(settings))
	for k := range settings {
		getKeys[k] = true
	}
	for k := range adminSettingSpecs {
		if !getKeys[k] {
			t.Errorf("规格表键 %q 未出现在 GET 响应（面板将显示空白）", k)
		}
	}
	for k := range getKeys {
		if k == "exchange_rate_source" || k == "exchange_rate_date" || k == "exchange_rate_updated_at" || k == "background_display" {
			continue
		}
		if _, ok := adminSettingSpecs[k]; !ok {
			t.Errorf("GET 响应键 %q 不在 PUT 规格表中（保存会被静默丢弃）", k)
		}
	}
}

func TestAdminSettings_HealthDisableThresholdRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[{"results":[{"data":{}}]}]`))
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})

	cookie := adminLogin(t, fx.server.URL)

	t.Run("GET 返回默认 3", func(t *testing.T) {
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings := body["settings"].(map[string]any)
		if got, ok := settings["health_disable_threshold"].(float64); !ok || got != 3 {
			t.Errorf("health_disable_threshold=%v, want 3", settings["health_disable_threshold"])
		}
	})

	t.Run("PUT 持久化新值", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{"health_disable_threshold": 5},
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT status=%d, want 200", resp.StatusCode)
		}
		config.InvalidateCache()
		if got := config.Load().HealthDisableThreshold; got != 5 {
			t.Errorf("PUT 后 HealthDisableThreshold=%d, want 5", got)
		}
	})
}

func TestAdminSettingsBoundsAndAppearanceRoundTrip(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }, func(cfg *config.AppConfig) { cfg.AdminPassword = "test-admin-pw" })
	cookie := adminLogin(t, fx.server.URL)

	for key, spec := range adminSettingSpecs {
		if spec.kind != 'i' || spec.max != 0 {
			continue
		}
		response := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": map[string]any{key: 1000000}})
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("setting %s rejected a large valid integer: %d", key, response.StatusCode)
		}
	}

	// 验证外观精细调节三项范围校验与读写
	for _, bad := range []map[string]any{
		{"veil_opacity": -1},
		{"veil_opacity": 91},
		{"card_opacity": 9},
		{"card_opacity": 96},
		{"glass_blur": -1},
		{"glass_blur": 41},
	} {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": bad})
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("out-of-range appearance setting %v accepted: %d", bad, resp.StatusCode)
		}
	}

	resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
		"settings": map[string]any{
			"veil_opacity": 25,
			"card_opacity": 72,
			"glass_blur":   18,
		},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid appearance settings rejected: %d", resp.StatusCode)
	}
	p := config.GetProvider()
	if p.VeilOpacity() != 25 || p.CardOpacity() != 72 || p.GlassBlur() != 18 {
		t.Fatalf("appearance persistence mismatch: veil=%d card=%d blur=%d", p.VeilOpacity(), p.CardOpacity(), p.GlassBlur())
	}

	for _, invalid := range []any{-1, 1.5, "100", 1e30} {
		response := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": map[string]any{"batch_test_concurrency": invalid}})
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid setting %v accepted", invalid)
		}
	}
}
