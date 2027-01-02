package api

import (
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
)

// settingSpec 定义单个设置项的类型与取值范围。
type settingSpec struct {
	kind byte    // 'i' 整数 / 'd' 1位小数浮点 / 'b' 布尔 / 's' 字符串 / 'l' 字符串列表
	min  int     // 整数下界（含）
	max  int     // 整数上界（含），0 表示不设上界
	minF float64 // 浮点下界（含，kind=='d' 使用）
	maxF float64 // 浮点上界（含，kind=='d' 使用）
}

//nolint:gochecknoglobals // 设置项规格表
var adminSettingSpecs = map[string]settingSpec{
	"subscription_auto_refresh":          {kind: 'b'},
	"admin_path":                         {kind: 's'},
	"personal_gateway_enabled":           {kind: 'b'},
	"personal_send_priority_headers":     {kind: 'b'},
	"personal_project_rotation":          {kind: 's'},
	"public_service":                     {kind: 'u'},
	"subscription_daily_time":            {kind: 's'},
	"subscription_daily_times":           {kind: 'l'},
	"subscription_enable_and_test":       {kind: 'b'},
	"probe_delete_threshold":             {kind: 'i', min: 0},
	"probe_delete_mode":                  {kind: 's'},
	"usd_to_cny":                         {kind: 'f'},
	"exchange_rate_auto_update":          {kind: 'b'},
	"model_prices":                       {kind: 'p'},
	"batch_test_concurrency":             {kind: 'i', min: 1},
	"batch_test_connect_timeout_seconds": {kind: 'i', min: 1},
	"batch_test_timeout_seconds":         {kind: 'i', min: 1},
	"express_race_mode":                  {kind: 's'},
	// 整数项
	"max_spill_mb":                  {kind: 'i', min: 1},
	"max_request_mb":                {kind: 'i', min: 1},
	"max_concurrent":                {kind: 'i', min: 0}, // 0 = 不限
	"winner_timeout_seconds":        {kind: 'i', min: 0},
	"request_total_timeout_seconds": {kind: 'i', min: 0}, // 0 = 不限
	"stream_heartbeat_seconds":      {kind: 'i', min: 0}, // 0 = 关闭
	"history_retention_days":            {kind: 'i', min: 1},
	"timezone":                          {kind: 's'},
	"runtime_log_retention_days":        {kind: 'i', min: 1, max: 365},
	"http_log_enabled":                  {kind: 'b'},
	"http_log_include_probe":            {kind: 'b'},
	"http_log_redact_sensitive":         {kind: 'b'},
	"http_log_retention_days":           {kind: 'i', min: 1},
	"http_log_body_cap_kb":              {kind: 'i', min: 0}, // 0 = 不截断
	"failure_diagnostic_retention_days": {kind: 'i', min: 1, max: 365},
	"failure_diagnostic_max_kb":         {kind: 'i', min: 0, max: 1024}, // 0 = 不限制，或 16..1024
	"health_disable_threshold":          {kind: 'i', min: 1},
	// 外观精细调节（整数百分比 / 像素模糊 / 0.1% 精度位置与焦点）
	"veil_opacity":       {kind: 'i', min: 0, max: 90},
	"card_opacity":       {kind: 'i', min: 10, max: 95},
	"glass_blur":         {kind: 'i', min: 0, max: 40},
	"bg_brightness":      {kind: 'i', min: 20, max: 150},
	"bg_saturate":        {kind: 'i', min: 0, max: 180},
	"bg_blur":            {kind: 'i', min: 0, max: 24},
	"bg_zoom":            {kind: 'i', min: 10, max: 500},
	"bg_offset_x":        {kind: 'd', minF: -100, maxF: 100},
	"bg_offset_y":        {kind: 'd', minF: -100, maxF: 100},
	"bg_size":            {kind: 's'},
	"bg_position_x":      {kind: 's'},
	"bg_position":        {kind: 's'},
	"bg_focus_x":         {kind: 'd', minF: 0, maxF: 100},
	"bg_focus_y":         {kind: 'd', minF: 0, maxF: 100},
	"mobile_bg_custom":   {kind: 'b'},
	"mobile_bg_size":     {kind: 's'},
	"mobile_bg_focus_x":  {kind: 'd', minF: 0, maxF: 100},
	"mobile_bg_focus_y":  {kind: 'd', minF: 0, maxF: 100},
	"mobile_bg_zoom":     {kind: 'i', min: 10, max: 500},
	"mobile_bg_offset_x": {kind: 'd', minF: -100, maxF: 100},
	"mobile_bg_offset_y": {kind: 'd', minF: -100, maxF: 100},
	"card_radius":        {kind: 'i', min: 0, max: 32},
	// 布尔项。
	"force_max_output_tokens":          {kind: 'b'},
	"force_return_thoughts":            {kind: 'b'},
	"strip_trailing_thoughts":          {kind: 'b'},
	"non_stream_mode":                  {kind: 's'},
	"error_response_mode":              {kind: 's'},
	"keyword_block_enabled":            {kind: 'b'},
	"keyword_block_rules":              {kind: 's'},
	"keyword_block_mode":               {kind: 's'},
	"keyword_block_message":            {kind: 's'},
	"max_input_tokens":                 {kind: 'i', min: 0},
	"max_input_chars":                  {kind: 'i', min: 0},
	"max_input_mode":                   {kind: 's'},
	"max_input_message":                {kind: 's'},
	"max_duration_seconds":             {kind: 'i', min: 0, max: config.MaxMaxDurationSeconds},
	"max_duration_mode":                {kind: 's'},
	"max_duration_notice":              {kind: 's'},
	"unsupported_thinking_policy":      {kind: 's'},
	"mixed_tools_policy":               {kind: 's'},
	"anti_truncate_other_tools_policy": {kind: 's'},
	"inject_stream_tool_args":          {kind: 'b'},
	"force_convert_trailing_system":    {kind: 'b'},
	"takeover_mode":                    {kind: 'k'},
	"safety_settings_mode":             {kind: 's'},
	"safety_settings":         {kind: 'm'},
	"forced_tool_name":        {kind: 's'},
	"forced_tool_random_suffix": {kind: 'b'},
	"forced_tool_prompt_enabled": {kind: 'b'},
	"forced_tool_prompt":      {kind: 's'},
	"forced_tool_description": {kind: 's'},
	"debug_mode":              {kind: 'b'},
	"admin_api_log_enabled":   {kind: 'b'},
	"force_node_ipv6":         {kind: 'b'},
	// 字符串与展示项。
	"public_pause_when_unfocused": {kind: 'b'},
	"public_table_layout":         {kind: 't'},
	"public_node_name_filter":     {kind: 's'},
	"public_credential_notice":    {kind: 's'},
	"public_lobby_notice":         {kind: 's'},
	"public_lobby_notice_enabled": {kind: 'b'},
	"public_active_fields":        {kind: 'l'},
	"public_history_fields":       {kind: 'l'},
	"background_image":            {kind: 's'},
	"font_size":                   {kind: 's'},
	"font_color_type":             {kind: 's'},
	"font_color":                  {kind: 's'},
	"default_image_size":          {kind: 's'},
	"default_thinking_level":      {kind: 's'},
	"default_response_modalities": {kind: 's'},
	"host_ipv6_interface":         {kind: 's'},
	"host_ipv6_address":           {kind: 's'},
	// 浏览器指纹
	"browser_fingerprint_enabled":     {kind: 'b'},
	"browser_fingerprint_mode":        {kind: 's'},
	"browser_fingerprint_preset":      {kind: 's'},
	"browser_fingerprint_custom":      {kind: 's'},
	"browser_fingerprint_tls_mode":    {kind: 's'},
	"browser_fingerprint_tls_profile": {kind: 's'},
	"browser_fingerprint_tls_min":     {kind: 'i', min: 0},
	"browser_fingerprint_tls_max":     {kind: 'i', min: 0},
	"browser_fingerprint_locale":      {kind: 's'},
	// 字符串列表项。
	"custom_bg_presets":            {kind: 'l'},
	"browser_fingerprint_tls_pool": {kind: 'l'},
}

func (adm *AdminHandler) adminGetSettings(w http.ResponseWriter, r *http.Request) {
	exchangeSettings := config.Exchange(adm.cfg)
	race := adm.cfg.ExpressRaceSettings()
	subSettings := config.Subscription(adm.cfg)
	forcedTool := adm.cfg.ForcedToolSettings()
	curAdminPath := strings.TrimPrefix(adminBaseFrom(r), "/")
	if curAdminPath == "" {
		curAdminPath = config.AdminPath(adm.cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": map[string]any{
		"admin_path":                         curAdminPath,
		"personal_gateway_enabled":           adm.cfg.PersonalGatewayEnabled(),
		"personal_send_priority_headers":     adm.cfg.PersonalSendPriorityHeaders(),
		"personal_project_rotation":          adm.cfg.PersonalProjectRotation(),
		"public_service":                     publicServiceSettingsView(adm.cfg, r),
		"model_prices":                       config.ModelPrices(adm.cfg),
		"usd_to_cny":                         exchangeSettings.USDToCNY,
		"exchange_rate_auto_update":          exchangeSettings.AutoUpdate,
		"exchange_rate_date":                 exchangeSettings.Date,
		"exchange_rate_updated_at":           exchangeSettings.UpdatedAt,
		"exchange_rate_source":               exchangeSettings.Source,
		"max_spill_mb":                       adm.cfg.MaxSpillMB(),
		"max_request_mb":                     adm.cfg.MaxRequestMB(),
		"force_max_output_tokens":            adm.cfg.ForceMaxOutputTokens(),
		"force_return_thoughts":              adm.cfg.ForceReturnThoughts(),
		"strip_trailing_thoughts":            adm.cfg.StripTrailingThoughts(),
		"non_stream_mode":                    adm.cfg.NonStreamMode(),
		"error_response_mode":                adm.cfg.ErrorResponseMode(),
		"keyword_block_enabled":              adm.cfg.KeywordBlockEnabled(),
		"keyword_block_rules":                adm.cfg.KeywordBlockRules(),
		"keyword_block_mode":                 adm.cfg.KeywordBlockMode(),
		"keyword_block_message":              adm.cfg.KeywordBlockMessage(),
		"max_input_tokens":                   adm.cfg.MaxInputTokens(),
		"max_input_chars":                    adm.cfg.MaxInputChars(),
		"max_input_mode":                     adm.cfg.MaxInputMode(),
		"max_input_message":                  adm.cfg.MaxInputMessage(),
		"max_duration_seconds":               adm.cfg.MaxDurationSeconds(),
		"max_duration_mode":                  adm.cfg.MaxDurationMode(),
		"max_duration_notice":                adm.cfg.MaxDurationNotice(),
		"unsupported_thinking_policy":        adm.cfg.UnsupportedThinkingPolicy(),
		"mixed_tools_policy":                 adm.cfg.MixedToolsPolicy(),
		"anti_truncate_other_tools_policy":   adm.cfg.AntiTruncateOtherToolsPolicy(),
		"inject_stream_tool_args":            adm.cfg.InjectStreamToolArgs(),
		"force_convert_trailing_system":      adm.cfg.ForceConvertTrailingSystem(),
		"takeover_mode":                      adm.cfg.TakeoverModeSettings(),
		"safety_settings_mode":               adm.cfg.SafetySettingsMode(),
		"safety_settings":                   adm.cfg.SafetySettings(),
		"forced_tool_name":                  forcedTool.Name,
		"forced_tool_random_suffix":         forcedTool.RandomSuffix,
		"forced_tool_prompt_enabled":        forcedTool.PromptEnabled,
		"forced_tool_prompt":                forcedTool.Prompt,
		"forced_tool_description":           forcedTool.Description,
		"max_concurrent":                     adm.cfg.MaxConcurrent(),
		"public_pause_when_unfocused":        config.PublicPauseWhenUnfocused(adm.cfg),
		"subscription_auto_refresh":          subSettings.AutoRefresh,
		"subscription_daily_time":            subSettings.DailyTime,
		"subscription_daily_times":           nonNilSlice(subSettings.DailyTimes),
		"subscription_enable_and_test":       subSettings.EnableAndTest,
		"probe_delete_threshold":             subSettings.DeleteThreshold,
		"probe_delete_mode":                  subSettings.DeleteMode,
		"public_table_layout":                config.PublicTableLayout(adm.cfg),
		"public_node_name_filter":            config.PublicNodeNameFilter(adm.cfg),
		"public_credential_notice":           config.PublicCredentialNotice(adm.cfg),
		"public_lobby_notice":                config.PublicLobbyNotice(adm.cfg),
		"public_lobby_notice_enabled":        config.PublicLobbyNoticeEnabled(adm.cfg),
		"public_active_fields":               config.PublicFields(adm.cfg, true),
		"public_history_fields":              config.PublicFields(adm.cfg, false),
		"background_image":                   privateBackground(r, adm.cfg.BackgroundImage()),
		"background_display":                 adminBackgroundCSS(adm.cfg, r),
		"font_size":                          adm.cfg.FontSize(),
		"font_color_type":                    adm.cfg.FontColorType(),
		"font_color":                         adm.cfg.FontColor(),
		"custom_bg_presets":                  nonNilSlice(privateBackgrounds(r, adm.cfg.CustomBgPresets())),
		"veil_opacity":                       adm.cfg.VeilOpacity(),
		"card_opacity":                       adm.cfg.CardOpacity(),
		"glass_blur":                         adm.cfg.GlassBlur(),
		"bg_brightness":                      adm.cfg.BgBrightness(),
		"bg_saturate":                        adm.cfg.BgSaturate(),
		"bg_blur":                            adm.cfg.BgBlur(),
		"bg_zoom":                            adm.cfg.BgZoom(),
		"bg_offset_x":                        adm.cfg.BgOffsetX(),
		"bg_offset_y":                        adm.cfg.BgOffsetY(),
		"bg_size":                            adm.cfg.BgSize(),
		"bg_position_x":                      adm.cfg.BgPositionX(),
		"bg_position":                        adm.cfg.BgPosition(),
		"bg_focus_x":                         adm.cfg.BgFocusX(),
		"bg_focus_y":                         adm.cfg.BgFocusY(),
		"mobile_bg_custom":                   adm.cfg.MobileBgCustom(),
		"mobile_bg_size":                     adm.cfg.MobileBgSize(),
		"mobile_bg_focus_x":                  adm.cfg.MobileBgFocusX(),
		"mobile_bg_focus_y":                  adm.cfg.MobileBgFocusY(),
		"mobile_bg_zoom":                     adm.cfg.MobileBgZoom(),
		"mobile_bg_offset_x":                 adm.cfg.MobileBgOffsetX(),
		"mobile_bg_offset_y":                 adm.cfg.MobileBgOffsetY(),
		"card_radius":                        adm.cfg.CardRadius(),
		"debug_mode":                         adm.cfg.DebugMode(),
		"default_image_size":                 adm.cfg.DefaultImageSize(),
		"default_thinking_level":             adm.cfg.DefaultThinkingLevel(),
		"default_response_modalities":        adm.cfg.DefaultResponseModalities(),
		"winner_timeout_seconds":             adm.cfg.WinnerTimeoutSeconds(),
		"express_race_mode":                  race.Mode,
		"request_total_timeout_seconds":      adm.cfg.RequestTotalTimeoutSeconds(),
		"stream_heartbeat_seconds":           adm.cfg.StreamHeartbeatSeconds(),
		"admin_api_log_enabled":              adm.cfg.AdminAPILogEnabled(),
		"force_node_ipv6":                    adm.cfg.ForceNodeIPv6(),
		"host_ipv6_interface":                adm.cfg.HostIPv6Interface(),
		"host_ipv6_address":                  adm.cfg.HostIPv6Address(),
		"history_retention_days":             adm.cfg.HistoryRetentionDays(),
		"timezone":                           adm.cfg.Timezone(),
		"timezone_label":                     tz.OffsetLabel(tz.Now()),
		"runtime_log_retention_days":         adm.cfg.RuntimeLogRetentionDays(),
		"http_log_enabled":                   adm.cfg.HTTPLogEnabled(),
		"http_log_include_probe":             adm.cfg.HTTPLogIncludeProbe(),
		"http_log_redact_sensitive":          adm.cfg.HTTPLogRedactSensitive(),
		"http_log_retention_days":            adm.cfg.HTTPLogRetentionDays(),
		"http_log_body_cap_kb":               adm.cfg.HTTPLogBodyCapKB(),
		"failure_diagnostic_retention_days":  adm.cfg.FailureDiagnosticRetentionDays(),
		"failure_diagnostic_max_kb":          adm.cfg.FailureDiagnosticMaxKB(),
		"browser_fingerprint_enabled":        adm.cfg.BrowserFingerprintEnabled(),
		"browser_fingerprint_mode":           adm.cfg.BrowserFingerprintMode(),
		"browser_fingerprint_preset":         adm.cfg.BrowserFingerprintPreset(),
		"browser_fingerprint_custom":         adm.cfg.BrowserFingerprintCustom(),
		"browser_fingerprint_tls_mode":       adm.cfg.BrowserFingerprintTLSMode(),
		"browser_fingerprint_tls_profile":    adm.cfg.BrowserFingerprintTLSProfile(),
		"browser_fingerprint_tls_min":        adm.cfg.BrowserFingerprintTLSMin(),
		"browser_fingerprint_tls_max":        adm.cfg.BrowserFingerprintTLSMax(),
		"browser_fingerprint_tls_pool":       nonNilSlice(adm.cfg.BrowserFingerprintTLSPool()),
		"browser_fingerprint_locale":         adm.cfg.BrowserFingerprintLocale(),
		"health_disable_threshold":           adm.cfg.HealthDisableThreshold(),
		"batch_test_concurrency":             adm.cfg.BatchTestSettings().Concurrency,
		"batch_test_connect_timeout_seconds": adm.cfg.BatchTestSettings().ConnectTimeoutSeconds,
		"batch_test_timeout_seconds":         adm.cfg.BatchTestSettings().TimeoutSeconds,
	}, "takeover_mode_recommended": config.RecommendedTakeoverModeSettings()})
}

func (adm *AdminHandler) adminPutSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings map[string]any `json:"settings"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	updates := map[string]any{}

	for k, v := range body.Settings {
		if k == "public_service.mode" || k == "public_service.project_rotation" {
			s, ok := v.(string)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr(k+" 需要字符串类型"))
				return
			}
			updates[k] = s
			continue
		}
		if k == "public_service.status_success_rate_include_canceled" {
			b, ok := v.(bool)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr(k+" 必须是布尔值"))
				return
			}
			updates[k] = b
			continue
		}
		spec, allowed := adminSettingSpecs[k]
		if !allowed {
			continue // 白名单外静默忽略
		}
		switch spec.kind {
		case 'u':
			ps, err := parsePublicServiceSettingsInput(v, config.Load().PublicService)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates[k] = ps
		case 't':
			layout, err := config.ParsePublicTableLayout(v)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates[k] = layout
		case 'f':
			if v == nil {
				updates[k] = nil
				continue
			}
			n, ok := v.(float64)
			if !ok || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				writeJSON(w, http.StatusBadRequest, adminErr("汇率必须是正数；留空表示未设置"))
				return
			}
			updates[k] = n
		case 'p':
			prices, err := config.ParseModelPrices(v)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates[k] = prices
		case 'm':
			safetyMap, err := config.ParseSafetySettingsInput(v)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates[k] = safetyMap
		case 'k':
			tm, err := config.ParseTakeoverModeSettingsInput(v, config.Load().TakeoverMode)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates[k] = tm
		case 'd':
			f, ok := v.(float64)
			if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是数字"))
				return
			}
			if f < spec.minF {
				writeJSON(w, http.StatusBadRequest,
					adminErr("设置项 "+k+" 不能小于 "+strconv.FormatFloat(spec.minF, 'f', -1, 64)))
				return
			}
			if f > spec.maxF {
				writeJSON(w, http.StatusBadRequest,
					adminErr("设置项 "+k+" 不能大于 "+strconv.FormatFloat(spec.maxF, 'f', -1, 64)))
				return
			}
			updates[k] = config.RoundTo1Decimal(f)
		case 'i':
			f, ok := v.(float64)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是数字"))
				return
			}
			if math.Trunc(f) != f || math.IsInf(f, 0) || f >= float64(int(^uint(0)>>1)) || f < float64(-int(^uint(0)>>1)-1) {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是整数"))
				return
			}
			n := int(f)
			if n < spec.min {
				writeJSON(w, http.StatusBadRequest,
					adminErr("设置项 "+k+" 不能小于 "+strconv.Itoa(spec.min)))
				return
			}
			if spec.max > 0 && n > spec.max {
				writeJSON(w, http.StatusBadRequest,
					adminErr("设置项 "+k+" 不能大于 "+strconv.Itoa(spec.max)))
				return
			}
			updates[k] = n
		case 'b':
			b, ok := v.(bool)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是布尔值"))
				return
			}
			updates[k] = b
		case 'l':
			list, ok := v.([]any)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是字符串数组"))
				return
			}
			if k == "public_active_fields" || k == "public_history_fields" {
				fields := []string{}
				seen := map[string]bool{}
				for _, entry := range list {
					id, ok := entry.(string)
					if !ok || !config.ValidPublicField(k == "public_active_fields", id) {
						writeJSON(w, 400, adminErr("公开统计字段包含无效或未开放的列名"))
						return
					}
					if !seen[id] {
						seen[id] = true
						fields = append(fields, id)
					}
				}
				updates[k] = fields
			} else if k == "subscription_daily_times" {
				times, err := parseStrictSubscriptionDailyTimes(list)
				if err != nil {
					writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
					return
				}
				updates[k] = times
			} else {
				updates[k] = normalizeModelListInput(list)
			}
		default: // 's'
			s, ok := v.(string)
			if !ok {
				writeJSON(w, http.StatusBadRequest, adminErr("设置项 "+k+" 必须是字符串"))
				return
			}
			updates[k] = s
		}
	}

	if rawTZ, ok := updates["timezone"].(string); ok {
		_, canonicalTZ, err := tz.Validate(rawTZ)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("系统时区无效："+err.Error()))
			return
		}
		updates["timezone"] = canonicalTZ
	}
	if maxKB, ok := updates["failure_diagnostic_max_kb"].(int); ok {
		if maxKB != 0 && (maxKB < config.MinFailureDiagnosticMaxKB || maxKB > config.MaxFailureDiagnosticMaxKB) {
			writeJSON(w, http.StatusBadRequest, adminErr("单条失败诊断体积上限须为 0（不限制）或 16–1024 KB"))
			return
		}
	}

	if s, ok := updates["browser_fingerprint_custom"]; ok {
		if _, err := fingerprint.ParseCustom(s.(string)); err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("自定义浏览器指纹格式无效: "+err.Error()))
			return
		}
	}

	if rawMode, ok := updates["express_race_mode"].(string); ok {
		normMode := strings.ToLower(strings.TrimSpace(rawMode))
		if normMode != "direct" && normMode != "proxy" {
			writeJSON(w, http.StatusBadRequest, adminErr("个人服务出站网络方式必须是 direct 或 proxy"))
			return
		}
		updates["express_race_mode"] = normMode
	}
	if rawPersonalRot, ok := updates["personal_project_rotation"].(string); ok {
		trimmedRot := strings.ToLower(strings.TrimSpace(rawPersonalRot))
		if !config.ValidProjectRotation(trimmedRot) {
			writeJSON(w, http.StatusBadRequest, adminErr("个人服务项目轮询方式仅支持 random_start、random、sequential 或 continue"))
			return
		}
		updates["personal_project_rotation"] = config.NormalizeProjectRotation(trimmedRot)
	}
	if rawPubMode, ok := updates["public_service.mode"].(string); ok {
		trimmedPubMode := strings.ToLower(strings.TrimSpace(rawPubMode))
		if trimmedPubMode != "" && !config.ValidPublicServiceMode(trimmedPubMode) {
			writeJSON(w, http.StatusBadRequest, adminErr("公共服务出站方式仅支持 proxy 或 direct"))
			return
		}
		normPubMode := config.NormalizePublicServiceMode(trimmedPubMode)
		if existingPS, hasPS := updates["public_service"].(config.PublicServiceSettings); hasPS {
			existingPS.Mode = normPubMode
			updates["public_service"] = existingPS
		} else {
			ps, err := parsePublicServiceSettingsInput(map[string]any{"mode": normPubMode}, config.Load().PublicService)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates["public_service"] = ps
		}
		delete(updates, "public_service.mode")
	}
	if rawPubRot, ok := updates["public_service.project_rotation"].(string); ok {
		trimmedPubRot := strings.ToLower(strings.TrimSpace(rawPubRot))
		if trimmedPubRot != "" && !config.ValidProjectRotation(trimmedPubRot) {
			writeJSON(w, http.StatusBadRequest, adminErr("公共服务项目轮询方式仅支持 random_start、random、sequential 或 continue"))
			return
		}
		normPubRot := config.NormalizeProjectRotation(trimmedPubRot)
		if existingPS, hasPS := updates["public_service"].(config.PublicServiceSettings); hasPS {
			existingPS.ProjectRotation = normPubRot
			updates["public_service"] = existingPS
		} else {
			ps, err := parsePublicServiceSettingsInput(map[string]any{"project_rotation": normPubRot}, config.Load().PublicService)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates["public_service"] = ps
		}
		delete(updates, "public_service.project_rotation")
	}
	if srIncCanceled, ok := updates["public_service.status_success_rate_include_canceled"].(bool); ok {
		if existingPS, hasPS := updates["public_service"].(config.PublicServiceSettings); hasPS {
			existingPS.StatusSuccessRateIncludeCanceled = config.BoolPtr(srIncCanceled)
			updates["public_service"] = existingPS
		} else {
			ps, err := parsePublicServiceSettingsInput(map[string]any{"status_success_rate_include_canceled": srIncCanceled}, config.Load().PublicService)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
				return
			}
			updates["public_service"] = ps
		}
		delete(updates, "public_service.status_success_rate_include_canceled")
	}
	oldAdminBase := adminBaseFrom(r)
	var rotatedAdminBase string
	if rawAdminPath, hasAdminPath := updates["admin_path"].(string); hasAdminPath {
		nextAdminPath := strings.TrimSpace(rawAdminPath)
		if !config.ValidAdminPath(nextAdminPath) {
			writeJSON(w, http.StatusBadRequest, adminErr("管理后台路径必须为 16 位英文字母或数字"))
			return
		}
		if adm.cfg != nil && nextAdminPath == adm.cfg.ExpressSettings().PrivatePath {
			writeJSON(w, http.StatusBadRequest, adminErr("管理后台路径不能与私用代理入口路径相同"))
			return
		}
		updates["admin_path"] = nextAdminPath
		if oldAdminBase != "/"+nextAdminPath {
			rotatedAdminBase = "/" + nextAdminPath
		}
	}
	if mode, ok := updates["probe_delete_mode"].(string); ok && mode != "total" && mode != "consecutive" {
		writeJSON(w, http.StatusBadRequest, adminErr("测速失败删除口径必须为 total 或 consecutive"))
		return
	}
	if rawSize, ok := updates["bg_size"].(string); ok {
		normSize := strings.ToLower(strings.TrimSpace(rawSize))
		if normSize != "cover" && normSize != "contain" {
			writeJSON(w, http.StatusBadRequest, adminErr("背景缩放模式必须为 cover 或 contain"))
			return
		}
		updates["bg_size"] = normSize
	}
	if rawMobSize, ok := updates["mobile_bg_size"].(string); ok {
		normMobSize := strings.ToLower(strings.TrimSpace(rawMobSize))
		if normMobSize != "cover" && normMobSize != "contain" {
			writeJSON(w, http.StatusBadRequest, adminErr("窄屏背景缩放模式必须为 cover 或 contain"))
			return
		}
		updates["mobile_bg_size"] = normMobSize
	}
	if rawSafetyMode, ok := updates["safety_settings_mode"].(string); ok {
		if !config.ValidSafetySettingsMode(rawSafetyMode) {
			writeJSON(w, http.StatusBadRequest, adminErr("safety_settings_mode 仅支持 replace 或 merge"))
			return
		}
		updates["safety_settings_mode"] = config.NormalizeSafetySettingsMode(rawSafetyMode)
	}
	if rawNSM, ok := updates["non_stream_mode"].(string); ok {
		if !config.ValidNonStreamMode(rawNSM) {
			writeJSON(w, http.StatusBadRequest, adminErr("non_stream_mode 仅支持 off、upstream_stream、fake_stream 或 stream"))
			return
		}
		updates["non_stream_mode"] = config.NormalizeNonStreamMode(rawNSM)
	}
	if rawERM, ok := updates["error_response_mode"].(string); ok {
		if !config.ValidErrorResponseMode(rawERM) {
			writeJSON(w, http.StatusBadRequest, adminErr("error_response_mode 仅支持 standard、auth_chat_reply 或 chat_reply"))
			return
		}
		updates["error_response_mode"] = config.NormalizeErrorResponseMode(rawERM)
	}
	if rawKBM, ok := updates["keyword_block_mode"].(string); ok {
		if !config.ValidInterceptMode(rawKBM) {
			writeJSON(w, http.StatusBadRequest, adminErr("keyword_block_mode 仅支持 standard 或 chat_reply"))
			return
		}
		updates["keyword_block_mode"] = config.NormalizeInterceptMode(rawKBM)
	}
	if rawKBR, ok := updates["keyword_block_rules"].(string); ok {
		updates["keyword_block_rules"] = config.NormalizeKeywordBlockRules(rawKBR)
	}
	if rawMIM, ok := updates["max_input_mode"].(string); ok {
		if !config.ValidInterceptMode(rawMIM) {
			writeJSON(w, http.StatusBadRequest, adminErr("max_input_mode 仅支持 standard 或 chat_reply"))
			return
		}
		updates["max_input_mode"] = config.NormalizeInterceptMode(rawMIM)
	}
	if maxDur, ok := updates["max_duration_seconds"].(int); ok {
		if !config.ValidMaxDurationSeconds(maxDur) {
			writeJSON(w, http.StatusBadRequest, adminErr("max_duration_seconds 须为 0（关闭）或 10–3600 秒"))
			return
		}
	}
	if rawMDM, ok := updates["max_duration_mode"].(string); ok {
		if !config.ValidMaxDurationMode(rawMDM) {
			writeJSON(w, http.StatusBadRequest, adminErr("max_duration_mode 仅支持 standard、chat_reply_if_output 或 chat_reply"))
			return
		}
		updates["max_duration_mode"] = config.NormalizeMaxDurationMode(rawMDM)
	}
	if rawUTP, ok := updates["unsupported_thinking_policy"].(string); ok {
		if !config.ValidUnsupportedThinkingPolicy(rawUTP) {
			writeJSON(w, http.StatusBadRequest, adminErr("unsupported_thinking_policy 仅支持 error、default 或 remove"))
			return
		}
		updates["unsupported_thinking_policy"] = config.NormalizeUnsupportedThinkingPolicy(rawUTP)
	}
	if rawMTP, ok := updates["mixed_tools_policy"].(string); ok {
		if !config.ValidMixedToolsPolicy(rawMTP) {
			writeJSON(w, http.StatusBadRequest, adminErr("mixed_tools_policy 仅支持 disable_stream_args、error、strip_builtin 或 strip_external"))
			return
		}
		updates["mixed_tools_policy"] = config.NormalizeMixedToolsPolicy(rawMTP)
	}
	if rawATP, ok := updates["anti_truncate_other_tools_policy"].(string); ok {
		if !config.ValidAntiTruncateOtherToolsPolicy(rawATP) {
			writeJSON(w, http.StatusBadRequest, adminErr("anti_truncate_other_tools_policy 仅支持 coexist、skip_inject、strip_other 或 error"))
			return
		}
		updates["anti_truncate_other_tools_policy"] = config.NormalizeAntiTruncateOtherToolsPolicy(rawATP)
	}
	if _, hasFTName := updates["forced_tool_name"]; hasFTName || updates["forced_tool_random_suffix"] != nil {
		candidate := config.DefaultForcedToolSettings()
		if adm.cfg != nil {
			candidate = adm.cfg.ForcedToolSettings()
		}
		if rawName, ok := updates["forced_tool_name"].(string); ok {
			trimmed := strings.TrimSpace(rawName)
			candidate.Name = trimmed
			updates["forced_tool_name"] = trimmed
		}
		if rnd, ok := updates["forced_tool_random_suffix"].(bool); ok {
			candidate.RandomSuffix = rnd
		}
		if err := config.ValidateForcedToolSettings(candidate); err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
			return
		}
	}
	if rawPosX, ok := updates["bg_position_x"].(string); ok {
		normPosX := strings.ToLower(strings.TrimSpace(rawPosX))
		if normPosX != "left" && normPosX != "center" && normPosX != "right" {
			writeJSON(w, http.StatusBadRequest, adminErr("背景水平对齐位置必须为 left、center 或 right"))
			return
		}
		updates["bg_position_x"] = normPosX
		if _, hasFocusX := updates["bg_focus_x"]; !hasFocusX {
			updates["bg_focus_x"] = config.BgPositionXToFocus(normPosX)
		}
	} else if focusX, ok := updates["bg_focus_x"].(float64); ok {
		updates["bg_position_x"] = config.BgFocusToPositionX(focusX)
	}
	if rawPos, ok := updates["bg_position"].(string); ok {
		normPos := strings.ToLower(strings.TrimSpace(rawPos))
		if normPos != "center" && normPos != "top" && normPos != "bottom" {
			writeJSON(w, http.StatusBadRequest, adminErr("背景对齐位置必须为 center、top 或 bottom"))
			return
		}
		updates["bg_position"] = normPos
		if _, hasFocusY := updates["bg_focus_y"]; !hasFocusY {
			updates["bg_focus_y"] = config.BgPositionToFocus(normPos)
		}
	} else if focusY, ok := updates["bg_focus_y"].(float64); ok {
		updates["bg_position"] = config.BgFocusToPosition(focusY)
	}
	if dailyTime, ok := updates["subscription_daily_time"].(string); ok {
		trimmedDaily := strings.TrimSpace(dailyTime)
		if !config.ValidSubscriptionDailyTime(trimmedDaily) {
			writeJSON(w, http.StatusBadRequest, adminErr("订阅拉取时间须为 HH:MM（00:00 至 23:59）"))
			return
		}
		updates["subscription_daily_time"] = trimmedDaily
		if _, hasMulti := updates["subscription_daily_times"]; !hasMulti {
			updates["subscription_daily_times"] = []string{trimmedDaily}
		}
	}
	if multiTimes, ok := updates["subscription_daily_times"].([]string); ok && len(multiTimes) > 0 {
		updates["subscription_daily_time"] = multiTimes[0]
	}
	if value, ok := updates["background_image"].(string); ok {
		if isDisplayBackgroundCSS(value) {
			delete(updates, "background_image")
		} else {
			updates["background_image"] = canonicalPrivateBackground(r, value)
		}
	}
	if rate, changed := updates["usd_to_cny"]; changed {
		updates["exchange_rate_date"] = ""
		updates["exchange_rate_source"] = "manual"
		updates["exchange_rate_updated_at"] = time.Now().Unix()
		if rate == nil {
			updates["exchange_rate_source"] = ""
			updates["exchange_rate_updated_at"] = 0
		}
	}
	if err := config.WriteSettings(updates); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存设置失败"))
		return
	}

	ApplyRuntimeHotSettings(adm.cfg)
	if nextTZ, changed := updates["timezone"].(string); changed {
		if _, _, err := tz.Set(nextTZ); err != nil {
			log.Printf("[Admin] 应用系统时区配置失败: %v", err)
		}
		// tz.Set 生效后再次广播配置变更并主动唤醒订阅调度协程，消除 WriteSettings 先唤醒导致的竞态窗口。
		config.InvalidateCache()
		adm.notifySubscriptionSchedule()
	}
	if setter, ok := adm.deps.Log.(interface{ SetRetentionDays(int) }); ok {
		days := adm.cfg.RuntimeLogRetentionDays()
		if v, changed := updates["runtime_log_retention_days"].(int); changed {
			days = v
		}
		setter.SetRetentionDays(days)
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}
	if enabled, changed := updates["subscription_auto_refresh"].(bool); changed && !enabled {
		adm.cancelAutomaticSubscription()
	}
	if rotatedAdminBase != "" {
		if tok := adminTokenFromRequest(r); checkAdminToken(tok) {
			http.SetCookie(w, &http.Cookie{
				Name:     adminCookieName,
				Value:    tok,
				Path:     rotatedAdminBase + "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
				Secure:   isHTTPSRequest(r),
				MaxAge:   int(adminSessionTTL / time.Second),
			})
		}
		if oldAdminBase != "" {
			setAdminSessionCookie(w, r, "", -1)
		}
		log.Printf("[Admin] 管理后台路径已更新为 %s/，当前登录会话已迁移", rotatedAdminBase)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"timezone":       tz.Name(),
		"timezone_label": tz.OffsetLabel(tz.Now()),
	})
}

func publicServiceSettingsView(cfg config.ConfigProvider, r *http.Request) map[string]any {
	eff := cfg.PublicService()
	raw := config.Load().PublicService
	subBool := func(ptr *bool, fallback bool) bool {
		if ptr != nil {
			return *ptr
		}
		return fallback
	}
	enabled := eff.Enabled
	expressOn := eff.ExpressGatewayEnabled
	statusOn := eff.StatusPageEnabled
	personalOn := eff.PersonalStatsEnabled
	credOn := eff.CredentialsPageEnabled
	nickOn := eff.NicknameBindingEnabled
	rootRedir := eff.RootRedirectToStatus
	srIncludeCanceled := eff.StatusSuccessRateIncludeCanceled
	daRaw := config.ResolveDiscordAuth(raw.DiscordAuth, true)
	if !enabled && raw.Enabled != nil && !*raw.Enabled {
		expressOn = subBool(raw.ExpressGatewayEnabled, true)
		statusOn = subBool(raw.StatusPageEnabled, true)
		personalOn = subBool(raw.PersonalStatsEnabled, true)
		credOn = subBool(raw.CredentialsPageEnabled, true)
		nickOn = subBool(raw.NicknameBindingEnabled, true)
		rootRedir = subBool(raw.RootRedirectToStatus, false)
		srIncludeCanceled = subBool(raw.StatusSuccessRateIncludeCanceled, true)
	}
	effRedirectURL := daRaw.EffectiveRedirectURL(eff.DefaultServerURL, requestOriginForNotice(r))
	discordView := map[string]any{
		"enabled":                     daRaw.Enabled,
		"client_id":                   daRaw.ClientID,
		"client_secret_configured":    daRaw.ClientSecretConfigured,
		"client_secret_mask":          config.MaskDiscordClientSecret(daRaw.ClientSecret),
		"redirect_url":                daRaw.RedirectURL,
		"effective_redirect_url":      effRedirectURL,
		"guild_id":                    daRaw.GuildID,
		"allowed_role_ids":            nonNilSlice(daRaw.AllowedRoleIDs),
		"role_match_mode":             daRaw.RoleMatchMode,
		"require_on_status_page":           daRaw.RequireOnStatusPage,
		"require_on_nickname_binding":      daRaw.RequireOnNicknameBinding,
		"show_header_when_unauthenticated": daRaw.ShowHeaderWhenUnauthenticated,
		"pass_ttl_days":                    daRaw.PassTTLDays,
		"session_ttl_days":            daRaw.SessionTTLDays,
		"allow_user_ids":              nonNilSlice(daRaw.AllowUserIDs),
		"outbound_mode":               daRaw.OutboundMode,
		"max_concurrent_per_user":     daRaw.MaxConcurrentPerUser,
		"max_projects_per_user":       daRaw.MaxProjectsPerUser,
		"custom_notice":               daRaw.CustomNotice,
		"pass_epoch":                  daRaw.PassEpoch,
	}
	return map[string]any{
		"enabled":                              enabled,
		"mode":                                 eff.Mode,
		"project_rotation":                     eff.ProjectRotation,
		"express_gateway_enabled":              expressOn,
		"status_page_enabled":                  statusOn,
		"personal_stats_enabled":               personalOn,
		"credentials_page_enabled":             credOn,
		"nickname_binding_enabled":             nickOn,
		"root_redirect_to_status":              rootRedir,
		"status_success_rate_include_canceled": srIncludeCanceled,
		"default_server_url":                   eff.DefaultServerURL,
		"public_key":                           eff.PublicKey,
		"discord_auth":                         discordView,
		"effective":                            eff,
	}
}

func parsePublicServiceSettingsInput(raw any, current config.PublicServiceSettings) (config.PublicServiceSettings, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return config.PublicServiceSettings{}, errors.New("设置项 public_service 必须是对象")
	}
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	privKey := strings.TrimSpace(current.PrivateKey)
	if !config.ValidPublicServicePrivateKey(privKey) {
		generated, _, err := config.GeneratePublicServiceKeyPair()
		if err != nil {
			return config.PublicServiceSettings{}, errors.New("生成公共服务加密密钥对失败")
		}
		privKey = generated
	}
	next := config.PublicServiceSettings{
		Enabled:                          cloneBool(current.Enabled),
		Mode:                             config.NormalizePublicServiceMode(current.Mode),
		ProjectRotation:                  config.NormalizeProjectRotation(current.ProjectRotation),
		ExpressGatewayEnabled:            cloneBool(current.ExpressGatewayEnabled),
		StatusPageEnabled:                cloneBool(current.StatusPageEnabled),
		PersonalStatsEnabled:             cloneBool(current.PersonalStatsEnabled),
		CredentialsPageEnabled:           cloneBool(current.CredentialsPageEnabled),
		NicknameBindingEnabled:           cloneBool(current.NicknameBindingEnabled),
		RootRedirectToStatus:             cloneBool(current.RootRedirectToStatus),
		StatusSuccessRateIncludeCanceled: cloneBool(current.StatusSuccessRateIncludeCanceled),
		DefaultServerURL:                 strings.TrimSpace(current.DefaultServerURL),
		PrivateKey:                       privKey,
		DiscordAuth:                      config.CloneDiscordAuthSettings(current.DiscordAuth),
	}
	if next.RootRedirectToStatus == nil {
		next.RootRedirectToStatus = config.BoolPtr(false)
	}
	readBool := func(key string) (bool, bool, error) {
		val, exists := m[key]
		if !exists {
			return false, false, nil
		}
		b, ok := val.(bool)
		if !ok {
			return false, false, errors.New("public_service." + key + " 必须是布尔值")
		}
		return b, true, nil
	}
	if v, ok, err := readBool("enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.Enabled = config.BoolPtr(v)
	}
	if val, exists := m["mode"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.PublicServiceSettings{}, errors.New("public_service.mode 需要字符串类型")
		}
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" && !config.ValidPublicServiceMode(trimmed) {
			return config.PublicServiceSettings{}, errors.New("公共服务出站方式仅支持 proxy 或 direct")
		}
		next.Mode = config.NormalizePublicServiceMode(trimmed)
	}
	if val, exists := m["project_rotation"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.PublicServiceSettings{}, errors.New("public_service.project_rotation 需要字符串类型")
		}
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" && !config.ValidProjectRotation(trimmed) {
			return config.PublicServiceSettings{}, errors.New("公共服务项目轮询方式仅支持 random_start、random、sequential 或 continue")
		}
		next.ProjectRotation = config.NormalizeProjectRotation(trimmed)
	}
	if v, ok, err := readBool("express_gateway_enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.ExpressGatewayEnabled = config.BoolPtr(v)
	}
	if v, ok, err := readBool("status_page_enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.StatusPageEnabled = config.BoolPtr(v)
	}
	if v, ok, err := readBool("personal_stats_enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.PersonalStatsEnabled = config.BoolPtr(v)
	}
	if v, ok, err := readBool("credentials_page_enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.CredentialsPageEnabled = config.BoolPtr(v)
	}
	if v, ok, err := readBool("nickname_binding_enabled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.NicknameBindingEnabled = config.BoolPtr(v)
	}
	if v, ok, err := readBool("root_redirect_to_status"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.RootRedirectToStatus = config.BoolPtr(v)
	}
	if v, ok, err := readBool("status_success_rate_include_canceled"); err != nil {
		return config.PublicServiceSettings{}, err
	} else if ok {
		next.StatusSuccessRateIncludeCanceled = config.BoolPtr(v)
	}
	if val, exists := m["default_server_url"]; exists {
		s, ok := val.(string)
		if !ok {
			return config.PublicServiceSettings{}, errors.New("public_service.default_server_url 需要字符串类型")
		}
		if containsControlChars(s) {
			return config.PublicServiceSettings{}, errors.New("public_service.default_server_url 不能包含控制字符")
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			u, err := url.Parse(trimmed)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
				return config.PublicServiceSettings{}, errors.New("public_service.default_server_url 须为合法的 http:// 或 https:// 根地址")
			}
			trimmed = strings.TrimRight(trimmed, "/")
		}
		next.DefaultServerURL = trimmed
	}
	if rawDA, exists := m["discord_auth"]; exists && rawDA != nil {
		parsedDA, err := parseDiscordAuthSettingsInput(rawDA, current.DiscordAuth)
		if err != nil {
			return config.PublicServiceSettings{}, err
		}
		next.DiscordAuth = parsedDA
	}
	return next, nil
}

func containsIllegalNoticeControlChars(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		if r == '\n' || r == '\r' || r == '\t' {
			return false
		}
		return r < 0x20 || r == 0x7f
	}) >= 0
}

func parseDiscordAuthSettingsInput(raw any, current config.DiscordAuthSettings) (config.DiscordAuthSettings, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return config.DiscordAuthSettings{}, errors.New("public_service.discord_auth 必须是对象")
	}
	next := config.CloneDiscordAuthSettings(current)
	if next.PassEpoch < config.DefaultDiscordPassEpoch {
		next.PassEpoch = config.DefaultDiscordPassEpoch
	}

	readBool := func(key string) (bool, bool, error) {
		val, exists := m[key]
		if !exists {
			return false, false, nil
		}
		b, ok := val.(bool)
		if !ok {
			return false, false, errors.New("discord_auth." + key + " 必须是布尔值")
		}
		return b, true, nil
	}
	readInt := func(key string, lo, hi int) (int, bool, error) {
		val, exists := m[key]
		if !exists {
			return 0, false, nil
		}
		f, ok := val.(float64)
		if !ok || math.Trunc(f) != f || math.IsInf(f, 0) || math.IsNaN(f) {
			return 0, false, errors.New("discord_auth." + key + " 必须是整数")
		}
		n := int(f)
		if n < lo {
			return 0, false, errors.New("discord_auth." + key + " 不能小于 " + strconv.Itoa(lo))
		}
		if hi > 0 && n > hi {
			return 0, false, errors.New("discord_auth." + key + " 不能大于 " + strconv.Itoa(hi))
		}
		return n, true, nil
	}
	readSnowflakeList := func(key string) ([]string, bool, error) {
		val, exists := m[key]
		if !exists {
			return nil, false, nil
		}
		if val == nil {
			return []string{}, true, nil
		}
		arr, ok := val.([]any)
		if !ok {
			return nil, false, errors.New("discord_auth." + key + " 必须是字符串数组")
		}
		rawItems := make([]string, 0, len(arr))
		for _, elem := range arr {
			s, ok := elem.(string)
			if !ok {
				return nil, false, errors.New("discord_auth." + key + " 元素必须是字符串")
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				continue
			}
			if !config.ValidDiscordSnowflake(trimmed) {
				return nil, false, errors.New("discord_auth." + key + " 包含无效的 Discord ID（须为 17–20 位纯数字）: " + trimmed)
			}
			rawItems = append(rawItems, trimmed)
		}
		return config.NormalizeDiscordIDList(rawItems), true, nil
	}

	if v, ok, err := readBool("enabled"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.Enabled = config.BoolPtr(v)
	}
	if val, exists := m["client_id"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.client_id 必须是字符串")
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !config.ValidDiscordSnowflake(trimmed) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.client_id 须为 17–20 位纯数字 Discord Application ID")
		}
		next.ClientID = trimmed
	}
	clearSecret := false
	if v, ok, err := readBool("clear_client_secret"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		clearSecret = v
	}
	if clearSecret {
		next.ClientSecret = ""
	} else if val, exists := m["client_secret"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.client_secret 必须是字符串")
		}
		if containsControlChars(s) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.client_secret 不能包含控制字符")
		}
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			next.ClientSecret = trimmed
		}
	}
	if val, exists := m["redirect_url"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.redirect_url 必须是字符串")
		}
		if containsControlChars(s) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.redirect_url 不能包含控制字符")
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			u, err := url.Parse(trimmed)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
				return config.DiscordAuthSettings{}, errors.New("discord_auth.redirect_url 须为合法的 http:// 或 https:// 回调地址")
			}
		}
		next.RedirectURL = trimmed
	}
	if val, exists := m["guild_id"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.guild_id 必须是字符串")
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !config.ValidDiscordSnowflake(trimmed) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.guild_id 须为 17–20 位纯数字服务器 ID")
		}
		next.GuildID = trimmed
	}
	if list, ok, err := readSnowflakeList("allowed_role_ids"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.AllowedRoleIDs = list
	}
	if val, exists := m["role_match_mode"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.role_match_mode 必须是字符串")
		}
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" && !config.ValidDiscordRoleMatchMode(trimmed) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.role_match_mode 仅支持 any 或 all")
		}
		next.RoleMatchMode = config.NormalizeDiscordRoleMatchMode(trimmed)
	}
	if v, ok, err := readBool("require_on_status_page"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.RequireOnStatusPage = config.BoolPtr(v)
	}
	if v, ok, err := readBool("require_on_nickname_binding"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.RequireOnNicknameBinding = config.BoolPtr(v)
	}
	if v, ok, err := readBool("show_header_when_unauthenticated"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.ShowHeaderWhenUnauthenticated = config.BoolPtr(v)
	}
	if n, ok, err := readInt("pass_ttl_days", 0, config.MaxDiscordPassTTLDays); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.PassTTLDays = config.IntPtr(n)
	}
	if n, ok, err := readInt("session_ttl_days", config.MinDiscordSessionTTLDays, config.MaxDiscordSessionTTLDays); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.SessionTTLDays = config.IntPtr(n)
	}
	if list, ok, err := readSnowflakeList("allow_user_ids"); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.AllowUserIDs = list
	}
	if val, exists := m["outbound_mode"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.outbound_mode 必须是字符串")
		}
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" && !config.ValidDiscordOutboundMode(trimmed) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.outbound_mode 仅支持 direct 或 proxy")
		}
		next.OutboundMode = config.NormalizeDiscordOutboundMode(trimmed)
	}
	if n, ok, err := readInt("max_concurrent_per_user", 0, 10000); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.MaxConcurrentPerUser = config.IntPtr(n)
	}
	if n, ok, err := readInt("max_projects_per_user", 0, 10000); err != nil {
		return config.DiscordAuthSettings{}, err
	} else if ok {
		next.MaxProjectsPerUser = config.IntPtr(n)
	}
	if val, exists := m["custom_notice"]; exists && val != nil {
		s, ok := val.(string)
		if !ok {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.custom_notice 必须是字符串")
		}
		if utf8.RuneCountInString(s) > 4000 || containsIllegalNoticeControlChars(s) {
			return config.DiscordAuthSettings{}, errors.New("discord_auth.custom_notice 不能超过 4000 字符或包含非法控制字符")
		}
		next.CustomNotice = strings.TrimSpace(s)
	}
	return next, nil
}

func (adm *AdminHandler) adminRotatePublicServiceKey(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	privStr, pubStr, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("生成新加密密钥对失败"))
		return
	}
	ps := config.Load().PublicService
	ps.PrivateKey = privStr
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存新加密密钥失败"))
		return
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "public_key": pubStr})
}

// ApplyRuntimeHotSettings 将支持热更新的配置项同步到运行时组件。
func ApplyRuntimeHotSettings(cfg config.ConfigProvider) {
	if _, _, err := tz.Set(cfg.Timezone()); err != nil {
		log.Printf("[Admin] 应用系统时区配置失败，保留当前配置: %v", err)
	}
	spool.SetMaxSpillBytes(config.BytesMB(cfg.MaxSpillMB()))
	stats.SetRetentionDays(cfg.HistoryRetentionDays())
	stats.SetHTTPLogEnabled(cfg.HTTPLogEnabled())
	stats.SetHTTPLogIncludeProbe(cfg.HTTPLogIncludeProbe())
	stats.SetHTTPLogRedactSensitive(cfg.HTTPLogRedactSensitive())
	stats.SetHTTPLogRetentionDays(cfg.HTTPLogRetentionDays())
	stats.SetFailureDiagnosticRetentionDays(cfg.FailureDiagnosticRetentionDays())
	stats.SetFailureDiagnosticMaxKB(cfg.FailureDiagnosticMaxKB())
	stats.SetHTTPLogBodyCapBytes(config.Multiply(cfg.HTTPLogBodyCapKB(), 1024))
	stats.SetPublicTrackingEnabled(cfg.PublicService().StatusPageEnabled)
	if _, err := fingerprint.Apply(FingerprintSelection(cfg)); err != nil {
		log.Printf("[Admin] 应用浏览器指纹配置失败，保留当前配置: %v", err)
	}
}

func normalizeModelListInput(list []any) []string {
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, item := range list {
		s := strings.TrimSpace(importer.ValueToString(item))
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func parseStrictSubscriptionDailyTimes(list []any) ([]string, error) {
	if len(list) == 0 {
		return nil, errors.New("每日订阅拉取时间列表不能为空")
	}
	raw := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, errors.New("订阅拉取时间须为 HH:MM 字符串（00:00 至 23:59）")
		}
		trimmed := strings.TrimSpace(s)
		if !config.ValidSubscriptionDailyTime(trimmed) {
			return nil, errors.New("订阅拉取时间须为 HH:MM（00:00 至 23:59）")
		}
		raw = append(raw, trimmed)
	}
	return config.NormalizeSubscriptionDailyTimes(raw, ""), nil
}
