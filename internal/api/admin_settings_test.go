package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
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
		if k == "exchange_rate_source" || k == "exchange_rate_date" || k == "exchange_rate_updated_at" || k == "background_display" || k == "timezone_label" {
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

	// 验证外观精细调节各项范围校验与读写（含卡片圆角 0..32、缩放 10..500、偏移 -100..100）
	for _, bad := range []map[string]any{
		{"veil_opacity": -1},
		{"veil_opacity": 91},
		{"card_opacity": 9},
		{"card_opacity": 96},
		{"glass_blur": -1},
		{"glass_blur": 41},
		{"card_radius": -1},
		{"card_radius": 33},
		{"bg_zoom": 9},
		{"bg_zoom": 501},
		{"bg_offset_x": -100.1},
		{"bg_offset_x": 100.1},
		{"bg_offset_y": -100.1},
		{"bg_offset_y": 100.1},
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
			"card_radius":  0,
			"bg_zoom":      500,
			"bg_offset_x":  -100,
			"bg_offset_y":  99.64,
		},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid appearance settings rejected: %d", resp.StatusCode)
	}
	p := config.GetProvider()
	if p.VeilOpacity() != 25 || p.CardOpacity() != 72 || p.GlassBlur() != 18 ||
		p.CardRadius() != 0 || p.BgZoom() != 500 || p.BgOffsetX() != -100 || p.BgOffsetY() != 99.6 {
		t.Fatalf("appearance persistence mismatch: veil=%d card=%d blur=%d radius=%d zoom=%d off=(%g,%g)",
			p.VeilOpacity(), p.CardOpacity(), p.GlassBlur(), p.CardRadius(), p.BgZoom(), p.BgOffsetX(), p.BgOffsetY())
	}

	for _, invalid := range []any{-1, 1.5, "100", 1e30} {
		response := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": map[string]any{"batch_test_concurrency": invalid}})
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid setting %v accepted", invalid)
		}
	}
}

func TestAdminSettings_RequestPolicyAndTakeoverModeRoundTrip(t *testing.T) {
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

	t.Run("GET 返回新 5 项、takeover_mode 与推荐预设", func(t *testing.T) {
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings := body["settings"].(map[string]any)
		if settings["non_stream_mode"] != config.DefaultNonStreamMode ||
			settings["error_response_mode"] != config.DefaultErrorResponseMode ||
			settings["unsupported_thinking_policy"] != config.DefaultUnsupportedThinkingPolicy ||
			settings["mixed_tools_policy"] != config.DefaultMixedToolsPolicy ||
			settings["anti_truncate_other_tools_policy"] != config.DefaultAntiTruncateOtherToolsMode ||
			settings["inject_stream_tool_args"] != config.DefaultInjectStreamToolArgs {
			t.Fatalf("常规新策略默认值不符: %+v", settings)
		}
		tmView, ok := settings["takeover_mode"].(map[string]any)
		if !ok || tmView["inject_stream_tool_args"] != false || tmView["error_response_mode"] != config.ErrorResponseModeStandard {
			t.Fatalf("settings.takeover_mode 缺失或默认字段异常: %+v", settings["takeover_mode"])
		}
		rec, ok := body["takeover_mode_recommended"].(map[string]any)
		if !ok || rec["non_stream_mode"] != config.NonStreamModeUpstreamStream ||
			rec["unsupported_thinking_policy"] != config.UnsupportedThinkingDefault ||
			rec["inject_stream_tool_args"] != false ||
			rec["error_response_mode"] != config.ErrorResponseModeStandard {
			t.Fatalf("takeover_mode_recommended 异常: %+v", body["takeover_mode_recommended"])
		}
	})

	t.Run("PUT 校验非法枚举与布尔返回 400", func(t *testing.T) {
		for _, bad := range []map[string]any{
			{"non_stream_mode": "invalid"},
			{"unsupported_thinking_policy": "silent"},
			{"mixed_tools_policy": "allow"},
			{"anti_truncate_other_tools_policy": "fail"},
			{"inject_stream_tool_args": "yes"},
			{"takeover_mode": map[string]any{"inject_stream_tool_args": "yes"}},
			{"takeover_mode": map[string]any{"anti_truncate_other_tools_policy": "fail"}},
			{"takeover_mode": map[string]any{"search_grounding_mode": "invalid"}},
			{"takeover_mode": map[string]any{"queue_timeout_seconds": -1}},
			{"takeover_mode": map[string]any{"priority_headers_mode": "bad"}},
		} {
			resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": bad})
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("非法配置 %v 应返回 400，实得 %d", bad, resp.StatusCode)
			}
		}
	})

	t.Run("PUT 持久化新 5 项（含 error 档位与 inject_stream_tool_args）与 takeover_mode 增量字段", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"non_stream_mode":                  "upstream_stream",
				"unsupported_thinking_policy":      "default",
				"mixed_tools_policy":               "strip_builtin",
				"anti_truncate_other_tools_policy": "error",
				"inject_stream_tool_args":          true,
				"takeover_mode": map[string]any{
					"force_return_thoughts_gemini":     true,
					"force_override_thinking":          true,
					"anti_truncate_other_tools_policy": "error",
					"inject_stream_tool_args":          true,
					"force_anti_truncate":              true,
					"search_grounding_mode":            "force_on",
					"strip_external_tools":             true,
					"strip_structured_output":          true,
					"queue_timeout_seconds":            75,
					"priority_headers_mode":            "force_off",
					"safety_settings":                  map[string]any{},
				},
			},
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT status=%d, want 200", resp.StatusCode)
		}

		config.InvalidateCache()
		p := config.GetProvider()
		if p.NonStreamMode() != config.NonStreamModeUpstreamStream ||
			p.UnsupportedThinkingPolicy() != config.UnsupportedThinkingDefault ||
			p.MixedToolsPolicy() != config.MixedToolsStripBuiltin ||
			p.AntiTruncateOtherToolsPolicy() != config.AntiTruncateOtherToolsError ||
			!p.InjectStreamToolArgs() {
			t.Fatalf("常规策略持久化失败: %+v", p.RequestPolicy())
		}
		tm := p.TakeoverModeSettings()
		if !tm.ForceReturnThoughtsGemini || !tm.ForceOverrideThinking ||
			tm.AntiTruncateOtherToolsPolicy != config.AntiTruncateOtherToolsError ||
			!tm.InjectStreamToolArgs || !tm.ForceAntiTruncate ||
			tm.SearchGroundingMode != config.SearchGroundingForceOn ||
			!tm.StripExternalTools || !tm.StripStructuredOutput ||
			tm.QueueTimeoutSeconds != 75 || tm.PriorityHeadersMode != config.PriorityHeadersForceOff ||
			len(tm.SafetySettings) != 0 {
			t.Fatalf("takeover_mode 持久化失败: %+v", tm)
		}
	})
}

func TestAdminSettings_BgFocusMobileAndDiscordHeaderRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)

	t.Run("开箱默认线上外观配置与未登录顶栏开关视图", func(t *testing.T) {
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings := body["settings"].(map[string]any)
		if settings["bg_size"] != "contain" || settings["bg_zoom"] != float64(200) ||
			settings["bg_offset_x"] != float64(9) || settings["bg_offset_y"] != float64(8) ||
			settings["bg_focus_x"] != float64(50) || settings["bg_focus_y"] != float64(50) {
			t.Fatalf("默认桌面外观应匹配线上精调配置，实得 size=%v zoom=%v offset=(%v,%v) focus=(%v,%v)",
				settings["bg_size"], settings["bg_zoom"], settings["bg_offset_x"], settings["bg_offset_y"],
				settings["bg_focus_x"], settings["bg_focus_y"])
		}
		if settings["veil_opacity"] != float64(60) ||
			settings["mobile_bg_custom"] != true || settings["mobile_bg_size"] != "cover" ||
			settings["mobile_bg_focus_x"] != float64(43.8) || settings["mobile_bg_focus_y"] != float64(44) ||
			settings["mobile_bg_zoom"] != float64(167) || settings["mobile_bg_offset_x"] != float64(0) ||
			settings["mobile_bg_offset_y"] != float64(0) {
			t.Fatalf("默认窄屏背景参数应匹配线上精调配置: %+v", settings)
		}
		ps := settings["public_service"].(map[string]any)
		da := ps["discord_auth"].(map[string]any)
		if da["show_header_when_unauthenticated"] != true {
			t.Fatalf("discord_auth.show_header_when_unauthenticated 默认应为 true，实得 %v", da["show_header_when_unauthenticated"])
		}
	})

	t.Run("越界焦点、非法窄屏参数与非布尔顶栏开关返回 400", func(t *testing.T) {
		for _, bad := range []map[string]any{
			{"bg_focus_x": -0.1},
			{"bg_focus_x": 100.1},
			{"bg_focus_y": -1},
			{"bg_focus_y": 101},
			{"mobile_bg_custom": "yes"},
			{"mobile_bg_size": "stretch"},
			{"mobile_bg_focus_x": -0.1},
			{"mobile_bg_focus_x": 100.1},
			{"mobile_bg_focus_y": -1},
			{"mobile_bg_focus_y": 101},
			{"mobile_bg_zoom": 9},
			{"mobile_bg_zoom": 501},
			{"mobile_bg_offset_x": -100.1},
			{"mobile_bg_offset_x": 100.1},
			{"mobile_bg_offset_y": -100.1},
			{"mobile_bg_offset_y": 100.1},
			{"public_service": map[string]any{"discord_auth": map[string]any{"show_header_when_unauthenticated": "false"}}},
		} {
			resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": bad})
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("非法配置 %v 应返回 400，实得 %d", bad, resp.StatusCode)
			}
		}
	})

	t.Run("旧版 bg_position_x/bg_position 写入自动同步 bg_focus_x/bg_focus_y", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"bg_position_x": "right",
				"bg_position":   "top",
			},
		})
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT 旧对齐字段失败: %d", resp.StatusCode)
		}
		config.InvalidateCache()
		p := config.GetProvider()
		if p.BgFocusX() != 100 || p.BgFocusY() != 0 {
			t.Fatalf("旧对齐字段应推导为 100/0，实得 %g/%g", p.BgFocusX(), p.BgFocusY())
		}
	})

	t.Run("0.1% 精细焦点、扩宽后窄屏独立参数与 show_header_when_unauthenticated 完整读写", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"card_radius":        32,
				"bg_focus_x":         23.44,
				"bg_focus_y":         78.66,
				"mobile_bg_custom":   true,
				"mobile_bg_size":     "contain",
				"mobile_bg_focus_x":  61.3,
				"mobile_bg_focus_y":  14.8,
				"mobile_bg_zoom":     385,
				"mobile_bg_offset_x": -88.5,
				"mobile_bg_offset_y": 99.2,
				"public_service": map[string]any{
					"discord_auth": map[string]any{
						"show_header_when_unauthenticated": false,
					},
				},
			},
		})
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT 新外观与顶栏开关失败: %d", resp.StatusCode)
		}
		config.InvalidateCache()
		p := config.GetProvider()
		if p.CardRadius() != 32 || p.BgFocusX() != 23.4 || p.BgFocusY() != 78.7 || p.BgPositionX() != "left" || p.BgPosition() != "bottom" {
			t.Fatalf("桌面焦点持久化异常: radius=%d focus=(%g,%g) legacy=(%s,%s)", p.CardRadius(), p.BgFocusX(), p.BgFocusY(), p.BgPositionX(), p.BgPosition())
		}
		if !p.MobileBgCustom() || p.MobileBgSize() != "contain" ||
			p.MobileBgFocusX() != 61.3 || p.MobileBgFocusY() != 14.8 ||
			p.MobileBgZoom() != 385 || p.MobileBgOffsetX() != -88.5 || p.MobileBgOffsetY() != 99.2 {
			t.Fatalf("窄屏参数持久化异常: custom=%v size=%s focus=(%g,%g) zoom=%d offset=(%g,%g)",
				p.MobileBgCustom(), p.MobileBgSize(), p.MobileBgFocusX(), p.MobileBgFocusY(),
				p.MobileBgZoom(), p.MobileBgOffsetX(), p.MobileBgOffsetY())
		}
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings := body["settings"].(map[string]any)
		ps := settings["public_service"].(map[string]any)
		da := ps["discord_auth"].(map[string]any)
		if da["show_header_when_unauthenticated"] != false {
			t.Fatalf("GET discord_auth.show_header_when_unauthenticated 应为 false，实得 %v", da["show_header_when_unauthenticated"])
		}
		if p.PublicService().DiscordAuth.ShowHeaderWhenUnauthenticated != false {
			t.Fatalf("EffectiveDiscordAuth.ShowHeaderWhenUnauthenticated 应为 false")
		}
	})
}

func TestAdminSettings_ErrorResponseModeRoundTrip(t *testing.T) {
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

	t.Run("GET 默认值为 standard 且 takeover 推荐预设为 standard", func(t *testing.T) {
		body := adminGetSettingsRaw(t, fx.server.URL, cookie)
		settings := body["settings"].(map[string]any)
		if settings["error_response_mode"] != config.ErrorResponseModeStandard {
			t.Fatalf("settings.error_response_mode=%v, want %q", settings["error_response_mode"], config.ErrorResponseModeStandard)
		}
		tmView := settings["takeover_mode"].(map[string]any)
		if tmView["error_response_mode"] != config.ErrorResponseModeStandard {
			t.Fatalf("settings.takeover_mode.error_response_mode=%v, want %q", tmView["error_response_mode"], config.ErrorResponseModeStandard)
		}
		rec := body["takeover_mode_recommended"].(map[string]any)
		if rec["error_response_mode"] != config.ErrorResponseModeStandard {
			t.Fatalf("takeover_mode_recommended.error_response_mode=%v, want %q", rec["error_response_mode"], config.ErrorResponseModeStandard)
		}
	})

	t.Run("PUT 非法枚举或类型错误返回明确 400", func(t *testing.T) {
		for _, bad := range []map[string]any{
			{"error_response_mode": ""},
			{"error_response_mode": "invalid"},
			{"error_response_mode": 123},
			{"error_response_mode": true},
			{"takeover_mode": map[string]any{"error_response_mode": ""}},
			{"takeover_mode": map[string]any{"error_response_mode": "bad_mode"}},
			{"takeover_mode": map[string]any{"error_response_mode": 42}},
		} {
			resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": bad})
			var errBody map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&errBody)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("非法配置 %v 应返回 400，实得 %d (%v)", bad, resp.StatusCode, errBody)
			}
			errObj, _ := errBody["error"].(map[string]any)
			msg, _ := errObj["message"].(string)
			if msg == "" {
				t.Fatalf("非法配置 %v 应返回明确 error.message，实得 %v", bad, errBody)
			}
		}
	})

	t.Run("PUT 独立持久化常规与 takeover_mode 的 error_response_mode 并规范化", func(t *testing.T) {
		resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"error_response_mode": " AUTH_CHAT_REPLY ",
				"takeover_mode": map[string]any{
					"error_response_mode": "chat_reply",
				},
			},
		})
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT status=%d, want 200", resp.StatusCode)
		}

		config.InvalidateCache()
		p := config.GetProvider()
		if got := p.ErrorResponseMode(); got != config.ErrorResponseModeAuthChatReply {
			t.Fatalf("Provider.ErrorResponseMode()=%q, want %q", got, config.ErrorResponseModeAuthChatReply)
		}
		if got := config.Load().ErrorResponseMode; got != config.ErrorResponseModeAuthChatReply {
			t.Fatalf("AppConfig.ErrorResponseMode=%q, want %q", got, config.ErrorResponseModeAuthChatReply)
		}
		if got := p.TakeoverModeSettings().ErrorResponseMode; got != config.ErrorResponseModeChatReply {
			t.Fatalf("TakeoverModeSettings.ErrorResponseMode=%q, want %q", got, config.ErrorResponseModeChatReply)
		}

		// 反向切换验证 chat_reply 与回切 standard
		resp2 := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{
			"settings": map[string]any{
				"error_response_mode": "chat_reply",
				"takeover_mode": map[string]any{
					"error_response_mode": "STANDARD",
				},
			},
		})
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("二次 PUT status=%d, want 200", resp2.StatusCode)
		}
		config.InvalidateCache()
		p = config.GetProvider()
		if p.ErrorResponseMode() != config.ErrorResponseModeChatReply || p.TakeoverModeSettings().ErrorResponseMode != config.ErrorResponseModeStandard {
			t.Fatalf("二次持久化结果异常: normal=%q takeover=%q", p.ErrorResponseMode(), p.TakeoverModeSettings().ErrorResponseMode)
		}
	})

	t.Run("GET 返回已配置的非默认 error_response_mode 与 takeover_mode.error_response_mode", func(t *testing.T) {
		fx2 := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"results":[{"data":{}}]}]`))
		}, func(cfg *config.AppConfig) {
			cfg.AdminPassword = "test-admin-pw"
			cfg.ErrorResponseMode = config.ErrorResponseModeAuthChatReply
			cfg.TakeoverMode.ErrorResponseMode = config.ErrorResponseModeChatReply
		})
		cookie2 := adminLogin(t, fx2.server.URL)
		body := adminGetSettingsRaw(t, fx2.server.URL, cookie2)
		settings := body["settings"].(map[string]any)
		if settings["error_response_mode"] != config.ErrorResponseModeAuthChatReply {
			t.Fatalf("GET settings.error_response_mode=%v, want %q", settings["error_response_mode"], config.ErrorResponseModeAuthChatReply)
		}
		tmView := settings["takeover_mode"].(map[string]any)
		if tmView["error_response_mode"] != config.ErrorResponseModeChatReply {
			t.Fatalf("GET settings.takeover_mode.error_response_mode=%v, want %q", tmView["error_response_mode"], config.ErrorResponseModeChatReply)
		}
	})
}

type stubRetentionLogger struct {
	cleared       int
	retentionDays int
}

func (s *stubRetentionLogger) Clear() error {
	s.cleared++
	return nil
}

func (s *stubRetentionLogger) SetRetentionDays(days int) {
	s.retentionDays = days
}

func TestAdminSettings_TimezoneLoggingAndDiagnosticHotReload(t *testing.T) {
	t.Cleanup(func() {
		_, _, _ = tz.Set(tz.DefaultTimezone)
		stats.SetHTTPLogIncludeProbe(false)
		stats.SetHTTPLogRedactSensitive(true)
		stats.SetFailureDiagnosticMaxKB(config.DefaultFailureDiagnosticMaxKB)
	})

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	stubLog := &stubRetentionLogger{}
	app := NewServer(ServerDeps{
		VC:   fx.vc,
		Cfg:  config.GetProvider(),
		Keys: fx.keys,
		Log:  stubLog,
	})
	ts := httptest.NewServer(app.pipelineTestHandler())
	defer ts.Close()
	cookie := adminLogin(t, ts.URL)

	// 1. 默认值检查（GET /settings 与 GET /check-auth）
	body := adminGetSettingsRaw(t, ts.URL, cookie)
	settings := body["settings"].(map[string]any)
	if settings["timezone"] != config.DefaultTimezone ||
		settings["timezone_label"] != "UTC+8" ||
		settings["runtime_log_retention_days"] != float64(config.DefaultRuntimeLogRetentionDays) ||
		settings["http_log_include_probe"] != false ||
		settings["http_log_redact_sensitive"] != true ||
		settings["failure_diagnostic_max_kb"] != float64(config.DefaultFailureDiagnosticMaxKB) {
		t.Fatalf("new settings defaults mismatch: %+v", settings)
	}

	caReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/admin/check-auth", nil)
	caReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
	caResp, err := http.DefaultClient.Do(caReq)
	if err != nil {
		t.Fatal(err)
	}
	var caBody map[string]any
	_ = json.NewDecoder(caResp.Body).Decode(&caBody)
	caResp.Body.Close()
	if caBody["timezone"] != config.DefaultTimezone || caBody["timezone_label"] != "UTC+8" {
		t.Fatalf("check-auth default timezone mismatch: %+v", caBody)
	}

	// 2. 非法参数全部返回 400
	for _, bad := range []map[string]any{
		{"timezone": "Invalid/Not_A_Zone"},
		{"timezone": "Local"},
		{"timezone": "UTC+8"},
		{"timezone": 123},
		{"runtime_log_retention_days": 0},
		{"runtime_log_retention_days": -3},
		{"runtime_log_retention_days": 366},
		{"runtime_log_retention_days": 7.5},
		{"failure_diagnostic_max_kb": -1},
		{"failure_diagnostic_max_kb": 1},
		{"failure_diagnostic_max_kb": 15},
		{"failure_diagnostic_max_kb": 1025},
		{"failure_diagnostic_max_kb": 64.5},
		{"http_log_include_probe": "true"},
		{"http_log_redact_sensitive": "false"},
	} {
		resp := adminRequest(t, ts.URL, "/settings", cookie, map[string]any{"settings": bad})
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid payload %v accepted: status=%d, want 400", bad, resp.StatusCode)
		}
	}

	// 3. 合法更新并立即热生效
	putResp := adminRequest(t, ts.URL, "/settings", cookie, map[string]any{
		"settings": map[string]any{
			"timezone":                   "Asia/Tokyo",
			"runtime_log_retention_days": 14,
			"http_log_include_probe":     true,
			"http_log_redact_sensitive":  false,
			"failure_diagnostic_max_kb":  128,
		},
	})
	var putBody map[string]any
	_ = json.NewDecoder(putResp.Body).Decode(&putBody)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK || putBody["timezone"] != "Asia/Tokyo" || putBody["timezone_label"] != "UTC+9" {
		t.Fatalf("PUT new settings failed: status=%d body=%+v", putResp.StatusCode, putBody)
	}
	if tz.Name() != "Asia/Tokyo" || tz.OffsetLabel(tz.Now()) != "UTC+9" {
		t.Fatalf("tz not hot-updated: name=%q label=%q", tz.Name(), tz.OffsetLabel(tz.Now()))
	}
	if stubLog.retentionDays != 14 {
		t.Fatalf("logger SetRetentionDays=%d, want 14", stubLog.retentionDays)
	}
	if !stats.HTTPLogIncludeProbe() || stats.HTTPLogRedactSensitive() || stats.FailureDiagnosticMaxKB() != 128 {
		t.Fatalf("stats hot settings mismatch: probe=%v redact=%v maxKB=%d",
			stats.HTTPLogIncludeProbe(), stats.HTTPLogRedactSensitive(), stats.FailureDiagnosticMaxKB())
	}

	// 4. 半小时时区 + 显式 0（不限制）诊断体积上限
	putResp2 := adminRequest(t, ts.URL, "/settings", cookie, map[string]any{
		"settings": map[string]any{
			"timezone":                  "Asia/Kolkata",
			"failure_diagnostic_max_kb": 0,
		},
	})
	putResp2.Body.Close()
	if putResp2.StatusCode != http.StatusOK {
		t.Fatalf("PUT Kolkata + 0 max_kb failed: status=%d", putResp2.StatusCode)
	}
	if stats.FailureDiagnosticMaxKB() != 0 {
		t.Fatalf("FailureDiagnosticMaxKB=%d, want 0", stats.FailureDiagnosticMaxKB())
	}
	body2 := adminGetSettingsRaw(t, ts.URL, cookie)
	settings2 := body2["settings"].(map[string]any)
	if settings2["timezone"] != "Asia/Kolkata" || settings2["timezone_label"] != "UTC+5:30" || settings2["failure_diagnostic_max_kb"] != float64(0) {
		t.Fatalf("GET after second PUT mismatch: %+v", settings2)
	}
}

func TestAdminLogFallbackUsesDailyTimezoneFile(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	if _, _, err := tz.Set("Pacific/Honolulu"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	logDir := filepath.Join(root, "logs")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	todayFile := filepath.Join(logDir, "gpp-"+tz.Now().Format("2006-01-02")+".log")
	if err := os.WriteFile(todayFile, []byte("line-1\nline-2-honolulu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.DefaultConfig()
	raw, _ := json.Marshal(cfg)
	_ = os.WriteFile(cfgPath, raw, 0o600)
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	adm := &AdminHandler{handler: handler{cfg: config.GetProvider()}}
	if got := adm.logFilePath(); got != todayFile {
		t.Fatalf("logFilePath=%q, want %q", got, todayFile)
	}
	w := httptest.NewRecorder()
	adm.adminGetLog(w, httptest.NewRequest(http.MethodGet, "/api/admin/log", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "line-2-honolulu") {
		t.Fatalf("adminGetLog fallback failed: status=%d body=%s", w.Code, w.Body.String())
	}
	wClr := httptest.NewRecorder()
	adm.adminClearLog(wClr, httptest.NewRequest(http.MethodPost, "/api/admin/log/reset", nil))
	if wClr.Code != http.StatusOK {
		t.Fatalf("adminClearLog fallback failed: status=%d", wClr.Code)
	}
	after, _ := os.ReadFile(todayFile)
	if len(after) != 0 {
		t.Fatalf("expected truncated daily log file, got %q", string(after))
	}
}

func TestAdminStatsUsesConfiguredTimezone(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	loc, _, err := tz.Set("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}

	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := tz.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	// 一条落在今日零点前 10 分钟（昨天），一条落在今日零点后 10 秒（今天）
	if err := store.Insert(db.UsageRecord{
		TS: todayStart.Add(-10 * time.Minute).Unix(), ReqID: "stat-yest", Model: "gemini-4-argon",
		Success: true, StatusCode: 200, TotalTokens: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Insert(db.UsageRecord{
		TS: todayStart.Add(10 * time.Second).Unix(), ReqID: "stat-today", Model: "gemini-4-argon",
		Success: true, StatusCode: 200, TotalTokens: 25,
	}); err != nil {
		t.Fatal(err)
	}

	adm := &AdminHandler{handler: handler{
		cfg:  config.StaticProvider(config.DefaultConfig()),
		deps: ServerDeps{Stats: store},
	}}

	w := httptest.NewRecorder()
	adm.adminGetStats(w, httptest.NewRequest(http.MethodGet, "/api/admin/stats?days=7", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("adminGetStats status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Today   db.UsageSummary `json:"today"`
		History []db.UsagePoint `json:"history"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Today.Requests != 1 || resp.Today.TotalTokens != 25 {
		t.Fatalf("today summary did not follow Asia/Kolkata midnight: %+v", resp.Today)
	}
	wantYestBucket := todayStart.AddDate(0, 0, -1).Unix()
	wantTodayBucket := todayStart.Unix()
	if len(resp.History) != 2 || resp.History[0].Ts != wantYestBucket || resp.History[1].Ts != wantTodayBucket {
		t.Fatalf("daily history buckets mismatch: got=%+v want=[%d, %d]", resp.History, wantYestBucket, wantTodayBucket)
	}

	// 验证 /stats/history?bucket=day 与 ?bucket=hour
	wHist := httptest.NewRecorder()
	adm.adminGetStatsHistory(wHist, httptest.NewRequest(http.MethodGet, "/api/admin/stats/history?days=7&bucket=day", nil))
	if wHist.Code != http.StatusOK {
		t.Fatalf("adminGetStatsHistory status=%d", wHist.Code)
	}
	var histResp struct {
		Series []db.UsagePoint `json:"series"`
	}
	if err := json.Unmarshal(wHist.Body.Bytes(), &histResp); err != nil {
		t.Fatal(err)
	}
	if len(histResp.Series) != 2 || histResp.Series[0].Ts != wantYestBucket || histResp.Series[1].Ts != wantTodayBucket {
		t.Fatalf("stats history daily buckets mismatch: %+v", histResp.Series)
	}
}
