package config

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestIPv6Policy_Defaults 验证 IPv6 出口策略三个字段的默认值为关闭/空。
func TestIPv6Policy_Defaults(t *testing.T) {
	cfg := StaticProvider(DefaultConfig())
	if cfg.ForceNodeIPv6() {
		t.Error("ForceNodeIPv6() 默认应为 false")
	}
	if cfg.HostIPv6Interface() != "" {
		t.Errorf("HostIPv6Interface() 默认应为空, got %q", cfg.HostIPv6Interface())
	}
	if cfg.HostIPv6Address() != "" {
		t.Errorf("HostIPv6Address() 默认应为空, got %q", cfg.HostIPv6Address())
	}
}

// TestExampleConfigMatchesDefaults 锁定 config.example.json 与 DefaultConfig() 的关键键一致，
// 完全包含新默认值、不含废弃键与任何敏感凭据，并校验空 AppConfig{} 的通用背景常量回退。
func TestExampleConfigMatchesDefaults(t *testing.T) {
	const rel = "../../../config/config.example.json"
	data, err := os.ReadFile(rel)
	if err != nil {
		t.Skipf("找不到 %s（工作目录=%s）", rel, os.Getenv("PWD"))
	}
	rawText := string(data)
	for _, forbidden := range []string{
		PublicServicePrivPrefix,
		PublicServicePubPrefix,
		"AIza",
		"AQ.",
		"sk-",
		"admin_path",
		"default_server_url",
		"usd_to_cny",
		"exchange_rate_date",
		"exchange_rate_updated_at",
		"exchange_rate_source",
	} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("config.example.json 不应包含敏感或动态字段 %q", forbidden)
		}
	}

	var example map[string]any
	if err := json.Unmarshal(data, &example); err != nil {
		t.Fatalf("config.example.json 解析失败: %v", err)
	}
	if pw, _ := example["admin_password"].(string); pw != "" {
		t.Fatalf("config.example.json admin_password 必须为空串, got %q", pw)
	}

	def := DefaultConfig()
	if def.AdminPassword != "" || def.AdminPath != "" || def.PublicService.DefaultServerURL != "" {
		t.Fatalf("DefaultConfig 不应包含密码、后台路径或默认服务地址: pw=%q path=%q url=%q",
			def.AdminPassword, def.AdminPath, def.PublicService.DefaultServerURL)
	}
	if def.USDToCNY != nil || def.ExchangeRateDate != "" || def.ExchangeRateUpdatedAt != 0 || def.ExchangeRateSource != "" {
		t.Fatalf("DefaultConfig 不应预设静态汇率快照: %+v", def)
	}

	var decodedExample AppConfig
	if err := json.Unmarshal(data, &decodedExample); err != nil {
		t.Fatalf("config.example.json 解码到 AppConfig 失败: %v", err)
	}
	if decodedExample.PublicService.PrivateKey != "" {
		t.Fatalf("config.example.json 中 public_service.private_key 必须留空, got %q", decodedExample.PublicService.PrivateKey)
	}

	// 对齐动态生成的 PrivateKey 后，验证 DefaultConfig() 与解码后的 config.example.json 完全一致。
	expectedFromExample := def
	expectedFromExample.PublicService.PrivateKey = ""
	if !reflect.DeepEqual(decodedExample, expectedFromExample) {
		t.Fatalf("decoded config.example.json 与 DefaultConfig() 不一致:\ngot:  %+v\nwant: %+v", decodedExample, expectedFromExample)
	}

	// 验证双层外观常量：DefaultConfig() 显式使用线上精调配置，
	// 而空 AppConfig{} 走 getter 时返回中性基准默认常量（偏移 0%、焦点 50%、缩放 100%、cover、mobile_bg_custom=false）。
	pDef := StaticProvider(def)
	if pDef.ExpressSettings().PrivatePath != "temp" {
		t.Fatalf("DefaultConfig 独立访问路径默认名称应为 temp, got %q", pDef.ExpressSettings().PrivatePath)
	}
	if pDef.BgZoom() != 200 || pDef.BgOffsetX() != 9 || pDef.BgOffsetY() != 8 || pDef.BgSize() != "contain" ||
		pDef.BgFocusX() != 50 || pDef.BgFocusY() != 50 || pDef.BgPositionX() != "center" || pDef.BgPosition() != "center" {
		t.Fatalf("DefaultConfig 桌面背景参数不匹配: zoom=%d x=%g y=%g size=%q focus=(%g,%g) pos=(%q,%q)",
			pDef.BgZoom(), pDef.BgOffsetX(), pDef.BgOffsetY(), pDef.BgSize(),
			pDef.BgFocusX(), pDef.BgFocusY(), pDef.BgPositionX(), pDef.BgPosition())
	}
	if !pDef.MobileBgCustom() || pDef.MobileBgSize() != "cover" ||
		pDef.MobileBgFocusX() != 43.8 || pDef.MobileBgFocusY() != 44 ||
		pDef.MobileBgZoom() != 167 || pDef.MobileBgOffsetX() != 0 || pDef.MobileBgOffsetY() != 0 {
		t.Fatalf("DefaultConfig 窄屏背景参数不匹配: custom=%v size=%q focus=(%g,%g) zoom=%d offset=(%g,%g)",
			pDef.MobileBgCustom(), pDef.MobileBgSize(), pDef.MobileBgFocusX(), pDef.MobileBgFocusY(),
			pDef.MobileBgZoom(), pDef.MobileBgOffsetX(), pDef.MobileBgOffsetY())
	}
	if pDef.VeilOpacity() != 60 || pDef.CardOpacity() != 67 || pDef.GlassBlur() != 0 || pDef.CardRadius() != 16 {
		t.Fatalf("DefaultConfig 玻璃卡片样式不匹配: veil=%d card=%d blur=%d radius=%d",
			pDef.VeilOpacity(), pDef.CardOpacity(), pDef.GlassBlur(), pDef.CardRadius())
	}
	if pDef.BackgroundImage() != "url('background.jpg')" || pDef.FontSize() != "14px" ||
		pDef.FontColorType() != "adaptive" || pDef.FontColor() != "#F0BD5C" || len(pDef.CustomBgPresets()) != 0 {
		t.Fatalf("DefaultConfig 主题字体配置不匹配: bg=%q size=%q type=%q color=%q",
			pDef.BackgroundImage(), pDef.FontSize(), pDef.FontColorType(), pDef.FontColor())
	}

	pEmpty := StaticProvider(AppConfig{})
	if DefaultBgZoom != 100 || DefaultBgOffsetX != 0 || DefaultBgOffsetY != 0 || DefaultBgSize != "cover" ||
		DefaultBgFocusX != 50 || DefaultBgFocusY != 50 ||
		DefaultMobileBgCustom != false || DefaultMobileBgSize != "cover" ||
		DefaultMobileBgFocusX != 50 || DefaultMobileBgFocusY != 50 ||
		DefaultMobileBgZoom != 100 || DefaultMobileBgOffsetX != 0 || DefaultMobileBgOffsetY != 0 {
		t.Fatalf("中性基准常量被意外修改: zoom=%d offset=(%v,%v) focus=(%v,%v) size=%q mobile=(%v,%q,%v,%v,%d,%v,%v)",
			DefaultBgZoom, DefaultBgOffsetX, DefaultBgOffsetY, DefaultBgFocusX, DefaultBgFocusY, DefaultBgSize,
			DefaultMobileBgCustom, DefaultMobileBgSize, DefaultMobileBgFocusX, DefaultMobileBgFocusY,
			DefaultMobileBgZoom, DefaultMobileBgOffsetX, DefaultMobileBgOffsetY)
	}
	if pEmpty.BgZoom() != 100 || pEmpty.BgOffsetX() != 0 || pEmpty.BgOffsetY() != 0 || pEmpty.BgSize() != "cover" ||
		pEmpty.BgFocusX() != 50 || pEmpty.BgFocusY() != 50 ||
		pEmpty.MobileBgCustom() != false || pEmpty.MobileBgSize() != "cover" ||
		pEmpty.MobileBgFocusX() != 50 || pEmpty.MobileBgFocusY() != 50 ||
		pEmpty.MobileBgZoom() != 100 || pEmpty.MobileBgOffsetX() != 0 || pEmpty.MobileBgOffsetY() != 0 {
		t.Fatalf("空 AppConfig{} getter 未回退中性基准常量: zoom=%d offset=(%g,%g) focus=(%g,%g) size=%q mobile=(%v,%q,%g,%g,%d,%g,%g)",
			pEmpty.BgZoom(), pEmpty.BgOffsetX(), pEmpty.BgOffsetY(), pEmpty.BgFocusX(), pEmpty.BgFocusY(), pEmpty.BgSize(),
			pEmpty.MobileBgCustom(), pEmpty.MobileBgSize(), pEmpty.MobileBgFocusX(), pEmpty.MobileBgFocusY(),
			pEmpty.MobileBgZoom(), pEmpty.MobileBgOffsetX(), pEmpty.MobileBgOffsetY())
	}
	if pEmpty.VeilOpacity() != 67 || pEmpty.CardOpacity() != 67 || pEmpty.GlassBlur() != 0 || pEmpty.CardRadius() != 16 {
		t.Fatalf("空 AppConfig{} 样式常量回退不匹配: veil=%d card=%d blur=%d radius=%d",
			pEmpty.VeilOpacity(), pEmpty.CardOpacity(), pEmpty.GlassBlur(), pEmpty.CardRadius())
	}

	// 验证关键业务字段与 5 款预置模型计价
	if !def.SubscriptionAutoRefresh || def.SubscriptionDailyTime != "16:30" ||
		!slices.Equal(def.SubscriptionDailyTimes, []string{"16:30"}) ||
		def.SubscriptionEnableAndTest == nil || !*def.SubscriptionEnableAndTest ||
		def.ProbeDeleteThreshold != 3 || def.ProbeDeleteMode != "consecutive" {
		t.Fatalf("订阅与测速默认值不匹配: %+v", def.SubscriptionSettings())
	}
	if pDef.BatchTestSettings() != (BatchTestSettings{Concurrency: 16, ConnectTimeoutSeconds: 5, TimeoutSeconds: 15}) {
		t.Fatalf("批量测速默认值不匹配: %+v", pDef.BatchTestSettings())
	}
	if !pDef.PersonalGatewayEnabled() || pDef.PersonalSendPriorityHeaders() ||
		pDef.PersonalProjectRotation() != ProjectRotationSequential ||
		pDef.ExpressRaceSettings().Mode != "direct" || len(pDef.ExpressRaceSettings().Accounts) != 0 {
		t.Fatalf("个人网关默认值不匹配: enabled=%v prio=%v rot=%s race=%+v",
			pDef.PersonalGatewayEnabled(), pDef.PersonalSendPriorityHeaders(),
			pDef.PersonalProjectRotation(), pDef.ExpressRaceSettings())
	}
	if !pDef.ForceMaxOutputTokens() || pDef.MaxSpillMB() != 1024 || pDef.MaxRequestMB() != 128 ||
		pDef.WinnerTimeoutSeconds() != 0 || pDef.RequestTotalTimeoutSeconds() != 0 ||
		pDef.StreamHeartbeatSeconds() != 5 || pDef.MaxConcurrent() != 64 ||
		pDef.DefaultImageSize() != "4K" || pDef.DefaultThinkingLevel() != "中" || pDef.DefaultResponseModalities() != "图文" ||
		pDef.HealthDisableThreshold() != 3 || pDef.HistoryRetentionDays() != 90 ||
		pDef.HTTPLogEnabled() || pDef.HTTPLogRetentionDays() != 30 || pDef.HTTPLogBodyCapKB() != 64 ||
		pDef.FailureDiagnosticRetentionDays() != 3 || pDef.DebugMode() || pDef.AdminAPILogEnabled() ||
		!PublicLobbyNoticeEnabled(pDef) || PublicPauseWhenUnfocused(pDef) || !Exchange(pDef).AutoUpdate {
		t.Fatalf("核心运行参数默认值不匹配: %+v", def)
	}
	ex := pDef.ExpressSettings()
	if !ex.Enabled || ex.Location != "global" || !slices.Equal(ex.Locations, []string{"global"}) ||
		ex.HeaderMode() != ExpressHeadersForward || ex.RetryIntervalSeconds != 3 || ex.SwitchAfter429 != 3 ||
		ex.AttemptWaitTimeoutSeconds != 600 || ex.StreamIdleTimeoutSeconds != 600 ||
		ex.ResponseIdleTimeoutSeconds != 1200 || ex.ExitCooldownSecs() != 60 {
		t.Fatalf("Express 默认值不匹配: %+v", ex)
	}

	wantPrices := DefaultModelPrices()
	gotPrices := ModelPrices(pDef)
	if !reflect.DeepEqual(gotPrices, wantPrices) {
		t.Fatalf("ModelPrices 与 DefaultModelPrices() 不一致: got=%d want=%d", len(gotPrices), len(wantPrices))
	}
	if DefaultMaxDurationMode != MaxDurationModeStandard || MaxDurationModeStandard != "standard" ||
		MaxDurationModeChatReplyIfOutput != "chat_reply_if_output" || MaxDurationModeChatReply != "chat_reply" {
		t.Fatalf("MaxDurationMode 常量定义异常: std=%q if_out=%q chat=%q def=%q",
			MaxDurationModeStandard, MaxDurationModeChatReplyIfOutput, MaxDurationModeChatReply, DefaultMaxDurationMode)
	}
	if StaticProvider(AppConfig{}).MaxDurationMode() != MaxDurationModeStandard {
		t.Fatalf("空 AppConfig{} MaxDurationMode()=%q, want %q", StaticProvider(AppConfig{}).MaxDurationMode(), MaxDurationModeStandard)
	}
	if pDef.NonStreamMode() != DefaultNonStreamMode ||
		pDef.UnsupportedThinkingPolicy() != DefaultUnsupportedThinkingPolicy ||
		pDef.MixedToolsPolicy() != DefaultMixedToolsPolicy ||
		pDef.AntiTruncateOtherToolsPolicy() != DefaultAntiTruncateOtherToolsMode ||
		pDef.InjectStreamToolArgs() != DefaultInjectStreamToolArgs ||
		pDef.KeywordBlockEnabled() || pDef.KeywordBlockRules() != "" ||
		pDef.KeywordBlockMode() != DefaultInterceptMode || pDef.KeywordBlockMessage() != "" ||
		pDef.MaxInputTokens() != 0 || pDef.MaxInputChars() != 0 ||
		pDef.MaxInputMode() != DefaultInterceptMode || pDef.MaxInputMessage() != "" ||
		pDef.MaxDurationSeconds() != 0 || pDef.MaxDurationMode() != MaxDurationModeStandard || pDef.MaxDurationNotice() != "" {
		t.Fatalf("新增常规请求策略默认值不匹配: non_stream=%q thinking=%q mixed=%q other=%q inject=%v kw=(%v,%q,%q,%q) maxIn=(%d,%d,%q,%q) maxDur=(%d,%q,%q)",
			pDef.NonStreamMode(), pDef.UnsupportedThinkingPolicy(), pDef.MixedToolsPolicy(),
			pDef.AntiTruncateOtherToolsPolicy(), pDef.InjectStreamToolArgs(),
			pDef.KeywordBlockEnabled(), pDef.KeywordBlockRules(), pDef.KeywordBlockMode(), pDef.KeywordBlockMessage(),
			pDef.MaxInputTokens(), pDef.MaxInputChars(), pDef.MaxInputMode(), pDef.MaxInputMessage(),
			pDef.MaxDurationSeconds(), pDef.MaxDurationMode(), pDef.MaxDurationNotice())
	}
	if !reflect.DeepEqual(pDef.TakeoverModeSettings(), DefaultTakeoverModeSettings()) {
		t.Fatalf("TakeoverMode 默认值不匹配: got=%+v", pDef.TakeoverModeSettings())
	}

	layout := PublicTableLayout(pDef)
	wantWidths := map[string]int{
		"elapsed_ms":    80,
		"express_group": 100,
		"first_ms":      80,
		"node_name":     120,
		"started_at":    100,
		"username":      100,
	}
	if layout.PageWidth != 1400 || layout.RowHeight != 0 || layout.HeaderHeight != 60 ||
		layout.FontSize != 13 || layout.SmallFontSize != 11 || layout.HeaderFontSize != 13 ||
		layout.CellPadding != 13 || layout.OverflowMode != "wrap3" || !maps.Equal(layout.ActiveWidths, wantWidths) {
		t.Fatalf("PublicTableLayout 默认值不匹配: %+v", layout)
	}

	cases := []struct {
		key  string
		want any
	}{
		{"max_request_mb", float64(def.MaxRequestMB)},
		{"winner_timeout_seconds", float64(def.WinnerTimeoutSeconds)},
		{"stream_heartbeat_seconds", float64(def.StreamHeartbeatSeconds)},
		{"max_concurrent", float64(def.MaxConcurrent)},
		{"personal_gateway_enabled", true},
		{"personal_send_priority_headers", false},
		{"personal_project_rotation", DefaultProjectRotation},
		{"veil_opacity", float64(60)},
		{"card_opacity", float64(DefaultCardOpacity)},
		{"glass_blur", float64(DefaultGlassBlur)},
		{"card_radius", float64(DefaultCardRadius)},
		{"bg_zoom", float64(200)},
		{"bg_offset_x", float64(9)},
		{"bg_offset_y", float64(8)},
		{"bg_size", "contain"},
		{"bg_position_x", DefaultBgPositionX},
		{"bg_position", DefaultBgPosition},
		{"bg_focus_x", float64(50)},
		{"bg_focus_y", float64(50)},
		{"mobile_bg_custom", true},
		{"mobile_bg_size", "cover"},
		{"mobile_bg_focus_x", float64(43.8)},
		{"mobile_bg_focus_y", float64(44)},
		{"mobile_bg_zoom", float64(167)},
		{"mobile_bg_offset_x", float64(0)},
		{"mobile_bg_offset_y", float64(0)},
		{"browser_fingerprint_preset", def.BrowserFingerprintPreset},
		{"non_stream_mode", DefaultNonStreamMode},
		{"unsupported_thinking_policy", DefaultUnsupportedThinkingPolicy},
		{"mixed_tools_policy", DefaultMixedToolsPolicy},
		{"anti_truncate_other_tools_policy", DefaultAntiTruncateOtherToolsMode},
		{"inject_stream_tool_args", DefaultInjectStreamToolArgs},
		{"keyword_block_enabled", false},
		{"keyword_block_rules", ""},
		{"keyword_block_mode", DefaultInterceptMode},
		{"keyword_block_message", ""},
		{"max_input_tokens", float64(0)},
		{"max_input_chars", float64(0)},
		{"max_input_mode", DefaultInterceptMode},
		{"max_input_message", ""},
		{"max_duration_seconds", float64(0)},
		{"max_duration_mode", "standard"},
		{"max_duration_notice", ""},
	}
	for _, c := range cases {
		got, ok := example[c.key]
		if !ok {
			t.Errorf("example 缺少键 %q", c.key)
			continue
		}
		if got != c.want {
			t.Errorf("example %s=%v, want %v", c.key, got, c.want)
		}
	}
	for _, retired := range retiredTopLevelConfigKeys {
		if _, exists := example[retired]; exists {
			t.Errorf("example 不应包含废弃键 %q", retired)
		}
	}
	if tmMap, ok := example["takeover_mode"].(map[string]any); ok {
		if got := tmMap["max_duration_mode"]; got != "standard" {
			t.Errorf("example.takeover_mode.max_duration_mode=%v, want standard", got)
		}
	}
	if exMap, ok := example["express"].(map[string]any); ok {
		if got, has := exMap["exit_cooldown_seconds"]; !has || got != float64(DefaultExpressExitCooldownSeconds) {
			t.Errorf("example.express.exit_cooldown_seconds=%v, want %d", got, DefaultExpressExitCooldownSeconds)
		}
		for _, retired := range retiredExpressConfigKeys {
			if _, exists := exMap[retired]; exists {
				t.Errorf("example.express 不应包含废弃键 %q", retired)
			}
		}
	}
	if psMap, ok := example["public_service"].(map[string]any); ok {
		if got := psMap["project_rotation"]; got != DefaultProjectRotation {
			t.Errorf("example.public_service.project_rotation=%v, want %q", got, DefaultProjectRotation)
		}
		if got := psMap["mode"]; got != "direct" {
			t.Errorf("example.public_service.mode=%v, want direct", got)
		}
		if got := psMap["root_redirect_to_status"]; got != true {
			t.Errorf("example.public_service.root_redirect_to_status=%v, want true", got)
		}
	}
}

func TestForceMaxOutputTokens_DefaultsAndLegacyFallback(t *testing.T) {
	if !DefaultConfig().ForceMaxOutputTokens {
		t.Fatal("ForceMaxOutputTokens 默认应为 true")
	}

	t.Run("legacy drop_max_tokens=true inherited as ForceMaxOutputTokens=true", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		t.Setenv("GPP_CONFIG", path)
		if err := os.WriteFile(path, []byte(`{"drop_max_tokens":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		InvalidateCache()
		defer InvalidateCache()

		if !Load().ForceMaxOutputTokens {
			t.Fatal("expected ForceMaxOutputTokens=true when legacy drop_max_tokens=true")
		}
	})

	t.Run("explicit force_max_output_tokens=false takes precedence over legacy drop_max_tokens=true", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		t.Setenv("GPP_CONFIG", path)
		if err := os.WriteFile(path, []byte(`{"drop_max_tokens":true,"force_max_output_tokens":false}`), 0o644); err != nil {
			t.Fatal(err)
		}
		InvalidateCache()
		defer InvalidateCache()

		if Load().ForceMaxOutputTokens {
			t.Fatal("expected explicit force_max_output_tokens=false to win over legacy drop_max_tokens=true")
		}
	})
}

func TestStreamHeartbeatAndAppearanceMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	legacy := `{
		"openai_sse_heartbeat_seconds": 12,
		"veil_opacity": 99,
		"card_opacity": 3,
		"glass_blur": 88,
		"max_n": 8,
		"trailing_model_fix_enabled": true,
		"health_selfheal_enabled": true,
		"express_race_enabled": true,
		"express_race_carbon_attempt_wait_timeout_seconds": 300,
		"express": {
			"enabled": true,
			"api_key": "legacy-secret",
			"models": ["gemini-2.5-pro"],
			"adjust_upstream_headers": false
		}
	}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	p := GetProvider()
	if got := p.StreamHeartbeatSeconds(); got != 12 {
		t.Fatalf("StreamHeartbeatSeconds=%d, want 12 (migrated from openai_sse_heartbeat_seconds)", got)
	}
	if p.VeilOpacity() != 90 || p.CardOpacity() != 10 || p.GlassBlur() != 40 {
		t.Fatalf("appearance clamping failed: veil=%d card=%d blur=%d", p.VeilOpacity(), p.CardOpacity(), p.GlassBlur())
	}
	if p.ExpressSettings().HeaderMode() != ExpressHeadersNone {
		t.Fatalf("legacy adjust_upstream_headers=false should map to none, got %s", p.ExpressSettings().HeaderMode())
	}

	// 保存设置时应清理磁盘上的废弃键。
	if err := WriteSettings(map[string]any{"stream_heartbeat_seconds": 5}); err != nil {
		t.Fatal(err)
	}
	diskData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var diskMap map[string]any
	if err := json.Unmarshal(diskData, &diskMap); err != nil {
		t.Fatal(err)
	}
	for _, k := range retiredTopLevelConfigKeys {
		if _, exists := diskMap[k]; exists {
			t.Errorf("retired top-level key %q was not deleted on save", k)
		}
	}
	exMap, _ := diskMap["express"].(map[string]any)
	for _, k := range retiredExpressConfigKeys {
		if _, exists := exMap[k]; exists {
			t.Errorf("retired express key %q was not deleted on save", k)
		}
	}
}

func TestDualAxisBgPositionAndExitCooldownNormalize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	// 1. 非标准 bg_position 归一为垂直 "center"，未设 exit_cooldown_seconds 默认 60s。
	if err := os.WriteFile(path, []byte(`{"bg_position":"left top","express":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	p := GetProvider()
	if p.BgPositionX() != "center" || p.BgPosition() != "center" {
		t.Fatalf("legacy bg_position fallback failed: x=%q y=%q", p.BgPositionX(), p.BgPosition())
	}
	if got := p.ExpressSettings().ExitCooldownSecs(); got != 60 {
		t.Fatalf("default ExitCooldownSecs=%d, want 60", got)
	}

	// 2. 显式设置 bg_position_x="right"、bg_position="bottom"、exit_cooldown_seconds=0（不冷却保留 0）。
	if err := os.WriteFile(path, []byte(`{"bg_position_x":" RIGHT ","bg_position":" bottom ","express":{"enabled":true,"exit_cooldown_seconds":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if p.BgPositionX() != "right" || p.BgPosition() != "bottom" {
		t.Fatalf("explicit dual-axis bg_position failed: x=%q y=%q", p.BgPositionX(), p.BgPosition())
	}
	if got := p.ExpressSettings().ExitCooldownSecs(); got != 0 || p.ExpressSettings().ExitCooldownDuration() != 0 {
		t.Fatalf("explicit zero ExitCooldownSecs=%d duration=%v, want 0", got, p.ExpressSettings().ExitCooldownDuration())
	}

	// 3. 负数 exit_cooldown_seconds 归一为默认 60s，零值 ExpressSettings.HeaderMode() 安全回退 deepseek。
	neg := NormalizeExpressSettings(ExpressSettings{ExitCooldownSeconds: IntPtr(-5)})
	if neg.ExitCooldownSecs() != 60 {
		t.Fatalf("negative ExitCooldownSecs=%d, want 60", neg.ExitCooldownSecs())
	}
	if (ExpressSettings{}).HeaderMode() != ExpressHeadersDeepSeek {
		t.Fatalf("zero ExpressSettings.HeaderMode()=%q, want %q", (ExpressSettings{}).HeaderMode(), ExpressHeadersDeepSeek)
	}
}

func TestV4ConfigDefaultsAndNormalization(t *testing.T) {
	def := DefaultConfig()
	if def.MaxRequestMB != 128 {
		t.Fatalf("DefaultConfig().MaxRequestMB=%d, want 128", def.MaxRequestMB)
	}
	pDef := StaticProvider(def)
	if pDef.PersonalProjectRotation() != ProjectRotationSequential ||
		pDef.PublicService().ProjectRotation != ProjectRotationSequential {
		t.Fatalf("default rotation mismatch: personal=%q public=%q", pDef.PersonalProjectRotation(), pDef.PublicService().ProjectRotation)
	}
	if pDef.BgZoom() != 200 || pDef.BgOffsetX() != 9 || pDef.BgOffsetY() != 8 || pDef.BgSize() != "contain" ||
		pDef.BgFocusX() != 50 || pDef.BgFocusY() != 50 || !pDef.MobileBgCustom() || pDef.MobileBgZoom() != 167 {
		t.Fatalf("default bg transform mismatch: zoom=%d x=%g y=%g size=%q focus=(%g,%g) mobCustom=%v mobZoom=%d",
			pDef.BgZoom(), pDef.BgOffsetX(), pDef.BgOffsetY(), pDef.BgSize(),
			pDef.BgFocusX(), pDef.BgFocusY(), pDef.MobileBgCustom(), pDef.MobileBgZoom())
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	raw := `{
		"max_request_mb": -10,
		"personal_project_rotation": " SEQUENTIAL ",
		"public_service": {"enabled": true, "project_rotation": " RANDOM "},
		"bg_zoom": 600,
		"bg_offset_x": -120.5,
		"bg_offset_y": 135.8,
		"bg_focus_x": 44.34,
		"bg_focus_y": 88.86,
		"mobile_bg_zoom": 520,
		"mobile_bg_offset_x": -44.36,
		"mobile_bg_offset_y": 12.24,
		"card_radius": 40,
		"subscription_daily_times": ["18:30", "04:00", "12:00", "04:00"]
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	p := GetProvider()
	if p.MaxRequestMB() != 128 {
		t.Fatalf("negative max_request_mb normalized to %d, want 128", p.MaxRequestMB())
	}
	if p.PersonalProjectRotation() != ProjectRotationSequential {
		t.Fatalf("PersonalProjectRotation=%q, want sequential", p.PersonalProjectRotation())
	}
	if p.PublicService().ProjectRotation != ProjectRotationRandom {
		t.Fatalf("PublicService().ProjectRotation=%q, want random", p.PublicService().ProjectRotation)
	}
	if p.BgZoom() != 500 || p.BgOffsetX() != -100 || p.BgOffsetY() != 100 ||
		p.BgFocusX() != 44.3 || p.BgFocusY() != 88.9 ||
		p.MobileBgZoom() != 500 || p.MobileBgOffsetX() != -44.4 || p.MobileBgOffsetY() != 12.2 ||
		p.CardRadius() != 32 {
		t.Fatalf("clamped bg transform mismatch: zoom=%d x=%g y=%g focus=(%g,%g) mobZoom=%d mobOffset=(%g,%g) radius=%d",
			p.BgZoom(), p.BgOffsetX(), p.BgOffsetY(), p.BgFocusX(), p.BgFocusY(),
			p.MobileBgZoom(), p.MobileBgOffsetX(), p.MobileBgOffsetY(), p.CardRadius())
	}
	sub := Subscription(p)
	wantTimes := []string{"04:00", "12:00", "18:30"}
	if !slices.Equal(sub.DailyTimes, wantTimes) || sub.DailyTime != "04:00" {
		t.Fatalf("subscription daily_times=%v daily_time=%q", sub.DailyTimes, sub.DailyTime)
	}

	// 验证空 daily_times 回退到 daily_time，非法轮询回退默认 sequential，且下界 bg_zoom=5 -> 10、card_radius=0 保留 0。
	rawFallback := `{
		"max_request_mb": 0,
		"personal_project_rotation": "invalid-mode",
		"public_service": {"enabled": false, "project_rotation": "bad"},
		"bg_zoom": 5,
		"mobile_bg_zoom": 10,
		"card_radius": 0,
		"subscription_daily_time": "09:15"
	}`
	if err := os.WriteFile(path, []byte(rawFallback), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if p.MaxRequestMB() != 128 || p.BgZoom() != 10 || p.MobileBgZoom() != 10 || p.CardRadius() != 0 ||
		p.PersonalProjectRotation() != ProjectRotationSequential ||
		p.PublicService().ProjectRotation != ProjectRotationSequential {
		t.Fatalf("fallback normalization failed: maxMB=%d zoom=%d mobZoom=%d radius=%d pRot=%s pubRot=%s",
			p.MaxRequestMB(), p.BgZoom(), p.MobileBgZoom(), p.CardRadius(), p.PersonalProjectRotation(), p.PublicService().ProjectRotation)
	}
	subFallback := Subscription(p)
	if !slices.Equal(subFallback.DailyTimes, []string{"09:15"}) || subFallback.DailyTime != "09:15" {
		t.Fatalf("single daily_time fallback failed: %+v", subFallback)
	}
	if got := NormalizeSubscriptionDailyTimes(nil, ""); !slices.Equal(got, []string{"16:30"}) {
		t.Fatalf("empty daily_times fallback=%v, want [16:30]", got)
	}
	if NormalizeProjectRotation("random_start") != ProjectRotationRandomStart ||
		NormalizeProjectRotation("") != ProjectRotationSequential {
		t.Fatalf("NormalizeProjectRotation mismatch")
	}
}

func TestTimezoneAndLogDiagnosticsConfigDefaultsAndCompat(t *testing.T) {
	// 1. DefaultConfig 与空 AppConfig{} Getter 均返回正确默认值。
	for _, p := range []ConfigProvider{StaticProvider(DefaultConfig()), StaticProvider(AppConfig{})} {
		if p.Timezone() != "Asia/Shanghai" {
			t.Fatalf("Timezone = %q, want Asia/Shanghai", p.Timezone())
		}
		if p.RuntimeLogRetentionDays() != 7 {
			t.Fatalf("RuntimeLogRetentionDays = %d, want 7", p.RuntimeLogRetentionDays())
		}
		if p.HTTPLogIncludeProbe() {
			t.Fatal("HTTPLogIncludeProbe default should be false")
		}
		if !p.HTTPLogRedactSensitive() {
			t.Fatal("HTTPLogRedactSensitive default should be true")
		}
		if p.FailureDiagnosticMaxKB() != 64 {
			t.Fatalf("FailureDiagnosticMaxKB = %d, want 64", p.FailureDiagnosticMaxKB())
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	// 2. 老 config.json 缺失这 5 个字段时向后兼容默认值。
	if err := os.WriteFile(path, []byte(`{"port_api":2156}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	p := GetProvider()
	if p.Timezone() != "Asia/Shanghai" || p.RuntimeLogRetentionDays() != 7 ||
		p.HTTPLogIncludeProbe() || !p.HTTPLogRedactSensitive() || p.FailureDiagnosticMaxKB() != 64 {
		t.Fatalf("legacy fallback mismatch: tz=%q ret=%d probe=%v redact=%v maxKB=%d",
			p.Timezone(), p.RuntimeLogRetentionDays(), p.HTTPLogIncludeProbe(),
			p.HTTPLogRedactSensitive(), p.FailureDiagnosticMaxKB())
	}

	// 3. 显式配置边界：0（不限制）、false、合法 IANA 时区、保留天数上限。
	if err := os.WriteFile(path, []byte(`{
		"timezone": " America/New_York ",
		"runtime_log_retention_days": 500,
		"http_log_include_probe": true,
		"http_log_redact_sensitive": false,
		"failure_diagnostic_max_kb": 0
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if p.Timezone() != "America/New_York" || p.RuntimeLogRetentionDays() != 365 ||
		!p.HTTPLogIncludeProbe() || p.HTTPLogRedactSensitive() || p.FailureDiagnosticMaxKB() != 0 {
		t.Fatalf("explicit config mismatch: tz=%q ret=%d probe=%v redact=%v maxKB=%d",
			p.Timezone(), p.RuntimeLogRetentionDays(), p.HTTPLogIncludeProbe(),
			p.HTTPLogRedactSensitive(), p.FailureDiagnosticMaxKB())
	}

	// 4. 非法时区（含 Local）回退 Asia/Shanghai，正数 failure_diagnostic_max_kb 钳位 16..1024。
	for _, tc := range []struct {
		raw       string
		wantTZ    string
		wantMaxKB int
		wantRet   int
	}{
		{`{"timezone":"Local","runtime_log_retention_days":-3,"failure_diagnostic_max_kb":4}`, "Asia/Shanghai", 16, 7},
		{`{"timezone":"Invalid/Zone","runtime_log_retention_days":1,"failure_diagnostic_max_kb":4096}`, "Asia/Shanghai", 1024, 1},
		{`{"timezone":"UTC","failure_diagnostic_max_kb":-10}`, "UTC", 64, 7},
	} {
		if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
			t.Fatal(err)
		}
		InvalidateCache()
		if p.Timezone() != tc.wantTZ || p.FailureDiagnosticMaxKB() != tc.wantMaxKB || p.RuntimeLogRetentionDays() != tc.wantRet {
			t.Fatalf("raw=%s got tz=%q maxKB=%d ret=%d, want %q/%d/%d",
				tc.raw, p.Timezone(), p.FailureDiagnosticMaxKB(), p.RuntimeLogRetentionDays(),
				tc.wantTZ, tc.wantMaxKB, tc.wantRet)
		}
	}
}
