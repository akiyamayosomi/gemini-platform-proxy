// 本文件定义模型规格（ModelSpec）、内置默认规格表以及自定义规格的校验与合并逻辑。
package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	ModelFamilyText  = "text"
	ModelFamilyImage = "image"
	ModelFamilyAudio = "audio"

	ThinkingMechanismNone   = "none"
	ThinkingMechanismLevel  = "level"
	ThinkingMechanismBudget = "budget"

	defaultInputTokenLimit      = 1048576
	defaultTextMaxOutputTokens  = 65536
	defaultImageMaxOutputTokens = 32768
	defaultAudioMaxOutputTokens = 65536
)

// ModelSpec 描述单个模型的完整能力与协议规格。
type ModelSpec struct { //nolint:govet
	Family                   string   `json:"family"`
	InputTokenLimit          int      `json:"input_token_limit,omitempty"`
	MaxOutputTokens          int      `json:"max_output_tokens,omitempty"`
	AllowTemperature         bool     `json:"allow_temperature"`
	MaxTemperature           float64  `json:"max_temperature,omitempty"`
	DefaultTemperature       *float64 `json:"default_temperature,omitempty"`
	AllowTopP                bool     `json:"allow_top_p"`
	MaxTopP                  float64  `json:"max_top_p,omitempty"`
	DefaultTopP              *float64 `json:"default_top_p,omitempty"`
	AllowTopK                bool     `json:"allow_top_k"`
	AllowPenalty             bool     `json:"allow_penalty"`
	ThinkingMechanism        string   `json:"thinking_mechanism,omitempty"`
	MaxThinkingBudget        int      `json:"max_thinking_budget,omitempty"`
	AllowedLevels            []string `json:"allowed_levels,omitempty"`
	AllowSearch              bool     `json:"allow_search"`
	SearchAutoBindMaps       bool     `json:"search_auto_bind_maps"`
	SearchWebAndImage        bool     `json:"search_web_and_image"`
	AllowCodeExec            bool     `json:"allow_code_execution"`
	SupportsTools            bool     `json:"supports_tools"`
	SupportsSystem           bool     `json:"supports_system"`
	NativeToolProtocol       bool     `json:"native_tool_protocol"`
	ThoughtSignatureFallback *bool    `json:"thought_signature_fallback,omitempty"`
	SupportsArgumentStream   bool     `json:"supports_argument_stream"`
	ConvertTrailingPrefill   bool     `json:"convert_trailing_prefill"`
	RejectExplicitCache      bool     `json:"reject_explicit_cache"`
	GlobalEndpointOnly       bool     `json:"global_endpoint_only,omitempty"`
	ExpressAttemptWaitSec    int      `json:"express_attempt_wait_sec,omitempty"`
	SupportedSizes           []string `json:"supported_sizes,omitempty"`
	SupportedRatios          []string `json:"supported_ratios,omitempty"`
	SupportedMimes           []string `json:"supported_mimes,omitempty"`
	DefaultSize              string   `json:"default_size,omitempty"`
	DefaultRatio             string   `json:"default_ratio,omitempty"`
	AllowAutoRatio           bool     `json:"allow_auto_ratio,omitempty"`
	HybridTextImage          bool     `json:"hybrid_text_image,omitempty"`
}

// ModelSpecPreset 为管理后台提供新建模型的快速规格预设模板。
type ModelSpecPreset struct { //nolint:govet
	ID          string    `json:"id"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Spec        ModelSpec `json:"spec"`
}

func f64ptr(v float64) *float64 { return &v }

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

//nolint:gochecknoglobals // Read-only canonical sets
var (
	validThinkingLevels = map[string]bool{
		"MINIMAL": true,
		"LOW":     true,
		"MEDIUM":  true,
		"HIGH":    true,
		"XHIGH":   true,
	}

	validImageSizes = map[string]bool{
		"512": true,
		"1K":  true,
		"2K":  true,
		"4K":  true,
		"8K":  true,
	}

	imageRatiosStandard = []string{
		"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9",
	}
	imageRatiosExtended = []string{
		"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9",
		"1:4", "4:1", "1:8", "8:1", "21:9",
	}
	imageRatiosExtendedWithAuto = []string{
		"auto", "1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9",
		"1:4", "4:1", "1:8", "8:1", "21:9",
	}
	defaultImageMimes = []string{"image/png", "image/jpeg"}
)

//nolint:gochecknoglobals // Read-only built-in capability specs
var builtinModelSpecs = map[string]ModelSpec{
	// ── Gemini 4 文本系列（1M 输出，隐式缓存，原生工具协议 + 流式工具参数）──
	"gemini-4-argon": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        1048576,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
		RejectExplicitCache:    true,
	},
	"gemini-4-carbon": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        1048576,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
		RejectExplicitCache:    true,
	},
	"gemini-4-hydrogen": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        1048576,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH", "XHIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
		RejectExplicitCache:    true,
	},
	"gemini-4-neon": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        1048576,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH", "XHIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
		RejectExplicitCache:    true,
	},
	"gemini-helium": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        1048576,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
		RejectExplicitCache:    true,
	},

	// ── Gemini 3.x 文本系列 ──
	"gemini-3.8-flash": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.7-flash": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.6-flash": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.5-flash-lite": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.5-flash": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTemperature:       true,
		MaxTemperature:         2.0,
		DefaultTemperature:     f64ptr(1.0),
		AllowTopP:              true,
		MaxTopP:                1.0,
		DefaultTopP:            f64ptr(0.95),
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.1-flash-lite": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTemperature:       true,
		MaxTemperature:         2.0,
		DefaultTemperature:     f64ptr(1.0),
		AllowTopP:              true,
		MaxTopP:                1.0,
		DefaultTopP:            f64ptr(0.95),
		AllowPenalty:           true,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: false,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.1-pro-preview": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTemperature:       true,
		MaxTemperature:         2.0,
		DefaultTemperature:     f64ptr(1.0),
		AllowTopP:              true,
		MaxTopP:                1.0,
		DefaultTopP:            f64ptr(0.95),
		AllowPenalty:           true,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3.1-pro-preview-customtools": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTemperature:       true,
		MaxTemperature:         2.0,
		DefaultTemperature:     f64ptr(1.0),
		AllowTopP:              true,
		MaxTopP:                1.0,
		DefaultTopP:            f64ptr(0.95),
		AllowPenalty:           true,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},
	"gemini-3-flash-preview": {
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTemperature:       true,
		MaxTemperature:         2.0,
		DefaultTemperature:     f64ptr(1.0),
		AllowTopP:              true,
		MaxTopP:                1.0,
		DefaultTopP:            f64ptr(0.95),
		AllowTopK:              false,
		AllowPenalty:           true,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: true,
		ConvertTrailingPrefill: true,
	},

	// ── Gemini 2.5 文本系列（Budget 思考）──
	"gemini-2.5-flash": {
		Family:             ModelFamilyText,
		InputTokenLimit:    defaultInputTokenLimit,
		MaxOutputTokens:    defaultTextMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(1.0),
		AllowTopK:          true,
		AllowPenalty:       true,
		ThinkingMechanism:  ThinkingMechanismBudget,
		MaxThinkingBudget:  24576,
		AllowSearch:        true,
		SearchAutoBindMaps: true,
		AllowCodeExec:      true,
		SupportsTools:      true,
		SupportsSystem:     true,
	},
	"gemini-2.5-flash-lite": {
		Family:             ModelFamilyText,
		InputTokenLimit:    defaultInputTokenLimit,
		MaxOutputTokens:    defaultTextMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		AllowTopK:          true,
		AllowPenalty:       true,
		ThinkingMechanism:  ThinkingMechanismBudget,
		MaxThinkingBudget:  24576,
		AllowSearch:        true,
		SearchAutoBindMaps: true,
		AllowCodeExec:      true,
		SupportsTools:      true,
		SupportsSystem:     true,
	},
	"gemini-2.5-pro": {
		Family:             ModelFamilyText,
		InputTokenLimit:    defaultInputTokenLimit,
		MaxOutputTokens:    defaultTextMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		AllowTopK:          false,
		AllowPenalty:       true,
		ThinkingMechanism:  ThinkingMechanismBudget,
		MaxThinkingBudget:  32768,
		AllowSearch:        true,
		SearchAutoBindMaps: true,
		AllowCodeExec:      true,
		SupportsTools:      true,
		SupportsSystem:     true,
	},

	// ── Gemini 图像系列 ──
	"gemini-nano-banana-3": {
		Family:             ModelFamilyImage,
		InputTokenLimit:    131072,
		MaxOutputTokens:    65536,
		AllowTemperature:   false,
		AllowTopP:          false,
		AllowTopK:          false,
		AllowPenalty:       false,
		ThinkingMechanism:  ThinkingMechanismLevel,
		AllowedLevels:      []string{"MINIMAL", "MEDIUM", "HIGH"},
		AllowSearch:        true,
		SearchWebAndImage:  true,
		SupportsSystem:     true,
		GlobalEndpointOnly: true,
		SupportedSizes:     []string{"1K", "2K", "4K", "8K"},
		SupportedRatios:    imageRatiosExtendedWithAuto,
		SupportedMimes:     defaultImageMimes,
		DefaultSize:        "1K",
		DefaultRatio:       "auto",
		AllowAutoRatio:     true,
		HybridTextImage:    true,
	},
	"gemini-nano-banana-2.1": {
		Family:            ModelFamilyImage,
		InputTokenLimit:   131072,
		MaxOutputTokens:   defaultImageMaxOutputTokens,
		ThinkingMechanism: ThinkingMechanismLevel,
		AllowedLevels:     []string{"MINIMAL", "MEDIUM", "HIGH"},
		AllowSearch:       true,
		SearchWebAndImage: true,
		SupportsSystem:    true,
		SupportedSizes:    []string{"1K", "2K", "4K"},
		SupportedRatios:   imageRatiosExtended,
		SupportedMimes:    defaultImageMimes,
		DefaultSize:       "1K",
		DefaultRatio:      "1:1",
		AllowAutoRatio:    false,
		HybridTextImage:   true,
	},
	"gemini-3.1-flash-lite-image": {
		Family:             ModelFamilyImage,
		InputTokenLimit:    65536,
		MaxOutputTokens:    4096,
		AllowTemperature:   true,
		MaxTemperature:     1.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		ThinkingMechanism:  ThinkingMechanismLevel,
		AllowedLevels:      []string{"MINIMAL", "HIGH"},
		AllowSearch:        false,
		SearchWebAndImage:  false,
		SupportsSystem:     true,
		SupportedSizes:     []string{"1K"},
		SupportedRatios:    imageRatiosExtendedWithAuto,
		SupportedMimes:     defaultImageMimes,
		DefaultSize:        "1K",
		DefaultRatio:       "auto",
		AllowAutoRatio:     true,
		HybridTextImage:    true,
	},
	"gemini-3.1-flash-image": {
		Family:             ModelFamilyImage,
		InputTokenLimit:    131072,
		MaxOutputTokens:    defaultImageMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		ThinkingMechanism:  ThinkingMechanismLevel,
		AllowedLevels:      []string{"MINIMAL", "HIGH"},
		AllowSearch:        true,
		SearchWebAndImage:  true,
		SupportsSystem:     true,
		SupportedSizes:     []string{"512", "1K", "2K", "4K"},
		SupportedRatios:    imageRatiosExtendedWithAuto,
		SupportedMimes:     defaultImageMimes,
		DefaultSize:        "1K",
		DefaultRatio:       "auto",
		AllowAutoRatio:     true,
		HybridTextImage:    true,
	},
	"gemini-3-pro-image": {
		Family:             ModelFamilyImage,
		InputTokenLimit:    65536,
		MaxOutputTokens:    defaultImageMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		ThinkingMechanism:  ThinkingMechanismLevel,
		AllowedLevels:      []string{"HIGH"},
		AllowSearch:        true,
		SearchWebAndImage:  false,
		SupportsSystem:     true,
		SupportedSizes:     []string{"1K", "2K", "4K"},
		SupportedRatios:    imageRatiosStandard,
		SupportedMimes:     defaultImageMimes,
		DefaultSize:        "1K",
		DefaultRatio:       "1:1",
		AllowAutoRatio:     false,
		HybridTextImage:    true,
	},
	"gemini-2.5-flash-image": {
		Family:             ModelFamilyImage,
		InputTokenLimit:    65536,
		MaxOutputTokens:    defaultImageMaxOutputTokens,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		ThinkingMechanism:  ThinkingMechanismNone,
		AllowSearch:        false,
		SearchWebAndImage:  false,
		SupportsSystem:     true,
		SupportedSizes:     []string{"1K", "2K", "4K"},
		SupportedRatios:    imageRatiosStandard,
		SupportedMimes:     defaultImageMimes,
		DefaultSize:        "1K",
		DefaultRatio:       "1:1",
		AllowAutoRatio:     false,
		HybridTextImage:    true,
	},

	// ── Gemini 语音合成 TTS 系列 ──
	"gemini-3.8-flash-tts": {
		Family:            ModelFamilyAudio,
		InputTokenLimit:   8192,
		MaxOutputTokens:   16384,
		ThinkingMechanism: ThinkingMechanismNone,
	},
	"gemini-3.8-flash-lite-tts": {
		Family:            ModelFamilyAudio,
		InputTokenLimit:   8192,
		MaxOutputTokens:   16384,
		ThinkingMechanism: ThinkingMechanismNone,
	},
	"gemini-3.1-flash-tts-preview": {
		Family:            ModelFamilyAudio,
		InputTokenLimit:   defaultInputTokenLimit,
		MaxOutputTokens:   defaultAudioMaxOutputTokens,
		ThinkingMechanism: ThinkingMechanismNone,
	},
	"gemini-2.5-flash-tts": {
		Family:            ModelFamilyAudio,
		InputTokenLimit:   defaultInputTokenLimit,
		MaxOutputTokens:   defaultAudioMaxOutputTokens,
		ThinkingMechanism: ThinkingMechanismNone,
	},
	"gemini-2.5-pro-preview-tts": {
		Family:            ModelFamilyAudio,
		InputTokenLimit:   defaultInputTokenLimit,
		MaxOutputTokens:   defaultAudioMaxOutputTokens,
		ThinkingMechanism: ThinkingMechanismNone,
	},
}

// NormalizeModelSpecKey 将模型名称规范化为规格表查找键：
// 去首尾空白转小写，剥离 publishers/google/models/、google/、models/ 前缀，并按 @ 截断版本号。
func NormalizeModelSpecKey(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	s = strings.TrimPrefix(s, "publishers/google/models/")
	s = strings.TrimPrefix(s, "google/")
	s = strings.TrimPrefix(s, "models/")
	s, _, _ = strings.Cut(s, "@")
	return strings.TrimSpace(s)
}

// CloneModelSpec 深拷贝 ModelSpec 的所有指针与切片，防止外部写入污染内部缓存。
func CloneModelSpec(spec ModelSpec) ModelSpec {
	if spec.ThoughtSignatureFallback != nil {
		value := *spec.ThoughtSignatureFallback
		spec.ThoughtSignatureFallback = &value
	}
	spec.DefaultTemperature = cloneFloat64Ptr(spec.DefaultTemperature)
	spec.DefaultTopP = cloneFloat64Ptr(spec.DefaultTopP)
	spec.AllowedLevels = cloneStringSlice(spec.AllowedLevels)
	spec.SupportedSizes = cloneStringSlice(spec.SupportedSizes)
	spec.SupportedRatios = cloneStringSlice(spec.SupportedRatios)
	spec.SupportedMimes = cloneStringSlice(spec.SupportedMimes)
	return spec
}

func resolvedModelSpec(key string, spec ModelSpec) ModelSpec {
	spec = CloneModelSpec(spec)
	if spec.ThoughtSignatureFallback == nil {
		value := spec.Family == ModelFamilyText && spec.SupportsTools && (spec.NativeToolProtocol || inferNativeToolProtocol(key))
		spec.ThoughtSignatureFallback = &value
	}
	return spec
}

func normalizeStringSet(values []string, transform func(string) string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		v := transform(strings.TrimSpace(raw))
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ValidateAndNormalizeModelSpec 校验并规范化 ModelSpec，返回深拷贝结果。
func ValidateAndNormalizeModelSpec(spec ModelSpec) (ModelSpec, error) {
	out := CloneModelSpec(spec)

	out.Family = strings.ToLower(strings.TrimSpace(out.Family))
	switch out.Family {
	case ModelFamilyText, ModelFamilyImage, ModelFamilyAudio:
	default:
		return ModelSpec{}, fmt.Errorf("不支持的模型家族 %q，可选值: text、image、audio", spec.Family)
	}

	if out.InputTokenLimit < 0 {
		return ModelSpec{}, fmt.Errorf("input_token_limit 不能为负数: %d", out.InputTokenLimit)
	}
	if out.InputTokenLimit == 0 {
		out.InputTokenLimit = defaultInputTokenLimit
	}

	if out.MaxOutputTokens < 0 {
		return ModelSpec{}, fmt.Errorf("max_output_tokens 不能为负数: %d", out.MaxOutputTokens)
	}
	if out.MaxOutputTokens == 0 {
		switch out.Family {
		case ModelFamilyImage:
			out.MaxOutputTokens = defaultImageMaxOutputTokens
		case ModelFamilyAudio:
			out.MaxOutputTokens = defaultAudioMaxOutputTokens
		default:
			out.MaxOutputTokens = defaultTextMaxOutputTokens
		}
	}

	if out.ExpressAttemptWaitSec < 0 {
		return ModelSpec{}, fmt.Errorf("express_attempt_wait_sec 不能为负数: %d", out.ExpressAttemptWaitSec)
	}

	if math.IsNaN(out.MaxTemperature) || math.IsInf(out.MaxTemperature, 0) || out.MaxTemperature < 0 {
		return ModelSpec{}, fmt.Errorf("max_temperature 必须为非负有限数值: %v", out.MaxTemperature)
	}
	if out.DefaultTemperature != nil {
		dt := *out.DefaultTemperature
		if math.IsNaN(dt) || math.IsInf(dt, 0) || dt < 0 {
			return ModelSpec{}, fmt.Errorf("default_temperature 必须为非负有限数值: %v", dt)
		}
	}
	if out.AllowTemperature {
		if out.MaxTemperature == 0 {
			out.MaxTemperature = 2.0
		}
		if out.DefaultTemperature != nil && *out.DefaultTemperature > out.MaxTemperature {
			return ModelSpec{}, fmt.Errorf("default_temperature (%v) 不能大于 max_temperature (%v)", *out.DefaultTemperature, out.MaxTemperature)
		}
	} else {
		out.MaxTemperature = 0
		out.DefaultTemperature = nil
	}

	if math.IsNaN(out.MaxTopP) || math.IsInf(out.MaxTopP, 0) || out.MaxTopP < 0 || out.MaxTopP > 1.0 {
		return ModelSpec{}, fmt.Errorf("max_top_p 必须在 [0, 1] 范围内: %v", out.MaxTopP)
	}
	if out.DefaultTopP != nil {
		dp := *out.DefaultTopP
		if math.IsNaN(dp) || math.IsInf(dp, 0) || dp < 0 || dp > 1.0 {
			return ModelSpec{}, fmt.Errorf("default_top_p 必须在 [0, 1] 范围内: %v", dp)
		}
	}
	if out.AllowTopP {
		if out.MaxTopP == 0 {
			out.MaxTopP = 1.0
		}
		if out.DefaultTopP != nil && *out.DefaultTopP > out.MaxTopP {
			return ModelSpec{}, fmt.Errorf("default_top_p (%v) 不能大于 max_top_p (%v)", *out.DefaultTopP, out.MaxTopP)
		}
	} else {
		out.MaxTopP = 0
		out.DefaultTopP = nil
	}

	out.ThinkingMechanism = strings.ToLower(strings.TrimSpace(out.ThinkingMechanism))
	if out.ThinkingMechanism == "" {
		out.ThinkingMechanism = ThinkingMechanismNone
	}
	switch out.ThinkingMechanism {
	case ThinkingMechanismNone, ThinkingMechanismLevel, ThinkingMechanismBudget:
	default:
		return ModelSpec{}, fmt.Errorf("thinking_mechanism 无效 (%q)，可选值: none、level、budget", spec.ThinkingMechanism)
	}

	if out.MaxThinkingBudget < 0 {
		return ModelSpec{}, fmt.Errorf("max_thinking_budget 不能为负数: %d", out.MaxThinkingBudget)
	}

	out.AllowedLevels = normalizeStringSet(out.AllowedLevels, strings.ToUpper)
	for _, lvl := range out.AllowedLevels {
		if !validThinkingLevels[lvl] {
			return ModelSpec{}, fmt.Errorf("allowed_levels 包含无效思考档位 %q，可选值: MINIMAL、LOW、MEDIUM、HIGH、XHIGH", lvl)
		}
	}
	switch out.ThinkingMechanism {
	case ThinkingMechanismNone:
		out.AllowedLevels = nil
		out.MaxThinkingBudget = 0
	case ThinkingMechanismLevel:
		out.MaxThinkingBudget = 0
	case ThinkingMechanismBudget:
		out.AllowedLevels = nil
	}

	out.SupportedSizes = normalizeStringSet(out.SupportedSizes, strings.ToUpper)
	for _, sz := range out.SupportedSizes {
		if !validImageSizes[sz] {
			return ModelSpec{}, fmt.Errorf("supported_sizes 包含无效图像尺寸 %q，可选值: 512、1K、2K、4K、8K", sz)
		}
	}
	out.SupportedRatios = normalizeStringSet(out.SupportedRatios, strings.ToLower)
	out.SupportedMimes = normalizeStringSet(out.SupportedMimes, strings.ToLower)
	out.DefaultSize = strings.ToUpper(strings.TrimSpace(out.DefaultSize))
	if out.DefaultSize != "" && !validImageSizes[out.DefaultSize] {
		return ModelSpec{}, fmt.Errorf("default_size 无效 (%q)，可选值: 512、1K、2K、4K、8K", out.DefaultSize)
	}
	out.DefaultRatio = strings.ToLower(strings.TrimSpace(out.DefaultRatio))

	if out.Family == ModelFamilyImage {
		if len(out.SupportedSizes) == 0 {
			out.SupportedSizes = []string{"1K"}
		}
		if out.DefaultSize == "" {
			out.DefaultSize = "1K"
		}
		if len(out.SupportedRatios) == 0 {
			if out.AllowAutoRatio {
				out.SupportedRatios = cloneStringSlice(imageRatiosExtendedWithAuto)
			} else {
				out.SupportedRatios = cloneStringSlice(imageRatiosExtended)
			}
		}
		if out.DefaultRatio == "" {
			if out.AllowAutoRatio {
				out.DefaultRatio = "auto"
			} else {
				out.DefaultRatio = "1:1"
			}
		}
		if len(out.SupportedMimes) == 0 {
			out.SupportedMimes = cloneStringSlice(defaultImageMimes)
		}
	}

	return out, nil
}

// BuiltinModelSpecs 返回系统内置默认规格表的深拷贝。
func BuiltinModelSpecs() map[string]ModelSpec {
	out := make(map[string]ModelSpec, len(builtinModelSpecs))
	for k, v := range builtinModelSpecs {
		out[k] = resolvedModelSpec(k, v)
	}
	return out
}

// CustomModelSpecs 返回 models.json 中自定义规格的深拷贝。
func CustomModelSpecs() map[string]ModelSpec {
	mf := loadModelsFile()
	out := make(map[string]ModelSpec, len(mf.Specs))
	for k, v := range mf.Specs {
		out[k] = resolvedModelSpec(k, v)
	}
	return out
}

// EffectiveModelSpecs 返回内置规格与自定义规格合并后的结果，并为列表中的未知模型补充推断规格。
func EffectiveModelSpecs() map[string]ModelSpec {
	mf := loadModelsFile()
	out := BuiltinModelSpecs()
	for k, v := range mf.Specs {
		out[k] = resolvedModelSpec(k, v)
	}
	for _, m := range mf.Models {
		key := NormalizeModelSpecKey(m)
		if key == "" {
			continue
		}
		if _, exists := out[key]; !exists {
			out[key] = resolvedModelSpec(key, fallbackModelSpec(key))
		}
	}
	return out
}

// ResolveModelSpec 按自定义规格、内置规格顺序查找；未命中时返回推断规格与 false。
func ResolveModelSpec(model string) (ModelSpec, bool) {
	key := NormalizeModelSpecKey(model)
	if key != "" {
		mf := loadModelsFile()
		if spec, ok := mf.Specs[key]; ok {
			return resolvedModelSpec(key, spec), true
		}
		if spec, ok := builtinModelSpecs[key]; ok {
			return resolvedModelSpec(key, spec), true
		}
	}
	return resolvedModelSpec(key, fallbackModelSpec(key)), false
}

// inferNativeToolProtocol 按 Gemini 3+ 主版本号或新一代代号模型推断原生工具协议支持（兼容如 google/gemini-5-future-preview、gemini-helium）。
func inferNativeToolProtocol(normModel string) bool {
	if !strings.HasPrefix(normModel, "gemini-") {
		return false
	}
	if normModel == "gemini-helium" || strings.HasPrefix(normModel, "gemini-helium-") {
		return true
	}
	version := strings.TrimPrefix(normModel, "gemini-")
	major, _, _ := strings.Cut(version, ".")
	major, _, _ = strings.Cut(major, "-")
	number, err := strconv.Atoi(major)
	return err == nil && number >= 3
}

func isImageModelKeyword(normModel string) bool {
	return strings.Contains(normModel, "image") || strings.Contains(normModel, "imagen") || strings.HasPrefix(normModel, "gemini-nano-banana")
}

func fallbackModelSpec(normModel string) ModelSpec {
	if strings.Contains(normModel, "tts") {
		return ModelSpec{
			Family:            ModelFamilyAudio,
			InputTokenLimit:   defaultInputTokenLimit,
			MaxOutputTokens:   defaultAudioMaxOutputTokens,
			ThinkingMechanism: ThinkingMechanismNone,
		}
	}
	if isImageModelKeyword(normModel) {
		return ModelSpec{
			Family:             ModelFamilyImage,
			InputTokenLimit:    defaultInputTokenLimit,
			MaxOutputTokens:    defaultImageMaxOutputTokens,
			AllowTemperature:   true,
			MaxTemperature:     2.0,
			DefaultTemperature: f64ptr(1.0),
			AllowTopP:          true,
			MaxTopP:            1.0,
			DefaultTopP:        f64ptr(0.95),
			ThinkingMechanism:  ThinkingMechanismNone,
			AllowSearch:        false,
			SupportsSystem:     true,
			SupportedSizes:     []string{"1K"},
			SupportedRatios:    cloneStringSlice(imageRatiosExtendedWithAuto),
			SupportedMimes:     cloneStringSlice(defaultImageMimes),
			DefaultSize:        "1K",
			DefaultRatio:       "1:1",
			AllowAutoRatio:     false,
			HybridTextImage:    !strings.Contains(normModel, "imagen") && !strings.Contains(normModel, "pro-image"),
		}
	}
	nativeProtocol := inferNativeToolProtocol(normModel)
	supportsArgStream := nativeProtocol && !strings.HasPrefix(normModel, "gemini-3.1-flash-lite")
	return ModelSpec{
		Family:                 ModelFamilyText,
		InputTokenLimit:        defaultInputTokenLimit,
		MaxOutputTokens:        defaultTextMaxOutputTokens,
		AllowTopK:              true,
		AllowPenalty:           true,
		ThinkingMechanism:      ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "MEDIUM", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     true,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     nativeProtocol,
		SupportsArgumentStream: supportsArgStream,
		ConvertTrailingPrefill: nativeProtocol,
	}
}

// ModelSpecPresets 返回供管理后台一键新建模型的预设模板列表（每次返回全新深拷贝）。
func ModelSpecPresets() []ModelSpecPreset {
	return []ModelSpecPreset{
		{
			ID:          "gemini4_long_decode",
			Label:       "Gemini 4 长解码（1M 输出）",
			Description: "适用于 Gemini 4 Argon / Carbon 等支持 1M 输出、隐式缓存与 LOW/MEDIUM/HIGH 思考的旗舰模型。",
			Spec:        resolvedModelSpec("gemini-4-argon", builtinModelSpecs["gemini-4-argon"]),
		},
		{
			ID:          "gemini4_xhigh",
			Label:       "Gemini 4 超高思考（含 XHIGH）",
			Description: "适用于 Gemini 4 Hydrogen / Neon 等支持 1M 输出与 XHIGH 超高思考档位的旗舰模型。",
			Spec:        resolvedModelSpec("gemini-4-hydrogen", builtinModelSpecs["gemini-4-hydrogen"]),
		},
		{
			ID:          "gemini38_flash",
			Label:       "Gemini 3.7 / 3.8 Flash（无温度采样）",
			Description: "64K 输出，Level 思考（LOW/MEDIUM/HIGH），禁用温度/TopP/TopK/惩罚参数，启用原生工具协议。",
			Spec:        resolvedModelSpec("gemini-3.8-flash", builtinModelSpecs["gemini-3.8-flash"]),
		},
		{
			ID:          "gemini35_flash",
			Label:       "Gemini 3.5 Flash（可调温度/TopP）",
			Description: "64K 输出，支持 temperature 与 topP 调节，Level 思考（含 MINIMAL），启用原生工具协议。",
			Spec:        resolvedModelSpec("gemini-3.5-flash", builtinModelSpecs["gemini-3.5-flash"]),
		},
		{
			ID:          "gemini25_budget",
			Label:       "Gemini 2.5 Budget 思考",
			Description: "64K 输出，按 Token 预算控制思考（上限 24576），支持 temperature / topP / topK / penalty。",
			Spec:        resolvedModelSpec("gemini-2.5-flash", builtinModelSpecs["gemini-2.5-flash"]),
		},
		{
			ID:          "nano_banana_3",
			Label:       "Nano Banana 3（8K 思考生图）",
			Description: "适用于 Gemini Nano Banana 3，支持 1K~8K 超清生图、MINIMAL/MEDIUM/HIGH 思考、图文双搜并强制锁定 global 端点。",
			Spec:        resolvedModelSpec("gemini-nano-banana-3", builtinModelSpecs["gemini-nano-banana-3"]),
		},
		{
			ID:          "image_standard",
			Label:       "Gemini 图像生成（全尺寸 + 双搜）",
			Description: "适用于 3.1 Flash Image 类图文混合生图模型，支持 512~4K、auto 比例、图文双搜与 MINIMAL/HIGH 思考。",
			Spec:        resolvedModelSpec("gemini-3.1-flash-image", builtinModelSpecs["gemini-3.1-flash-image"]),
		},
		{
			ID:          "audio_tts",
			Label:       "Gemini 语音合成（TTS）",
			Description: "纯音频输出家族，关闭工具与常规思考，适合 TTS 语音合成模型。",
			Spec:        resolvedModelSpec("gemini-3.1-flash-tts-preview", builtinModelSpecs["gemini-3.1-flash-tts-preview"]),
		},
	}
}
