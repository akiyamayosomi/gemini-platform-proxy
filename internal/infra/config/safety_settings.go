package config

import (
	"fmt"
	"maps"
	"strings"
)

const (
	SafetyModeReplace = "replace"
	SafetyModeMerge   = "merge"
)

// OrderedSafetyCategories 列出 Google Gemini generateContent 官方支持的安全过滤类别（稳定展示与序列化顺序）。
// 客户端常见的 HARM_CATEGORY_CIVIC_INTEGRITY 已被官方标记废弃，PaLM 2 旧类别与 Imagen 专属 HARM_CATEGORY_IMAGE_*
// 均不属于标准 Gemini generateContent 有效类别，不在列。
//
//nolint:gochecknoglobals // Read-only ordered canonical category list
var OrderedSafetyCategories = []string{
	"HARM_CATEGORY_HATE_SPEECH",
	"HARM_CATEGORY_DANGEROUS_CONTENT",
	"HARM_CATEGORY_SEXUALLY_EXPLICIT",
	"HARM_CATEGORY_HARASSMENT",
	"HARM_CATEGORY_JAILBREAK",
}

//nolint:gochecknoglobals // Read-only category lookup set
var validSafetyCategorySet = map[string]bool{
	"HARM_CATEGORY_HATE_SPEECH":       true,
	"HARM_CATEGORY_DANGEROUS_CONTENT": true,
	"HARM_CATEGORY_SEXUALLY_EXPLICIT": true,
	"HARM_CATEGORY_HARASSMENT":        true,
	"HARM_CATEGORY_JAILBREAK":         true,
}

//nolint:gochecknoglobals // Read-only threshold lookup set
var validSafetyThresholdSet = map[string]bool{
	"OFF":                     true,
	"BLOCK_NONE":              true,
	"BLOCK_ONLY_HIGH":         true,
	"BLOCK_MEDIUM_AND_ABOVE":  true,
	"BLOCK_LOW_AND_ABOVE":     true,
}

func ValidSafetyCategory(category string) bool {
	return validSafetyCategorySet[strings.ToUpper(strings.TrimSpace(category))]
}

func ValidSafetyThreshold(threshold string) bool {
	t := strings.ToUpper(strings.TrimSpace(threshold))
	return t == "" || validSafetyThresholdSet[t]
}

func ValidSafetySettingsMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SafetyModeReplace, SafetyModeMerge:
		return true
	default:
		return false
	}
}

func NormalizeSafetySettingsMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), SafetyModeMerge) {
		return SafetyModeMerge
	}
	return SafetyModeReplace
}

// DefaultSafetySettings 返回默认注入的四项核心类别 OFF 配置（HARM_CATEGORY_JAILBREAK 默认空串不主动注入，可在后台按需开启）。
func DefaultSafetySettings() map[string]string {
	return map[string]string{
		"HARM_CATEGORY_HATE_SPEECH":       "OFF",
		"HARM_CATEGORY_DANGEROUS_CONTENT": "OFF",
		"HARM_CATEGORY_SEXUALLY_EXPLICIT": "OFF",
		"HARM_CATEGORY_HARASSMENT":        "OFF",
	}
}

// NormalizeSafetySettingsMap 过滤并大写规范化安全设置映射；in == nil 时返回默认 4×OFF 映射。
func NormalizeSafetySettingsMap(in map[string]string) map[string]string {
	if in == nil {
		return DefaultSafetySettings()
	}
	out := make(map[string]string, len(OrderedSafetyCategories))
	for rawCat, rawTh := range in {
		cat := strings.ToUpper(strings.TrimSpace(rawCat))
		if !validSafetyCategorySet[cat] {
			continue
		}
		th := strings.ToUpper(strings.TrimSpace(rawTh))
		if th == "" || !validSafetyThresholdSet[th] {
			continue
		}
		out[cat] = th
	}
	return out
}

// ParseSafetySettingsInput 校验并解析管理后台提交的 safety_settings 对象。
func ParseSafetySettingsInput(v any) (map[string]string, error) {
	rawMap, ok := v.(map[string]any)
	if !ok || rawMap == nil {
		return nil, fmt.Errorf("safety_settings 必须是键值对象")
	}
	out := make(map[string]string, len(OrderedSafetyCategories))
	for rawCat, rawVal := range rawMap {
		cat := strings.ToUpper(strings.TrimSpace(rawCat))
		if !validSafetyCategorySet[cat] {
			return nil, fmt.Errorf("不支持的 safety_settings 类别: %s", rawCat)
		}
		if rawVal == nil {
			continue
		}
		thStr, isStr := rawVal.(string)
		if !isStr {
			return nil, fmt.Errorf("类别 %s 的阈值必须是字符串", cat)
		}
		th := strings.ToUpper(strings.TrimSpace(thStr))
		if th == "" {
			continue
		}
		if !validSafetyThresholdSet[th] {
			return nil, fmt.Errorf("类别 %s 的阈值无效: %s", cat, thStr)
		}
		out[cat] = th
	}
	return out, nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}
