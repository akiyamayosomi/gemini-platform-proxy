package config

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	NonStreamModeOff            = "off"
	NonStreamModeUpstreamStream = "upstream_stream"
	NonStreamModeFakeStream     = "fake_stream"
	NonStreamModeStream         = "stream"

	UnsupportedThinkingError   = "error"
	UnsupportedThinkingDefault = "default"
	UnsupportedThinkingRemove  = "remove"

	MixedToolsDisableStreamArgs = "disable_stream_args"
	MixedToolsError             = "error"
	MixedToolsStripBuiltin      = "strip_builtin"
	MixedToolsStripExternal     = "strip_external"

	AntiTruncateOtherToolsCoexist    = "coexist"
	AntiTruncateOtherToolsSkipInject = "skip_inject"
	AntiTruncateOtherToolsStripOther = "strip_other"
	AntiTruncateOtherToolsError      = "error"

	SearchGroundingKeep     = "keep"
	SearchGroundingForceOn  = "force_on"
	SearchGroundingForceOff = "force_off"

	PriorityHeadersKeep     = "keep"
	PriorityHeadersForceOn  = "force_on"
	PriorityHeadersForceOff = "force_off"

	ErrorResponseModeStandard      = "standard"
	ErrorResponseModeAuthChatReply = "auth_chat_reply"
	ErrorResponseModeChatReply     = "chat_reply"
	DefaultErrorResponseMode       = ErrorResponseModeStandard

	DefaultNonStreamMode              = NonStreamModeOff
	DefaultUnsupportedThinkingPolicy  = UnsupportedThinkingError
	DefaultMixedToolsPolicy           = MixedToolsDisableStreamArgs
	DefaultAntiTruncateOtherToolsMode = AntiTruncateOtherToolsCoexist
	DefaultInjectStreamToolArgs       = false
	DefaultForceConvertTrailingSystem = false
)

// TakeoverModeSettings 定义 /takeover-mode 接管模式独立生效的全套请求处理与容错策略。
type TakeoverModeSettings struct {
	// 组 1：输出、思考与流式
	ForceMaxOutputTokens       bool   `json:"force_max_output_tokens"`
	ForceReturnThoughts        bool   `json:"force_return_thoughts"`
	ForceReturnThoughtsGemini  bool   `json:"force_return_thoughts_gemini"`
	StripTrailingThoughts      bool   `json:"strip_trailing_thoughts"`
	DefaultThinkingLevel       string `json:"default_thinking_level"`
	ForceOverrideThinking      bool   `json:"force_override_thinking"`
	NonStreamMode              string `json:"non_stream_mode"`
	UnsupportedThinkingPolicy  string `json:"unsupported_thinking_policy"`
	IgnoreClientSamplingParams bool   `json:"ignore_client_sampling_params"`
	StripExplicitCache         bool   `json:"strip_explicit_cache"`

	// 组 2：工具与抗截断
	MixedToolsPolicy             string `json:"mixed_tools_policy"`
	AntiTruncateOtherToolsPolicy string `json:"anti_truncate_other_tools_policy"`
	InjectStreamToolArgs         bool   `json:"inject_stream_tool_args"`
	ForceAntiTruncate            bool   `json:"force_anti_truncate"`
	SearchGroundingMode          string `json:"search_grounding_mode"`
	StripExternalTools           bool   `json:"strip_external_tools"`
	StripStructuredOutput        bool   `json:"strip_structured_output"`

	// 组 3：安全过滤设置
	SafetySettingsMode string            `json:"safety_settings_mode"`
	SafetySettings     map[string]string `json:"safety_settings"`

	// 组 4：图像生成默认值
	DefaultImageSize          string `json:"default_image_size"`
	DefaultResponseModalities string `json:"default_response_modalities"`

	// 组 5：容错与调度接管
	ForceThoughtSignatureFallback bool   `json:"force_thought_signature_fallback"`
	ForceConvertTrailingPrefill   bool   `json:"force_convert_trailing_prefill"`
	ForceConvertTrailingSystem    bool   `json:"force_convert_trailing_system"`
	QueueTimeoutSeconds           int    `json:"queue_timeout_seconds"`
	PriorityHeadersMode           string `json:"priority_headers_mode"`
	ErrorResponseMode             string `json:"error_response_mode"`
}

// EffectiveRequestPolicy 汇总单次请求实际生效的策略视图，常规模式与接管模式共用同一结构。
type EffectiveRequestPolicy struct {
	TakeoverMode bool

	// 组 1：输出、思考与流式
	ForceMaxOutputTokens       bool
	ForceReturnThoughts        bool
	ForceReturnThoughtsGemini  bool
	StripTrailingThoughts      bool
	DefaultThinkingLevel       string
	ForceOverrideThinking      bool
	NonStreamMode              string
	UnsupportedThinkingPolicy  string
	IgnoreClientSamplingParams bool
	StripExplicitCache         bool

	// 组 2：工具与抗截断
	MixedToolsPolicy             string
	AntiTruncateOtherToolsPolicy string
	InjectStreamToolArgs         bool
	ForceAntiTruncate            bool
	SearchGroundingMode          string
	StripExternalTools           bool
	StripStructuredOutput        bool

	// 组 3：安全过滤设置
	SafetySettingsMode string
	SafetySettings     map[string]string

	// 组 4：图像生成默认值
	DefaultImageSize          string
	DefaultResponseModalities string

	// 组 5：容错与调度接管
	ForceThoughtSignatureFallback bool
	ForceConvertTrailingPrefill   bool
	ForceConvertTrailingSystem    bool
	QueueTimeoutSeconds           int
	PriorityHeadersMode           string
	ErrorResponseMode             string
}

func ValidNonStreamMode(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case NonStreamModeOff, NonStreamModeUpstreamStream, NonStreamModeFakeStream, NonStreamModeStream:
		return true
	default:
		return false
	}
}

func NormalizeNonStreamMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case NonStreamModeUpstreamStream:
		return NonStreamModeUpstreamStream
	case NonStreamModeFakeStream:
		return NonStreamModeFakeStream
	case NonStreamModeStream:
		return NonStreamModeStream
	default:
		return DefaultNonStreamMode
	}
}

func ValidUnsupportedThinkingPolicy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case UnsupportedThinkingError, UnsupportedThinkingDefault, UnsupportedThinkingRemove:
		return true
	default:
		return false
	}
}

func NormalizeUnsupportedThinkingPolicy(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case UnsupportedThinkingDefault:
		return UnsupportedThinkingDefault
	case UnsupportedThinkingRemove:
		return UnsupportedThinkingRemove
	default:
		return DefaultUnsupportedThinkingPolicy
	}
}

func ValidMixedToolsPolicy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case MixedToolsDisableStreamArgs, MixedToolsError, MixedToolsStripBuiltin, MixedToolsStripExternal:
		return true
	default:
		return false
	}
}

func NormalizeMixedToolsPolicy(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case MixedToolsError:
		return MixedToolsError
	case MixedToolsStripBuiltin:
		return MixedToolsStripBuiltin
	case MixedToolsStripExternal:
		return MixedToolsStripExternal
	default:
		return DefaultMixedToolsPolicy
	}
}

func ValidAntiTruncateOtherToolsPolicy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case AntiTruncateOtherToolsCoexist, AntiTruncateOtherToolsSkipInject, AntiTruncateOtherToolsStripOther, AntiTruncateOtherToolsError:
		return true
	default:
		return false
	}
}

func NormalizeAntiTruncateOtherToolsPolicy(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case AntiTruncateOtherToolsSkipInject:
		return AntiTruncateOtherToolsSkipInject
	case AntiTruncateOtherToolsStripOther:
		return AntiTruncateOtherToolsStripOther
	case AntiTruncateOtherToolsError:
		return AntiTruncateOtherToolsError
	default:
		return DefaultAntiTruncateOtherToolsMode
	}
}

func ValidSearchGroundingMode(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SearchGroundingKeep, SearchGroundingForceOn, SearchGroundingForceOff:
		return true
	default:
		return false
	}
}

func NormalizeSearchGroundingMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SearchGroundingForceOn:
		return SearchGroundingForceOn
	case SearchGroundingForceOff:
		return SearchGroundingForceOff
	default:
		return SearchGroundingKeep
	}
}

func ValidPriorityHeadersMode(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case PriorityHeadersKeep, PriorityHeadersForceOn, PriorityHeadersForceOff:
		return true
	default:
		return false
	}
}

func NormalizePriorityHeadersMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case PriorityHeadersForceOn:
		return PriorityHeadersForceOn
	case PriorityHeadersForceOff:
		return PriorityHeadersForceOff
	default:
		return PriorityHeadersKeep
	}
}

func ValidErrorResponseMode(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ErrorResponseModeStandard, ErrorResponseModeAuthChatReply, ErrorResponseModeChatReply:
		return true
	default:
		return false
	}
}

func NormalizeErrorResponseMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ErrorResponseModeAuthChatReply:
		return ErrorResponseModeAuthChatReply
	case ErrorResponseModeChatReply:
		return ErrorResponseModeChatReply
	default:
		return DefaultErrorResponseMode
	}
}

func ValidThinkingLevel(v string) bool {
	return normalizeThinkingLevel(v) != ""
}

func NormalizeThinkingLevel(v string) string {
	if norm := normalizeThinkingLevel(v); norm != "" {
		return norm
	}
	return "中"
}

func ValidImageSizeTier(v string) bool {
	return normalizeImageSizeTier(v) != ""
}

func NormalizeImageSizeTier(v string) string {
	if norm := normalizeImageSizeTier(v); norm != "" {
		return norm
	}
	return "4K"
}

func ValidResponseModalities(v string) bool {
	trimmed := strings.TrimSpace(v)
	return trimmed == "图文" || trimmed == "仅图片"
}

func NormalizeResponseModalities(v string) string {
	if strings.TrimSpace(v) == "仅图片" {
		return "仅图片"
	}
	return "图文"
}

// RecommendedTakeoverModeSettings 返回接管模式的推荐预设，兼顾高容错、防 524 超时与主流客户端兼容。
func RecommendedTakeoverModeSettings() TakeoverModeSettings {
	return TakeoverModeSettings{
		ForceMaxOutputTokens:          true,
		ForceReturnThoughts:           true,
		ForceReturnThoughtsGemini:     false,
		StripTrailingThoughts:         true,
		DefaultThinkingLevel:          "高",
		ForceOverrideThinking:         false,
		NonStreamMode:                 NonStreamModeUpstreamStream,
		UnsupportedThinkingPolicy:     UnsupportedThinkingDefault,
		IgnoreClientSamplingParams:    true,
		StripExplicitCache:            true,
		MixedToolsPolicy:              MixedToolsDisableStreamArgs,
		AntiTruncateOtherToolsPolicy:  AntiTruncateOtherToolsCoexist,
		InjectStreamToolArgs:          DefaultInjectStreamToolArgs,
		ForceAntiTruncate:             false,
		SearchGroundingMode:           SearchGroundingKeep,
		StripExternalTools:            false,
		StripStructuredOutput:         false,
		SafetySettingsMode:            SafetyModeReplace,
		SafetySettings:                DefaultSafetySettings(),
		DefaultImageSize:              "4K",
		DefaultResponseModalities:     "图文",
		ForceThoughtSignatureFallback: true,
		ForceConvertTrailingPrefill:   true,
		ForceConvertTrailingSystem:    DefaultForceConvertTrailingSystem,
		QueueTimeoutSeconds:           0,
		PriorityHeadersMode:           PriorityHeadersKeep,
		ErrorResponseMode:             ErrorResponseModeStandard,
	}
}

// DefaultTakeoverModeSettings 返回接管模式初始默认配置。
func DefaultTakeoverModeSettings() TakeoverModeSettings {
	return RecommendedTakeoverModeSettings()
}

func CloneTakeoverModeSettings(s TakeoverModeSettings) TakeoverModeSettings {
	out := s
	if s.SafetySettings != nil {
		out.SafetySettings = cloneStringMap(s.SafetySettings)
	}
	return out
}

func NormalizeTakeoverModeSettings(s TakeoverModeSettings) TakeoverModeSettings {
	out := CloneTakeoverModeSettings(s)
	if norm := normalizeThinkingLevel(out.DefaultThinkingLevel); norm != "" {
		out.DefaultThinkingLevel = norm
	} else {
		out.DefaultThinkingLevel = RecommendedTakeoverModeSettings().DefaultThinkingLevel
	}
	out.NonStreamMode = NormalizeNonStreamMode(out.NonStreamMode)
	out.UnsupportedThinkingPolicy = NormalizeUnsupportedThinkingPolicy(out.UnsupportedThinkingPolicy)
	out.MixedToolsPolicy = NormalizeMixedToolsPolicy(out.MixedToolsPolicy)
	out.AntiTruncateOtherToolsPolicy = NormalizeAntiTruncateOtherToolsPolicy(out.AntiTruncateOtherToolsPolicy)
	out.SearchGroundingMode = NormalizeSearchGroundingMode(out.SearchGroundingMode)
	out.SafetySettingsMode = NormalizeSafetySettingsMode(out.SafetySettingsMode)
	out.SafetySettings = NormalizeSafetySettingsMap(out.SafetySettings)
	if norm := normalizeImageSizeTier(out.DefaultImageSize); norm != "" {
		out.DefaultImageSize = norm
	} else {
		out.DefaultImageSize = "4K"
	}
	out.DefaultResponseModalities = NormalizeResponseModalities(out.DefaultResponseModalities)
	if out.QueueTimeoutSeconds < 0 {
		out.QueueTimeoutSeconds = 0
	}
	out.PriorityHeadersMode = NormalizePriorityHeadersMode(out.PriorityHeadersMode)
	out.ErrorResponseMode = NormalizeErrorResponseMode(out.ErrorResponseMode)
	return out
}

// ParseTakeoverModeSettingsInput 校验并合并管理后台提交的 takeover_mode 配置对象（支持全量或增量提交）。
func ParseTakeoverModeSettingsInput(raw any, current TakeoverModeSettings) (TakeoverModeSettings, error) {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return TakeoverModeSettings{}, fmt.Errorf("设置项 takeover_mode 必须是对象")
	}
	next := NormalizeTakeoverModeSettings(current)

	readBool := func(key string, dst *bool) error {
		val, exists := m[key]
		if !exists {
			return nil
		}
		b, ok := val.(bool)
		if !ok {
			return fmt.Errorf("takeover_mode.%s 必须是布尔值", key)
		}
		*dst = b
		return nil
	}
	readStr := func(key string) (string, bool, error) {
		val, exists := m[key]
		if !exists {
			return "", false, nil
		}
		s, ok := val.(string)
		if !ok {
			return "", false, fmt.Errorf("takeover_mode.%s 必须是字符串", key)
		}
		return s, true, nil
	}

	boolFields := []struct {
		key string
		dst *bool
	}{
		{"force_max_output_tokens", &next.ForceMaxOutputTokens},
		{"force_return_thoughts", &next.ForceReturnThoughts},
		{"force_return_thoughts_gemini", &next.ForceReturnThoughtsGemini},
		{"strip_trailing_thoughts", &next.StripTrailingThoughts},
		{"force_override_thinking", &next.ForceOverrideThinking},
		{"ignore_client_sampling_params", &next.IgnoreClientSamplingParams},
		{"strip_explicit_cache", &next.StripExplicitCache},
		{"inject_stream_tool_args", &next.InjectStreamToolArgs},
		{"force_anti_truncate", &next.ForceAntiTruncate},
		{"strip_external_tools", &next.StripExternalTools},
		{"strip_structured_output", &next.StripStructuredOutput},
		{"force_thought_signature_fallback", &next.ForceThoughtSignatureFallback},
		{"force_convert_trailing_prefill", &next.ForceConvertTrailingPrefill},
		{"force_convert_trailing_system", &next.ForceConvertTrailingSystem},
	}
	for _, bf := range boolFields {
		if err := readBool(bf.key, bf.dst); err != nil {
			return TakeoverModeSettings{}, err
		}
	}

	if s, ok, err := readStr("default_thinking_level"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidThinkingLevel(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.default_thinking_level 仅支持 自动、最低、低、中、高 或 超高")
		}
		next.DefaultThinkingLevel = NormalizeThinkingLevel(s)
	}
	if s, ok, err := readStr("non_stream_mode"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidNonStreamMode(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.non_stream_mode 仅支持 off、upstream_stream、fake_stream 或 stream")
		}
		next.NonStreamMode = NormalizeNonStreamMode(s)
	}
	if s, ok, err := readStr("unsupported_thinking_policy"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidUnsupportedThinkingPolicy(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.unsupported_thinking_policy 仅支持 error、default 或 remove")
		}
		next.UnsupportedThinkingPolicy = NormalizeUnsupportedThinkingPolicy(s)
	}
	if s, ok, err := readStr("mixed_tools_policy"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidMixedToolsPolicy(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.mixed_tools_policy 仅支持 disable_stream_args、error、strip_builtin 或 strip_external")
		}
		next.MixedToolsPolicy = NormalizeMixedToolsPolicy(s)
	}
	if s, ok, err := readStr("anti_truncate_other_tools_policy"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidAntiTruncateOtherToolsPolicy(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.anti_truncate_other_tools_policy 仅支持 coexist、skip_inject、strip_other 或 error")
		}
		next.AntiTruncateOtherToolsPolicy = NormalizeAntiTruncateOtherToolsPolicy(s)
	}
	if s, ok, err := readStr("search_grounding_mode"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidSearchGroundingMode(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.search_grounding_mode 仅支持 keep、force_on 或 force_off")
		}
		next.SearchGroundingMode = NormalizeSearchGroundingMode(s)
	}
	if s, ok, err := readStr("safety_settings_mode"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidSafetySettingsMode(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.safety_settings_mode 仅支持 replace 或 merge")
		}
		next.SafetySettingsMode = NormalizeSafetySettingsMode(s)
	}
	if rawSafety, exists := m["safety_settings"]; exists {
		parsed, err := ParseSafetySettingsInput(rawSafety)
		if err != nil {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.%s", err.Error())
		}
		next.SafetySettings = parsed
	}
	if s, ok, err := readStr("default_image_size"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidImageSizeTier(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.default_image_size 仅支持 512、1K、2K、4K 或 8K")
		}
		next.DefaultImageSize = NormalizeImageSizeTier(s)
	}
	if s, ok, err := readStr("default_response_modalities"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidResponseModalities(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.default_response_modalities 仅支持 图文 或 仅图片")
		}
		next.DefaultResponseModalities = NormalizeResponseModalities(s)
	}
	if val, exists := m["queue_timeout_seconds"]; exists {
		f, ok := val.(float64)
		if !ok {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.queue_timeout_seconds 必须是数字")
		}
		if math.Trunc(f) != f || math.IsInf(f, 0) || math.IsNaN(f) || f >= float64(int(^uint(0)>>1)) || f < float64(-int(^uint(0)>>1)-1) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.queue_timeout_seconds 必须是整数")
		}
		n := int(f)
		if n < 0 {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.queue_timeout_seconds 不能小于 %s", strconv.Itoa(0))
		}
		next.QueueTimeoutSeconds = n
	}
	if s, ok, err := readStr("priority_headers_mode"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidPriorityHeadersMode(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.priority_headers_mode 仅支持 keep、force_on 或 force_off")
		}
		next.PriorityHeadersMode = NormalizePriorityHeadersMode(s)
	}
	if s, ok, err := readStr("error_response_mode"); err != nil {
		return TakeoverModeSettings{}, err
	} else if ok {
		if !ValidErrorResponseMode(s) {
			return TakeoverModeSettings{}, fmt.Errorf("takeover_mode.error_response_mode 仅支持 standard、auth_chat_reply 或 chat_reply")
		}
		next.ErrorResponseMode = NormalizeErrorResponseMode(s)
	}

	return NormalizeTakeoverModeSettings(next), nil
}

func DefaultEffectiveRequestPolicy() EffectiveRequestPolicy {
	return EffectiveRequestPolicy{
		TakeoverMode:                 false,
		ForceMaxOutputTokens:         true,
		ForceReturnThoughts:          false,
		ForceReturnThoughtsGemini:    false,
		StripTrailingThoughts:        false,
		DefaultThinkingLevel:         "中",
		ForceOverrideThinking:        false,
		NonStreamMode:                DefaultNonStreamMode,
		UnsupportedThinkingPolicy:    DefaultUnsupportedThinkingPolicy,
		IgnoreClientSamplingParams:   false,
		StripExplicitCache:           false,
		MixedToolsPolicy:             DefaultMixedToolsPolicy,
		AntiTruncateOtherToolsPolicy: DefaultAntiTruncateOtherToolsMode,
		InjectStreamToolArgs:         DefaultInjectStreamToolArgs,
		ForceAntiTruncate:            false,
		SearchGroundingMode:          SearchGroundingKeep,
		StripExternalTools:           false,
		StripStructuredOutput:        false,
		SafetySettingsMode:           SafetyModeReplace,
		SafetySettings:               DefaultSafetySettings(),
		DefaultImageSize:             "4K",
		DefaultResponseModalities:    "图文",
		ForceThoughtSignatureFallback: false,
		ForceConvertTrailingPrefill:   false,
		ForceConvertTrailingSystem:    DefaultForceConvertTrailingSystem,
		QueueTimeoutSeconds:           0,
		PriorityHeadersMode:           PriorityHeadersKeep,
		ErrorResponseMode:             DefaultErrorResponseMode,
	}
}

func CloneEffectiveRequestPolicy(p EffectiveRequestPolicy) EffectiveRequestPolicy {
	out := p
	if p.SafetySettings != nil {
		out.SafetySettings = cloneStringMap(p.SafetySettings)
	}
	return out
}

func NormalizeEffectiveRequestPolicy(p EffectiveRequestPolicy) EffectiveRequestPolicy {
	out := CloneEffectiveRequestPolicy(p)
	if norm := normalizeThinkingLevel(out.DefaultThinkingLevel); norm != "" {
		out.DefaultThinkingLevel = norm
	} else if out.DefaultThinkingLevel != "" {
		out.DefaultThinkingLevel = "中"
	}
	out.NonStreamMode = NormalizeNonStreamMode(out.NonStreamMode)
	out.UnsupportedThinkingPolicy = NormalizeUnsupportedThinkingPolicy(out.UnsupportedThinkingPolicy)
	out.MixedToolsPolicy = NormalizeMixedToolsPolicy(out.MixedToolsPolicy)
	out.AntiTruncateOtherToolsPolicy = NormalizeAntiTruncateOtherToolsPolicy(out.AntiTruncateOtherToolsPolicy)
	out.SearchGroundingMode = NormalizeSearchGroundingMode(out.SearchGroundingMode)
	out.SafetySettingsMode = NormalizeSafetySettingsMode(out.SafetySettingsMode)
	out.SafetySettings = NormalizeSafetySettingsMap(out.SafetySettings)
	if out.DefaultImageSize != "" {
		if norm := normalizeImageSizeTier(out.DefaultImageSize); norm != "" {
			out.DefaultImageSize = norm
		} else {
			out.DefaultImageSize = "4K"
		}
	}
	if out.DefaultResponseModalities != "" {
		out.DefaultResponseModalities = NormalizeResponseModalities(out.DefaultResponseModalities)
	}
	if out.QueueTimeoutSeconds < 0 {
		out.QueueTimeoutSeconds = 0
	}
	out.PriorityHeadersMode = NormalizePriorityHeadersMode(out.PriorityHeadersMode)
	out.ErrorResponseMode = NormalizeErrorResponseMode(out.ErrorResponseMode)
	return out
}

func RegularRequestPolicyFromAppConfig(c *AppConfig) EffectiveRequestPolicy {
	if c == nil {
		return DefaultEffectiveRequestPolicy()
	}
	return NormalizeEffectiveRequestPolicy(EffectiveRequestPolicy{
		TakeoverMode:                  false,
		ForceMaxOutputTokens:          c.ForceMaxOutputTokens,
		ForceReturnThoughts:           c.ForceReturnThoughts,
		ForceReturnThoughtsGemini:     false,
		StripTrailingThoughts:         c.StripTrailingThoughts,
		DefaultThinkingLevel:          c.DefaultThinkingLevel,
		ForceOverrideThinking:         false,
		NonStreamMode:                 c.NonStreamMode,
		UnsupportedThinkingPolicy:     c.UnsupportedThinkingPolicy,
		IgnoreClientSamplingParams:    false,
		StripExplicitCache:            false,
		MixedToolsPolicy:              c.MixedToolsPolicy,
		AntiTruncateOtherToolsPolicy:  c.AntiTruncateOtherToolsPolicy,
		InjectStreamToolArgs:          c.InjectStreamToolArgs,
		ForceAntiTruncate:             false,
		SearchGroundingMode:           SearchGroundingKeep,
		StripExternalTools:            false,
		StripStructuredOutput:         false,
		SafetySettingsMode:            c.SafetySettingsMode,
		SafetySettings:                c.SafetySettings,
		DefaultImageSize:              c.DefaultImageSize,
		DefaultResponseModalities:     c.DefaultResponseModalities,
		ForceThoughtSignatureFallback: false,
		ForceConvertTrailingPrefill:   false,
		ForceConvertTrailingSystem:    c.ForceConvertTrailingSystem,
		QueueTimeoutSeconds:           0,
		PriorityHeadersMode:           PriorityHeadersKeep,
		ErrorResponseMode:             c.ErrorResponseMode,
	})
}

func TakeoverRequestPolicyFromSettings(s TakeoverModeSettings) EffectiveRequestPolicy {
	n := NormalizeTakeoverModeSettings(s)
	return EffectiveRequestPolicy{
		TakeoverMode:                  true,
		ForceMaxOutputTokens:          n.ForceMaxOutputTokens,
		ForceReturnThoughts:           n.ForceReturnThoughts,
		ForceReturnThoughtsGemini:     n.ForceReturnThoughtsGemini,
		StripTrailingThoughts:         n.StripTrailingThoughts,
		DefaultThinkingLevel:          n.DefaultThinkingLevel,
		ForceOverrideThinking:         n.ForceOverrideThinking,
		NonStreamMode:                 n.NonStreamMode,
		UnsupportedThinkingPolicy:     n.UnsupportedThinkingPolicy,
		IgnoreClientSamplingParams:    n.IgnoreClientSamplingParams,
		StripExplicitCache:            n.StripExplicitCache,
		MixedToolsPolicy:              n.MixedToolsPolicy,
		AntiTruncateOtherToolsPolicy:  n.AntiTruncateOtherToolsPolicy,
		InjectStreamToolArgs:          n.InjectStreamToolArgs,
		ForceAntiTruncate:             n.ForceAntiTruncate,
		SearchGroundingMode:           n.SearchGroundingMode,
		StripExternalTools:            n.StripExternalTools,
		StripStructuredOutput:         n.StripStructuredOutput,
		SafetySettingsMode:            n.SafetySettingsMode,
		SafetySettings:                cloneStringMap(n.SafetySettings),
		DefaultImageSize:              n.DefaultImageSize,
		DefaultResponseModalities:     n.DefaultResponseModalities,
		ForceThoughtSignatureFallback: n.ForceThoughtSignatureFallback,
		ForceConvertTrailingPrefill:   n.ForceConvertTrailingPrefill,
		ForceConvertTrailingSystem:    n.ForceConvertTrailingSystem,
		QueueTimeoutSeconds:           n.QueueTimeoutSeconds,
		PriorityHeadersMode:           n.PriorityHeadersMode,
		ErrorResponseMode:             n.ErrorResponseMode,
	}
}

func RegularRequestPolicy(cfg ConfigProvider) EffectiveRequestPolicy {
	if cfg == nil {
		return DefaultEffectiveRequestPolicy()
	}
	return NormalizeEffectiveRequestPolicy(EffectiveRequestPolicy{
		TakeoverMode:                  false,
		ForceMaxOutputTokens:          cfg.ForceMaxOutputTokens(),
		ForceReturnThoughts:           cfg.ForceReturnThoughts(),
		ForceReturnThoughtsGemini:     false,
		StripTrailingThoughts:         cfg.StripTrailingThoughts(),
		DefaultThinkingLevel:          cfg.DefaultThinkingLevel(),
		ForceOverrideThinking:         false,
		NonStreamMode:                 cfg.NonStreamMode(),
		UnsupportedThinkingPolicy:     cfg.UnsupportedThinkingPolicy(),
		IgnoreClientSamplingParams:    false,
		StripExplicitCache:            false,
		MixedToolsPolicy:              cfg.MixedToolsPolicy(),
		AntiTruncateOtherToolsPolicy:  cfg.AntiTruncateOtherToolsPolicy(),
		InjectStreamToolArgs:          cfg.InjectStreamToolArgs(),
		ForceAntiTruncate:             false,
		SearchGroundingMode:           SearchGroundingKeep,
		StripExternalTools:            false,
		StripStructuredOutput:         false,
		SafetySettingsMode:            cfg.SafetySettingsMode(),
		SafetySettings:                cfg.SafetySettings(),
		DefaultImageSize:              cfg.DefaultImageSize(),
		DefaultResponseModalities:     cfg.DefaultResponseModalities(),
		ForceThoughtSignatureFallback: false,
		ForceConvertTrailingPrefill:   false,
		ForceConvertTrailingSystem:    cfg.ForceConvertTrailingSystem(),
		QueueTimeoutSeconds:           0,
		PriorityHeadersMode:           PriorityHeadersKeep,
		ErrorResponseMode:             cfg.ErrorResponseMode(),
	})
}

func TakeoverRequestPolicy(cfg ConfigProvider) EffectiveRequestPolicy {
	if cfg == nil {
		return TakeoverRequestPolicyFromSettings(DefaultTakeoverModeSettings())
	}
	return TakeoverRequestPolicyFromSettings(cfg.TakeoverModeSettings())
}

// RequestPolicyFrom 返回给定 ConfigProvider 当前生效的请求策略（nil 安全）。
func RequestPolicyFrom(cfg ConfigProvider) EffectiveRequestPolicy {
	if cfg == nil {
		return DefaultEffectiveRequestPolicy()
	}
	return NormalizeEffectiveRequestPolicy(cfg.RequestPolicy())
}

type policyConfigProvider struct {
	ConfigProvider
	policy EffectiveRequestPolicy
}

// WithRequestPolicy 返回覆写全部请求策略 getter 的轻量 ConfigProvider 视图，使常规模式与接管模式共用同一执行管线。
func WithRequestPolicy(base ConfigProvider, policy EffectiveRequestPolicy) ConfigProvider {
	if base == nil {
		base = StaticProvider(DefaultConfig())
	}
	return policyConfigProvider{
		ConfigProvider: base,
		policy:         NormalizeEffectiveRequestPolicy(policy),
	}
}

// WithTakeoverPolicy 返回挂载接管模式策略的 ConfigProvider 视图。
func WithTakeoverPolicy(base ConfigProvider) ConfigProvider {
	return WithRequestPolicy(base, TakeoverRequestPolicy(base))
}

func (p policyConfigProvider) ForceMaxOutputTokens() bool  { return p.policy.ForceMaxOutputTokens }
func (p policyConfigProvider) ForceReturnThoughts() bool   { return p.policy.ForceReturnThoughts }
func (p policyConfigProvider) StripTrailingThoughts() bool { return p.policy.StripTrailingThoughts }
func (p policyConfigProvider) DefaultThinkingLevel() string {
	return p.policy.DefaultThinkingLevel
}
func (p policyConfigProvider) NonStreamMode() string { return p.policy.NonStreamMode }
func (p policyConfigProvider) UnsupportedThinkingPolicy() string {
	return p.policy.UnsupportedThinkingPolicy
}
func (p policyConfigProvider) MixedToolsPolicy() string { return p.policy.MixedToolsPolicy }
func (p policyConfigProvider) AntiTruncateOtherToolsPolicy() string {
	return p.policy.AntiTruncateOtherToolsPolicy
}
func (p policyConfigProvider) InjectStreamToolArgs() bool { return p.policy.InjectStreamToolArgs }
func (p policyConfigProvider) ForceConvertTrailingSystem() bool {
	return p.policy.ForceConvertTrailingSystem
}
func (p policyConfigProvider) ErrorResponseMode() string { return p.policy.ErrorResponseMode }
func (p policyConfigProvider) SafetySettingsMode() string { return p.policy.SafetySettingsMode }
func (p policyConfigProvider) SafetySettings() map[string]string {
	return cloneStringMap(p.policy.SafetySettings)
}
func (p policyConfigProvider) DefaultImageSize() string { return p.policy.DefaultImageSize }
func (p policyConfigProvider) DefaultResponseModalities() string {
	return p.policy.DefaultResponseModalities
}
func (p policyConfigProvider) RequestPolicy() EffectiveRequestPolicy {
	return CloneEffectiveRequestPolicy(p.policy)
}

type requestPolicyCtxKey struct{}

// WithContextRequestPolicy 将本次请求生效的策略写入 context，供 api/transform/vertex 全链路共享。
func WithContextRequestPolicy(ctx context.Context, policy EffectiveRequestPolicy) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestPolicyCtxKey{}, NormalizeEffectiveRequestPolicy(policy))
}

// RequestPolicyFromContext 优先读取 context 中的单次请求策略，缺失时回退至 fallback ConfigProvider。
func RequestPolicyFromContext(ctx context.Context, fallback ConfigProvider) EffectiveRequestPolicy {
	if ctx != nil {
		if p, ok := ctx.Value(requestPolicyCtxKey{}).(EffectiveRequestPolicy); ok {
			return CloneEffectiveRequestPolicy(p)
		}
	}
	return RequestPolicyFrom(fallback)
}

// ProviderForContext 若 context 中携带单次请求策略，则返回覆写后的 ConfigProvider 视图；否则直接返回 base。
func ProviderForContext(ctx context.Context, base ConfigProvider) ConfigProvider {
	if ctx != nil {
		if p, ok := ctx.Value(requestPolicyCtxKey{}).(EffectiveRequestPolicy); ok {
			return WithRequestPolicy(base, p)
		}
	}
	return base
}

// IsTakeoverModeContext 判断当前请求上下文是否激活了 /takeover-mode 接管模式。
func IsTakeoverModeContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	p, ok := ctx.Value(requestPolicyCtxKey{}).(EffectiveRequestPolicy)
	return ok && p.TakeoverMode
}
