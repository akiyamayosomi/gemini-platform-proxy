package config

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
)

const (
	DefaultMaxRequestMB                   = 128
	DefaultStreamHeartbeatSeconds         = 5
	DefaultVeilOpacity                    = 67
	DefaultCardOpacity                    = 67
	DefaultGlassBlur                      = 0
	DefaultBgBrightness                   = 100
	DefaultBgSaturate                     = 100
	DefaultBgBlur                         = 0
	DefaultBgZoom                         = 100
	DefaultBgOffsetX                      = 0
	DefaultBgOffsetY                      = 0
	DefaultBgSize                         = "cover"
	DefaultBgPositionX                    = "center"
	DefaultBgPosition                     = "center"
	DefaultCardRadius                     = 16
	DefaultFailureDiagnosticRetentionDays = 3
)

func IntPtr(v int) *int { return &v }
func StringPtr(v string) *string { return &v }

type AppConfig struct {
	SubscriptionAutoRefresh   bool     `json:"subscription_auto_refresh"`
	SubscriptionDailyTime     string   `json:"subscription_daily_time"`
	SubscriptionDailyTimes    []string `json:"subscription_daily_times,omitempty"`
	SubscriptionEnableAndTest *bool    `json:"subscription_enable_and_test,omitempty"`
	ProbeDeleteThreshold      int      `json:"probe_delete_threshold"`
	ProbeDeleteMode           string   `json:"probe_delete_mode"`

	AdminPath                      string                    `json:"admin_path,omitempty"`
	PersonalGatewayEnabled         *bool                     `json:"personal_gateway_enabled,omitempty"`
	PersonalSendPriorityHeaders    *bool                     `json:"personal_send_priority_headers,omitempty"`
	PersonalProjectRotation        string                    `json:"personal_project_rotation,omitempty"`
	PublicService                  PublicServiceSettings     `json:"public_service"`
	PublicActiveFields             *[]string                 `json:"public_active_fields,omitempty"`
	PublicHistoryFields            *[]string                 `json:"public_history_fields,omitempty"`
	USDToCNY                       *float64                  `json:"usd_to_cny,omitempty"`
	ExchangeRateAutoUpdate         bool                      `json:"exchange_rate_auto_update"`
	ExchangeRateDate               string                    `json:"exchange_rate_date,omitempty"`
	ExchangeRateUpdatedAt          int64                     `json:"exchange_rate_updated_at,omitempty"`
	ExchangeRateSource             string                    `json:"exchange_rate_source,omitempty"`
	ModelPrices                    []ModelPrice              `json:"model_prices,omitempty"`
	BatchTestConcurrency           int                       `json:"batch_test_concurrency"`
	BatchTestConnectTimeoutSeconds int                       `json:"batch_test_connect_timeout_seconds"`
	BatchTestTimeoutSeconds        int                       `json:"batch_test_timeout_seconds"`
	ExpressRaceMode                string                    `json:"express_race_mode"`
	ExpressRaceAccounts            []ExpressRaceAccount      `json:"express_race_accounts"`
	Express                        ExpressSettings           `json:"express"`
	PortAPI                        int                       `json:"port_api"`
	AdminPassword                  string                    `json:"admin_password"`
	ForceMaxOutputTokens           bool                      `json:"force_max_output_tokens"`
	ForceReturnThoughts            bool                      `json:"force_return_thoughts"`
	StripTrailingThoughts          bool                      `json:"strip_trailing_thoughts"`
	SafetySettingsMode             string                    `json:"safety_settings_mode,omitempty"`
	SafetySettings                 map[string]string         `json:"safety_settings"`
	ForcedToolName                 *string                   `json:"forced_tool_name,omitempty"`
	ForcedToolRandomSuffix         *bool                     `json:"forced_tool_random_suffix,omitempty"`
	ForcedToolPromptEnabled        *bool                     `json:"forced_tool_prompt_enabled,omitempty"`
	ForcedToolPrompt               *string                   `json:"forced_tool_prompt,omitempty"`
	ForcedToolDescription          *string                   `json:"forced_tool_description,omitempty"`
	MaxSpillMB                     int                       `json:"max_spill_mb"`
	MaxRequestMB                   int                       `json:"max_request_mb"`
	WinnerTimeoutSeconds           int                       `json:"winner_timeout_seconds"`
	RequestTotalTimeoutSeconds     int                       `json:"request_total_timeout_seconds"`
	StreamHeartbeatSeconds         int                       `json:"stream_heartbeat_seconds"`
	MaxConcurrent                  int                       `json:"max_concurrent"`
	DebugMode                      bool                      `json:"debug_mode"`
	AdminAPILogEnabled             bool                      `json:"admin_api_log_enabled"`
	PublicPauseWhenUnfocused       bool                      `json:"public_pause_when_unfocused"`
	PublicTableLayout              PublicTableLayoutSettings `json:"public_table_layout"`
	PublicNodeNameFilter           string                    `json:"public_node_name_filter"`
	PublicCredentialNotice         string                    `json:"public_credential_notice"`
	PublicLobbyNotice              string                    `json:"public_lobby_notice"`
	PublicLobbyNoticeEnabled       *bool                     `json:"public_lobby_notice_enabled,omitempty"`
	BackgroundImage                string                    `json:"background_image"`
	FontSize                       string                    `json:"font_size"`
	FontColorType                  string                    `json:"font_color_type"`
	FontColor                      string                    `json:"font_color"`
	CustomBgPresets                []string                  `json:"custom_bg_presets"`
	VeilOpacity                    *int                      `json:"veil_opacity,omitempty"`
	CardOpacity                    *int                      `json:"card_opacity,omitempty"`
	GlassBlur                      *int                      `json:"glass_blur,omitempty"`
	BgBrightness                   *int                      `json:"bg_brightness,omitempty"`
	BgSaturate                     *int                      `json:"bg_saturate,omitempty"`
	BgBlur                         *int                      `json:"bg_blur,omitempty"`
	BgZoom                         *int                      `json:"bg_zoom,omitempty"`
	BgOffsetX                      *int                      `json:"bg_offset_x,omitempty"`
	BgOffsetY                      *int                      `json:"bg_offset_y,omitempty"`
	BgSize                         string                    `json:"bg_size,omitempty"`
	BgPositionX                    string                    `json:"bg_position_x,omitempty"`
	BgPosition                     string                    `json:"bg_position,omitempty"`
	CardRadius                     *int                      `json:"card_radius,omitempty"`
	DefaultImageSize               string                    `json:"default_image_size"`
	DefaultThinkingLevel           string                    `json:"default_thinking_level"`
	DefaultResponseModalities      string                    `json:"default_response_modalities"`
	ForceNodeIPv6                  bool                      `json:"force_node_ipv6"`
	HostIPv6Interface              string                    `json:"host_ipv6_interface,omitempty"`
	HostIPv6Address                string                    `json:"host_ipv6_address,omitempty"`
	HistoryRetentionDays           int                       `json:"history_retention_days"`
	HTTPLogEnabled                 bool                      `json:"http_log_enabled"`
	HTTPLogRetentionDays           int                       `json:"http_log_retention_days"`
	HTTPLogBodyCapKB               int                       `json:"http_log_body_cap_kb"`
	FailureDiagnosticRetentionDays int                       `json:"failure_diagnostic_retention_days"`
	HealthDisableThreshold         int                       `json:"health_disable_threshold"`
	BrowserFingerprintEnabled      bool                      `json:"browser_fingerprint_enabled"`
	BrowserFingerprintMode         string                    `json:"browser_fingerprint_mode"`
	BrowserFingerprintPreset       string                    `json:"browser_fingerprint_preset"`
	BrowserFingerprintCustom       string                    `json:"browser_fingerprint_custom"`
	BrowserFingerprintTLSMode      string                    `json:"browser_fingerprint_tls_mode"`
	BrowserFingerprintTLSProfile   string                    `json:"browser_fingerprint_tls_profile"`
	BrowserFingerprintTLSMin       int                       `json:"browser_fingerprint_tls_min"`
	BrowserFingerprintTLSMax       int                       `json:"browser_fingerprint_tls_max"`
	BrowserFingerprintTLSPool      []string                  `json:"browser_fingerprint_tls_pool,omitempty"`
	BrowserFingerprintLocale       string                    `json:"browser_fingerprint_locale"`
}

func DefaultConfig() AppConfig {
	activeFields := DefaultPublicFields(true)
	historyFields := DefaultPublicFields(false)
	return AppConfig{
		SubscriptionAutoRefresh:        true,
		SubscriptionDailyTime:          DefaultSubscriptionDailyTime,
		SubscriptionDailyTimes:         []string{DefaultSubscriptionDailyTime},
		SubscriptionEnableAndTest:      BoolPtr(true),
		ProbeDeleteThreshold:           3,
		ProbeDeleteMode:                "consecutive",
		BatchTestConcurrency:           DefaultBatchTestConcurrency,
		BatchTestConnectTimeoutSeconds: 5,
		BatchTestTimeoutSeconds:        15,
		PersonalGatewayEnabled:         BoolPtr(true),
		PersonalSendPriorityHeaders:    BoolPtr(false),
		PersonalProjectRotation:        DefaultProjectRotation,
		PublicService:                  DefaultPublicServiceSettings(),
		PublicActiveFields:             &activeFields,
		PublicHistoryFields:            &historyFields,
		ExchangeRateAutoUpdate:         true,
		ModelPrices:                    DefaultModelPrices(),
		Express:                        DefaultExpressSettings(),
		ExpressRaceMode:                "direct",
		ExpressRaceAccounts:            []ExpressRaceAccount{},
		PortAPI:                        2156,
		ForceMaxOutputTokens:           true,
		SafetySettingsMode:             SafetyModeReplace,
		SafetySettings:                 DefaultSafetySettings(),
		ForcedToolName:                 StringPtr(DefaultForcedToolName),
		ForcedToolRandomSuffix:         BoolPtr(true),
		ForcedToolPromptEnabled:        BoolPtr(true),
		ForcedToolPrompt:               StringPtr(DefaultForcedToolPrompt),
		ForcedToolDescription:          StringPtr(DefaultForcedToolDescription),
		MaxSpillMB:                     1024,
		MaxRequestMB:                   DefaultMaxRequestMB,
		WinnerTimeoutSeconds:           0,
		RequestTotalTimeoutSeconds:     0,
		StreamHeartbeatSeconds:         DefaultStreamHeartbeatSeconds,
		MaxConcurrent:                  64,
		DebugMode:                      false,
		AdminAPILogEnabled:             false,
		PublicPauseWhenUnfocused:       false,
		PublicTableLayout:              DefaultPublicTableLayout(),
		PublicLobbyNoticeEnabled:       BoolPtr(true),
		BackgroundImage:                "url('background.jpg')",
		FontSize:                       "14px",
		FontColorType:                  "adaptive",
		FontColor:                      "#F0BD5C",
		CustomBgPresets:                []string{},
		VeilOpacity:                    IntPtr(DefaultVeilOpacity),
		CardOpacity:                    IntPtr(DefaultCardOpacity),
		GlassBlur:                      IntPtr(DefaultGlassBlur),
		BgBrightness:                   IntPtr(DefaultBgBrightness),
		BgSaturate:                     IntPtr(DefaultBgSaturate),
		BgBlur:                         IntPtr(DefaultBgBlur),
		BgZoom:                         IntPtr(200),
		BgOffsetX:                      IntPtr(10),
		BgOffsetY:                      IntPtr(2),
		BgSize:                         "contain",
		BgPositionX:                    DefaultBgPositionX,
		BgPosition:                     DefaultBgPosition,
		CardRadius:                     IntPtr(DefaultCardRadius),
		DefaultImageSize:               "4K",
		DefaultThinkingLevel:           "中",
		DefaultResponseModalities:      "图文",
		HistoryRetentionDays:           90,
		HTTPLogEnabled:                 false,
		HTTPLogRetentionDays:           30,
		HTTPLogBodyCapKB:               64,
		FailureDiagnosticRetentionDays: DefaultFailureDiagnosticRetentionDays,
		HealthDisableThreshold:         3,
		BrowserFingerprintEnabled:      false,
		BrowserFingerprintMode:         fingerprint.ModePreset,
		BrowserFingerprintPreset:       fingerprint.DefaultPreset,
		BrowserFingerprintCustom:       "",
		BrowserFingerprintTLSMode:      fingerprint.DefaultTLSMode,
		BrowserFingerprintTLSPool:      []string{},
		BrowserFingerprintLocale:       fingerprint.DefaultLocale,
	}
}

var retiredTopLevelConfigKeys = []string{
	"aggregate_stream",
	"express_race_enabled",
	"express_race_project_id",
	"express_race_accounts_configured",
	"express_race_retry_interval_seconds",
	"express_race_switch_after_429",
	"express_race_attempt_wait_timeout_seconds",
	"express_race_stream_idle_timeout_seconds",
	"express_race_carbon_attempt_wait_timeout_seconds",
	"max_n",
	"auto_refresh_logs",
	"health_selfheal_enabled",
	"health_selfheal_interval_minutes",
	"trailing_model_fix_enabled",
	"trailing_fix_models",
	"forced_tool_call_mode",
	"forced_tool_call_models",
	"openai_sse_heartbeat_seconds",
}

var retiredExpressConfigKeys = []string{
	"api_key",
	"models",
	"adjust_upstream_headers",
}

var retiredPublicServiceConfigKeys = []string{
	"prefill_public_key",
}

func scrubRetiredConfigKeys(raw map[string]any) {
	if raw == nil {
		return
	}
	for _, k := range retiredTopLevelConfigKeys {
		delete(raw, k)
	}
	if exMap, ok := raw["express"].(map[string]any); ok && exMap != nil {
		for _, k := range retiredExpressConfigKeys {
			delete(exMap, k)
		}
	}
	if psMap, ok := raw["public_service"].(map[string]any); ok && psMap != nil {
		for _, k := range retiredPublicServiceConfigKeys {
			delete(psMap, k)
		}
	}
}

type cachedConfigSnapshot struct {
	cfg      AppConfig
	loadedAt int64
}

var (
	loadMu      sync.Mutex
	changeGuard sync.RWMutex
	cachedSnap  atomic.Pointer[cachedConfigSnapshot]
	sigMu       sync.Mutex
	changes     = make(chan struct{})
	badCfgLogAt atomic.Int64
)

const cacheTTL = 60 * time.Second

func configPath() string {
	if p := os.Getenv("GPP_CONFIG"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "config", "config.json")
		if _, errStat := os.Stat(p); errStat == nil {
			return p
		}
	}
	return filepath.Join("config", "config.json")
}

func ConfigPath() string { return configPath() }
func ConfigDir() string  { return filepath.Dir(configPath()) }

func WriteSettings(updates map[string]any) error {
	changeGuard.Lock()
	defer changeGuard.Unlock()
	path := configPath()
	raw := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &raw)
	} else if os.IsNotExist(err) {
		def := DefaultConfig()
		if defBytes, mErr := json.Marshal(def); mErr == nil {
			_ = json.Unmarshal(defBytes, &raw)
		}
	}
	for k, v := range updates {
		raw[k] = v
	}
	scrubRetiredConfigKeys(raw)
	if err := writeJSONFile(path, raw); err != nil {
		return err
	}
	invalidateCache()
	return nil
}

func writeJSONFile(path string, v any) error {
	dir := filepath.Dir(path)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create config dir: %w", err)
		}
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config json: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename config file: %w", err)
	}
	cleanup = false
	return nil
}

// LoadPtr 返回当前配置的只读快照指针。
func LoadPtr() *AppConfig {
	if snap := cachedSnap.Load(); snap != nil && time.Now().UnixNano()-snap.loadedAt < int64(cacheTTL) {
		return &snap.cfg
	}
	loadMu.Lock()
	defer loadMu.Unlock()
	if snap := cachedSnap.Load(); snap != nil && time.Now().UnixNano()-snap.loadedAt < int64(cacheTTL) {
		return &snap.cfg
	}
	cfg := DefaultConfig()
	cPath := configPath()
	if _, statErr := os.Stat(cPath); os.IsNotExist(statErr) {
		examplePath := filepath.Join(filepath.Dir(cPath), "config.example.json")
		if exampleData, readErr := os.ReadFile(examplePath); readErr == nil {
			if mkErr := os.MkdirAll(filepath.Dir(cPath), 0o700); mkErr == nil {
				if writeErr := os.WriteFile(cPath, exampleData, 0o600); writeErr == nil {
					log.Printf("[Config] 已从 config.example.json 创建初始配置")
				}
			}
		} else {
			if writeErr := writeJSONFile(cPath, cfg); writeErr == nil {
				log.Printf("[Config] 已创建默认 config.json")
			}
		}
	}
	if data, err := os.ReadFile(cPath); err == nil {
		if errUnm := json.Unmarshal(data, &cfg); errUnm != nil {
			if now := time.Now().Unix(); now-badCfgLogAt.Load() >= 60 {
				badCfgLogAt.Store(now)
				log.Printf("[Config] 解析 config.json 失败，暂用默认配置: %v", errUnm)
			}
			def := DefaultConfig()
			normalizeConfig(&def)
			return &def
		}
		var fields map[string]json.RawMessage
		var diskPriv string
		if json.Unmarshal(data, &fields) == nil {
			applyLegacyConfigFallbacks(&cfg, fields)
			if rawPS, hasPublicService := fields["public_service"]; hasPublicService {
				var psDisk struct {
					PrivateKey string `json:"private_key"`
				}
				if json.Unmarshal(rawPS, &psDisk) == nil {
					diskPriv = strings.TrimSpace(psDisk.PrivateKey)
				}
			}
		}
		if ValidPublicServicePrivateKey(diskPriv) {
			cfg.PublicService.PrivateKey = diskPriv
		} else {
			cfg.PublicService.PrivateKey = ""
		}
		normalizeConfig(&cfg)
		if !ValidPublicServicePrivateKey(diskPriv) && ValidPublicServicePrivateKey(cfg.PublicService.PrivateKey) {
			persistPublicServiceKey(cPath, data, cfg.PublicService)
		}
		log.Printf("[Config] 已加载 config.json")
	} else if !os.IsNotExist(err) {
		log.Printf("[Config] 读取 config.json 失败: %v", err)
		normalizeConfig(&cfg)
	} else {
		normalizeConfig(&cfg)
	}
	next := &cachedConfigSnapshot{cfg: cfg, loadedAt: time.Now().UnixNano()}
	cachedSnap.Store(next)
	return &next.cfg
}

func applyLegacyConfigFallbacks(cfg *AppConfig, fields map[string]json.RawMessage) {
	// 仅显式指定单时间字段 subscription_daily_time 时清空默认预填的 subscription_daily_times。
	if _, explicitTimes := fields["subscription_daily_times"]; !explicitTimes {
		if _, explicitSingle := fields["subscription_daily_time"]; explicitSingle {
			cfg.SubscriptionDailyTimes = nil
		}
	}
	// 显式指定 public_table_layout 时用零值解码覆盖，避免 json.Unmarshal 合并默认 ActiveWidths map。
	if rawLayout, explicitLayout := fields["public_table_layout"]; explicitLayout {
		var cleanLayout PublicTableLayoutSettings
		if json.Unmarshal(rawLayout, &cleanLayout) == nil {
			cfg.PublicTableLayout = cleanLayout
		}
	}
	// 显式指定 safety_settings 时用新 map 解码覆盖，避免 json.Unmarshal 合并 DefaultConfig 预填的默认键。
	if rawSafety, explicitSafety := fields["safety_settings"]; explicitSafety {
		cleanSafety := map[string]string{}
		if json.Unmarshal(rawSafety, &cleanSafety) == nil {
			cfg.SafetySettings = cleanSafety
		}
	}
	// 未显式指定 winner_timeout_seconds 时读取 request_timeout_seconds。
	if _, explicit := fields["winner_timeout_seconds"]; !explicit {
		if rawReqTimeout, hasLegacy := fields["request_timeout_seconds"]; hasLegacy {
			var legacySec int
			if json.Unmarshal(rawReqTimeout, &legacySec) == nil && legacySec >= 1 {
				cfg.WinnerTimeoutSeconds = legacySec
			}
		}
	}
	// 未显式指定 force_max_output_tokens 时读取 drop_max_tokens。
	if _, explicitForce := fields["force_max_output_tokens"]; !explicitForce {
		if rawDrop, hasDrop := fields["drop_max_tokens"]; hasDrop {
			var dropVal bool
			if json.Unmarshal(rawDrop, &dropVal) == nil && dropVal {
				cfg.ForceMaxOutputTokens = true
			}
		}
	}
	// 未显式指定 stream_heartbeat_seconds 时读取 openai_sse_heartbeat_seconds。
	if _, explicitHB := fields["stream_heartbeat_seconds"]; !explicitHB {
		if rawLegacyHB, hasLegacyHB := fields["openai_sse_heartbeat_seconds"]; hasLegacyHB {
			var legacyHB int
			if json.Unmarshal(rawLegacyHB, &legacyHB) == nil && legacyHB > 0 {
				cfg.StreamHeartbeatSeconds = legacyHB
			}
		}
	}
	// express 子对象内对应项缺省或非正数时读取顶层同名超时项。
	var expressDisk struct {
		RetryIntervalSeconds      *int   `json:"retry_interval_seconds"`
		SwitchAfter429            *int   `json:"switch_after_429"`
		AttemptWaitTimeoutSeconds *int   `json:"attempt_wait_timeout_seconds"`
		StreamIdleTimeoutSeconds  *int   `json:"stream_idle_timeout_seconds"`
		UpstreamHeaderMode        string `json:"upstream_header_mode"`
		AdjustUpstreamHeaders     *bool  `json:"adjust_upstream_headers"`
		APIKey                    string `json:"api_key"`
	}
	if rawEx, hasEx := fields["express"]; hasEx {
		_ = json.Unmarshal(rawEx, &expressDisk)
	}
	readLegacyInt := func(key string) int {
		raw, ok := fields[key]
		if !ok {
			return 0
		}
		var v int
		if json.Unmarshal(raw, &v) == nil && v > 0 {
			return v
		}
		return 0
	}
	if expressDisk.RetryIntervalSeconds == nil || *expressDisk.RetryIntervalSeconds <= 0 {
		if v := readLegacyInt("express_race_retry_interval_seconds"); v > 0 {
			cfg.Express.RetryIntervalSeconds = v
		}
	}
	if expressDisk.SwitchAfter429 == nil || *expressDisk.SwitchAfter429 <= 0 {
		if v := readLegacyInt("express_race_switch_after_429"); v > 0 {
			cfg.Express.SwitchAfter429 = v
		}
	}
	if expressDisk.AttemptWaitTimeoutSeconds == nil || *expressDisk.AttemptWaitTimeoutSeconds <= 0 {
		if v := readLegacyInt("express_race_attempt_wait_timeout_seconds"); v > 0 {
			cfg.Express.AttemptWaitTimeoutSeconds = v
		}
	}
	if expressDisk.StreamIdleTimeoutSeconds == nil || *expressDisk.StreamIdleTimeoutSeconds <= 0 {
		if v := readLegacyInt("express_race_stream_idle_timeout_seconds"); v > 0 {
			cfg.Express.StreamIdleTimeoutSeconds = v
		}
	}
	if strings.TrimSpace(expressDisk.UpstreamHeaderMode) == "" && expressDisk.AdjustUpstreamHeaders != nil && !*expressDisk.AdjustUpstreamHeaders {
		cfg.Express.UpstreamHeaderMode = ExpressHeadersNone
	}
	// 未配置 express_race_accounts 时从顶层 express_race_project_id 与 express.api_key 填充。
	_, hasAccountsKey := fields["express_race_accounts"]
	var accountsConfigured bool
	if rawAC, ok := fields["express_race_accounts_configured"]; ok {
		_ = json.Unmarshal(rawAC, &accountsConfigured)
	}
	if !hasAccountsKey && !accountsConfigured && len(cfg.ExpressRaceAccounts) == 0 {
		var legacyProject string
		if rawProj, ok := fields["express_race_project_id"]; ok {
			_ = json.Unmarshal(rawProj, &legacyProject)
		}
		legacyProject = strings.TrimSpace(legacyProject)
		legacyKey := strings.TrimSpace(expressDisk.APIKey)
		if legacyProject != "" && legacyKey != "" {
			cfg.ExpressRaceAccounts = []ExpressRaceAccount{{
				ID:        "legacy",
				Name:      "默认项目",
				ProjectID: legacyProject,
				APIKey:    legacyKey,
			}}
		}
	}
}

func persistPublicServiceKey(path string, originalData []byte, ps PublicServiceSettings) {
	var raw map[string]any
	if err := json.Unmarshal(originalData, &raw); err != nil || raw == nil {
		return
	}
	if psMap, ok := raw["public_service"].(map[string]any); ok && psMap != nil {
		psMap["private_key"] = ps.PrivateKey
		raw["public_service"] = psMap
	} else {
		raw["public_service"] = ps
	}
	scrubRetiredConfigKeys(raw)
	if err := writeJSONFile(path, raw); err != nil {
		log.Printf("[Config] 保存 public_service.private_key 失败: %v", err)
	}
}

func Load() AppConfig {
	return *LoadPtr()
}

func clampAppearanceInt(p *int, def, lo, hi int) int {
	if p == nil {
		return def
	}
	v := *p
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeBgSize(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "contain":
		return "contain"
	default:
		return DefaultBgSize
	}
}

func normalizeBgPositionX(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "left":
		return "left"
	case "right":
		return "right"
	default:
		return DefaultBgPositionX
	}
}

func normalizeBgPosition(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "top":
		return "top"
	case "bottom":
		return "bottom"
	default:
		return DefaultBgPosition
	}
}

func clampFailureDiagnosticRetentionDays(days int) int {
	if days <= 0 {
		return DefaultFailureDiagnosticRetentionDays
	}
	if days > 365 {
		return 365
	}
	return days
}

func normalizeConfig(cfg *AppConfig) {
	if cfg.PublicService.RootRedirectToStatus == nil {
		cfg.PublicService.RootRedirectToStatus = BoolPtr(false)
	}
	if rawMode := strings.TrimSpace(cfg.PublicService.Mode); rawMode == "" {
		cfg.PublicService.Mode = "proxy"
	} else if ValidPublicServiceMode(rawMode) {
		cfg.PublicService.Mode = NormalizePublicServiceMode(rawMode)
	} else {
		log.Printf("[Config] public_service.mode 无效 (%q)，使用默认值 proxy", cfg.PublicService.Mode)
		cfg.PublicService.Mode = "proxy"
	}
	if rawPubRot := strings.TrimSpace(cfg.PublicService.ProjectRotation); rawPubRot == "" {
		cfg.PublicService.ProjectRotation = DefaultProjectRotation
	} else if ValidProjectRotation(rawPubRot) {
		cfg.PublicService.ProjectRotation = NormalizeProjectRotation(rawPubRot)
	} else {
		log.Printf("[Config] public_service.project_rotation 无效 (%q)，使用默认值 %s", cfg.PublicService.ProjectRotation, DefaultProjectRotation)
		cfg.PublicService.ProjectRotation = DefaultProjectRotation
	}
	if rawPersonalRot := strings.TrimSpace(cfg.PersonalProjectRotation); rawPersonalRot == "" {
		cfg.PersonalProjectRotation = DefaultProjectRotation
	} else if ValidProjectRotation(rawPersonalRot) {
		cfg.PersonalProjectRotation = NormalizeProjectRotation(rawPersonalRot)
	} else {
		log.Printf("[Config] personal_project_rotation 无效 (%q)，使用默认值 %s", cfg.PersonalProjectRotation, DefaultProjectRotation)
		cfg.PersonalProjectRotation = DefaultProjectRotation
	}
	cfg.SubscriptionDailyTimes = NormalizeSubscriptionDailyTimes(cfg.SubscriptionDailyTimes, cfg.SubscriptionDailyTime)
	cfg.SubscriptionDailyTime = cfg.SubscriptionDailyTimes[0]
	if !ValidPublicServicePrivateKey(strings.TrimSpace(cfg.PublicService.PrivateKey)) {
		if privStr, _, err := GeneratePublicServiceKeyPair(); err == nil {
			cfg.PublicService.PrivateKey = privStr
		} else {
			fallbackPriv, _ := fallbackPublicKeyPair()
			cfg.PublicService.PrivateKey = fallbackPriv
		}
	} else {
		cfg.PublicService.PrivateKey = strings.TrimSpace(cfg.PublicService.PrivateKey)
	}
	batch := cfg.BatchTestSettings()
	cfg.BatchTestConcurrency = batch.Concurrency
	cfg.BatchTestConnectTimeoutSeconds = batch.ConnectTimeoutSeconds
	cfg.BatchTestTimeoutSeconds = batch.TimeoutSeconds
	if cfg.DefaultImageSize == "" {
		cfg.DefaultImageSize = "4K"
	} else if t := normalizeImageSizeTier(cfg.DefaultImageSize); t != "" {
		cfg.DefaultImageSize = t
	} else {
		log.Printf("[Config] default_image_size 无效 (%q)，使用默认值 4K", cfg.DefaultImageSize)
		cfg.DefaultImageSize = "4K"
	}
	if cfg.DefaultThinkingLevel == "" {
		cfg.DefaultThinkingLevel = "中"
	} else if t := normalizeThinkingLevel(cfg.DefaultThinkingLevel); t != "" {
		cfg.DefaultThinkingLevel = t
	} else {
		log.Printf("[Config] default_thinking_level 无效 (%q)，使用默认值 中", cfg.DefaultThinkingLevel)
		cfg.DefaultThinkingLevel = "中"
	}
	if cfg.DefaultResponseModalities == "" {
		cfg.DefaultResponseModalities = "图文"
	} else if cfg.DefaultResponseModalities != "仅图片" {
		cfg.DefaultResponseModalities = "图文"
	}
	if cfg.StreamHeartbeatSeconds < 0 {
		log.Printf("[Config] stream_heartbeat_seconds 无效 (%d)，已设为 0", cfg.StreamHeartbeatSeconds)
		cfg.StreamHeartbeatSeconds = 0
	}
	if cfg.WinnerTimeoutSeconds < 0 {
		cfg.WinnerTimeoutSeconds = 0
	}
	if cfg.RequestTotalTimeoutSeconds < 0 {
		cfg.RequestTotalTimeoutSeconds = 0
	}
	cfg.VeilOpacity = IntPtr(clampAppearanceInt(cfg.VeilOpacity, DefaultVeilOpacity, 0, 90))
	cfg.CardOpacity = IntPtr(clampAppearanceInt(cfg.CardOpacity, DefaultCardOpacity, 10, 95))
	cfg.GlassBlur = IntPtr(clampAppearanceInt(cfg.GlassBlur, DefaultGlassBlur, 0, 40))
	cfg.BgBrightness = IntPtr(clampAppearanceInt(cfg.BgBrightness, DefaultBgBrightness, 20, 150))
	cfg.BgSaturate = IntPtr(clampAppearanceInt(cfg.BgSaturate, DefaultBgSaturate, 0, 180))
	cfg.BgBlur = IntPtr(clampAppearanceInt(cfg.BgBlur, DefaultBgBlur, 0, 24))
	cfg.BgZoom = IntPtr(clampAppearanceInt(cfg.BgZoom, DefaultBgZoom, 50, 250))
	cfg.BgOffsetX = IntPtr(clampAppearanceInt(cfg.BgOffsetX, DefaultBgOffsetX, -50, 50))
	cfg.BgOffsetY = IntPtr(clampAppearanceInt(cfg.BgOffsetY, DefaultBgOffsetY, -50, 50))
	cfg.BgSize = normalizeBgSize(cfg.BgSize)
	cfg.BgPositionX = normalizeBgPositionX(cfg.BgPositionX)
	cfg.BgPosition = normalizeBgPosition(cfg.BgPosition)
	cfg.CardRadius = IntPtr(clampAppearanceInt(cfg.CardRadius, DefaultCardRadius, 8, 28))
	cfg.Express = NormalizeExpressSettings(cfg.Express)
	cfg.FailureDiagnosticRetentionDays = clampFailureDiagnosticRetentionDays(cfg.FailureDiagnosticRetentionDays)
	if cfg.PersonalSendPriorityHeaders == nil {
		cfg.PersonalSendPriorityHeaders = BoolPtr(false)
	}
	cfg.SafetySettingsMode = NormalizeSafetySettingsMode(cfg.SafetySettingsMode)
	cfg.SafetySettings = NormalizeSafetySettingsMap(cfg.SafetySettings)
	ft := ForcedToolSettingsFromConfig(cfg)
	cfg.ForcedToolName = StringPtr(ft.Name)
	cfg.ForcedToolRandomSuffix = BoolPtr(ft.RandomSuffix)
	cfg.ForcedToolPromptEnabled = BoolPtr(ft.PromptEnabled)
	cfg.ForcedToolPrompt = StringPtr(ft.Prompt)
	cfg.ForcedToolDescription = StringPtr(ft.Description)

	if cfg.MaxRequestMB == 0 {
		cfg.MaxRequestMB = DefaultMaxRequestMB
	} else if cfg.MaxRequestMB < 0 {
		log.Printf("[Config] max_request_mb 无效 (%d)，使用默认值 %d", cfg.MaxRequestMB, DefaultMaxRequestMB)
		cfg.MaxRequestMB = DefaultMaxRequestMB
	}
	if cfg.HealthDisableThreshold < 1 {
		if cfg.HealthDisableThreshold != 0 {
			log.Printf("[Config] health_disable_threshold 无效 (%d)，使用默认值 1", cfg.HealthDisableThreshold)
		}
		cfg.HealthDisableThreshold = 1
	}
	switch cfg.BrowserFingerprintMode {
	case "":
		cfg.BrowserFingerprintMode = fingerprint.ModePreset
	case fingerprint.ModePreset, fingerprint.ModeCustom:
	default:
		log.Printf("[Config] browser_fingerprint_mode 无效 (%q)，使用默认值 preset", cfg.BrowserFingerprintMode)
		cfg.BrowserFingerprintMode = fingerprint.ModePreset
	}
	if cfg.BrowserFingerprintMode == fingerprint.ModePreset && !fingerprint.IsPreset(cfg.BrowserFingerprintPreset) {
		log.Printf("[Config] browser_fingerprint_preset 无效 (%q)，使用默认值 %s", cfg.BrowserFingerprintPreset, fingerprint.DefaultPreset)
		cfg.BrowserFingerprintPreset = fingerprint.DefaultPreset
	}
	browserActive := cfg.BrowserFingerprintEnabled || cfg.Express.HeaderMode() == ExpressHeadersBrowser
	if browserActive && cfg.BrowserFingerprintMode == fingerprint.ModeCustom {
		if _, err := fingerprint.ParseCustom(cfg.BrowserFingerprintCustom); err != nil {
			log.Printf("[Config] browser_fingerprint_custom 无效 (%v)，已停用自定义浏览器指纹", err)
			cfg.BrowserFingerprintEnabled = false
			if cfg.BrowserFingerprintMode == fingerprint.ModeCustom && cfg.Express.HeaderMode() == ExpressHeadersBrowser {
				cfg.BrowserFingerprintMode = fingerprint.ModePreset
			}
		}
	}
	switch cfg.BrowserFingerprintTLSMode {
	case "":
		cfg.BrowserFingerprintTLSMode = fingerprint.TLSModeFollow
	case fingerprint.TLSModeFollow, fingerprint.TLSModeLegacy, fingerprint.TLSModeSingle,
		fingerprint.TLSModeRange, fingerprint.TLSModeList:
	default:
		log.Printf("[Config] browser_fingerprint_tls_mode 无效 (%q)，使用默认值 follow", cfg.BrowserFingerprintTLSMode)
		cfg.BrowserFingerprintTLSMode = fingerprint.TLSModeFollow
	}
	if cfg.BrowserFingerprintTLSMode == fingerprint.TLSModeSingle &&
		!fingerprint.IsTLSProfile(cfg.BrowserFingerprintTLSProfile) {
		log.Printf("[Config] browser_fingerprint_tls_profile 无效 (%q)，使用默认值 follow", cfg.BrowserFingerprintTLSProfile)
		cfg.BrowserFingerprintTLSMode = fingerprint.TLSModeFollow
	}
	clampTLSVer := func(v *int) {
		const lo = 100
		if *v < lo {
			log.Printf("[Config] browser_fingerprint_tls 版本 %d 低于下限 %d，已调整为 %d", *v, lo, lo)
			*v = lo
		}
	}
	if cfg.BrowserFingerprintTLSMode == fingerprint.TLSModeRange {
		clampTLSVer(&cfg.BrowserFingerprintTLSMin)
		clampTLSVer(&cfg.BrowserFingerprintTLSMax)
	}
	if cfg.BrowserFingerprintTLSMode == fingerprint.TLSModeList {
		pool := make([]string, 0, len(cfg.BrowserFingerprintTLSPool))
		for _, name := range cfg.BrowserFingerprintTLSPool {
			if fingerprint.IsTLSProfile(name) {
				pool = append(pool, name)
			} else if name != "" {
				log.Printf("[Config] browser_fingerprint_tls_pool 忽略无效项 %q", name)
			}
		}
		cfg.BrowserFingerprintTLSPool = pool
	}
	if !fingerprint.IsLocale(cfg.BrowserFingerprintLocale) {
		if cfg.BrowserFingerprintLocale != "" {
			log.Printf("[Config] browser_fingerprint_locale 无效 (%q)，使用默认值 %s", cfg.BrowserFingerprintLocale, fingerprint.DefaultLocale)
		}
		cfg.BrowserFingerprintLocale = fingerprint.DefaultLocale
	}
}

func InvalidateCache() {
	changeGuard.Lock()
	defer changeGuard.Unlock()
	invalidateCache()
}

func invalidateCache() {
	cachedSnap.Store(nil)
	sigMu.Lock()
	close(changes)
	changes = make(chan struct{})
	sigMu.Unlock()
}

var allowedImageSizeTiers = map[string]bool{"512": true, "1K": true, "2K": true, "4K": true, "8K": true}

func normalizeImageSizeTier(s string) string {
	u := strings.ToUpper(strings.TrimSpace(s))
	if allowedImageSizeTiers[u] {
		return u
	}
	return ""
}

var allowedThinkingLevels = map[string]bool{
	"自动": true, "最低": true, "低": true, "中": true, "高": true, "超高": true,
}

func normalizeThinkingLevel(s string) string {
	s = strings.TrimSpace(s)
	if allowedThinkingLevels[s] {
		return s
	}
	return ""
}

const (
	ForcedModeOff      = "关闭"
	ForcedModePrefer   = "优先"
	ForcedModeRequired = "强制"
)

func ChangeSignal() <-chan struct{} {
	sigMu.Lock()
	defer sigMu.Unlock()
	return changes
}
