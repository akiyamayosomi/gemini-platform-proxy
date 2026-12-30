package transform

import (
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// 本文件是模型策略的纯函数基座：输入确定则输出确定、无副作用。
// api 层的 ModelStrategy.Enhance / Validate 复用这里的判定与归一逻辑。

// ResolveThinkingConfig 按 (默认档位, 模型) 解析应注入的 thinkingConfig。
// 客户端显式传入 thinkingConfig 时（由策略层判断）不应调用本函数，保证"客户端优先"。
// 所有档位（含"超高"/XHIGH）均严格结合目标模型规格折算，绝不向不支持的模型注入非法档位。
func ResolveThinkingConfig(defaultLevel, model string) *ThinkingConfig {
	capability, ok := thinkingCapabilityFor(model)
	if !ok || capability.mechanism == ThinkingUnsupported {
		return nil
	}

	targetLevel := strings.TrimSpace(defaultLevel)
	switch targetLevel {
	case "自动":
		if capability.mechanism == ThinkingBudget {
			budget := -1
			return &ThinkingConfig{ThinkingBudget: &budget}
		}
		return nil
	case "超高":
		if capability.mechanism == ThinkingLevel {
			if capability.levels["超高"] {
				return &ThinkingConfig{ThinkingLevel: "XHIGH"}
			}
			// 目标模型不支持 XHIGH 时，平滑折算至该模型支持的最高档位。
			for _, lvl := range []string{"高", "中", "低", "最低"} {
				if capability.levels[lvl] {
					return &ThinkingConfig{ThinkingLevel: levelToThinkingLevel[lvl]}
				}
			}
			return nil
		}
		// Budget 模型折算至最大预算（等价"高"）。
		targetLevel = "高"
	case "最低", "低", "中", "高":
		// 如果设定的档位不在 capability.levels 白名单中，执行平滑降级到最近的有效最低档位
		if len(capability.levels) > 0 && !capability.levels[targetLevel] {
			fallbackLevel := ""
			order := []string{"最低", "低", "中", "高"}
			for _, lvl := range order {
				if capability.levels[lvl] {
					fallbackLevel = lvl
					break
				}
			}
			if fallbackLevel == "" {
				return nil
			}
			targetLevel = fallbackLevel
		}
	default:
		return nil
	}

	switch capability.mechanism {
	case ThinkingLevel:
		if level, ok := levelToThinkingLevel[targetLevel]; ok {
			return &ThinkingConfig{ThinkingLevel: level}
		}
	case ThinkingBudget:
		if ratio, ok := levelToBudgetRatio[targetLevel]; ok {
			budget := capability.maxBudget * ratio / 4
			return &ThinkingConfig{ThinkingBudget: &budget}
		}
	}
	return nil
}

func hasExplicitThinkingStrength(tc *ThinkingConfig) bool {
	return tc != nil && (tc.ThinkingBudget != nil || strings.TrimSpace(tc.ThinkingLevel) != "")
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// isThinkingLevelAllowedForModel 依据模型规格表判断全大写思考等级是否受目标模型支持。
func isThinkingLevelAllowedForModel(model, level string) bool {
	switch FamilyFor(model) {
	case FamilyText:
		spec := TextSpecFor(model)
		return spec.Mechanism == ThinkingLevel && spec.AllowedLevels[level]
	case FamilyImage:
		spec := ImageSpecFor(model)
		return spec.SupportsThinking && spec.ThinkingLevels[level]
	default:
		return false
	}
}

// checkThinkingStrengthSupport 严格依据模型规格表检验客户端或 URL 提供的 ThinkingConfig：
//   - 若合法，返回规范化后的 ThinkingConfig 副本与空错误串；
//   - 若不受模型支持（含不支持思考的模型收到任意 thinkingConfig、Level 模型收到不在 allowed_levels 的档位、
//     或 Budget 模型收到 XHIGH/未知字符串档位），返回 nil 与清晰的中文错误说明。
func checkThinkingStrengthSupport(tc *ThinkingConfig, model string) (*ThinkingConfig, string) {
	if tc == nil {
		return nil, ""
	}
	capability, ok := thinkingCapabilityFor(model)
	if !ok || capability.mechanism == ThinkingUnsupported {
		return nil, fmt.Sprintf("模型 %s 不支持思考配置（thinkingConfig）", model)
	}

	origInclude := cloneBoolPtr(tc.IncludeThoughts)
	rawLevel := strings.TrimSpace(tc.ThinkingLevel)

	switch capability.mechanism {
	case ThinkingBudget:
		if tc.ThinkingBudget != nil {
			b := *tc.ThinkingBudget
			return &ThinkingConfig{ThinkingBudget: &b, IncludeThoughts: origInclude}, ""
		}
		if rawLevel != "" {
			enum := normalizeThinkingLevelEnum(rawLevel)
			if enum == "" {
				return &ThinkingConfig{IncludeThoughts: origInclude}, ""
			}
			switch enum {
			case "MINIMAL", "LOW", "MEDIUM", "HIGH", "OFF":
				b := parseLevelToBudget(enum, capability.maxBudget)
				return &ThinkingConfig{ThinkingBudget: &b, IncludeThoughts: origInclude}, ""
			default:
				return nil, fmt.Sprintf("模型 %s 不支持思考强度 %s", model, enum)
			}
		}
		return &ThinkingConfig{IncludeThoughts: origInclude}, ""

	case ThinkingLevel:
		if rawLevel != "" {
			enum := normalizeThinkingLevelEnum(rawLevel)
			if enum == "" {
				return &ThinkingConfig{IncludeThoughts: origInclude}, ""
			}
			if !isThinkingLevelAllowedForModel(model, enum) {
				return nil, fmt.Sprintf("模型 %s 不支持思考强度 %s", model, enum)
			}
			return &ThinkingConfig{ThinkingLevel: enum, IncludeThoughts: origInclude}, ""
		}
		if tc.ThinkingBudget != nil {
			enum := parseBudgetToLevelEnum(*tc.ThinkingBudget)
			if enum == "" {
				return &ThinkingConfig{IncludeThoughts: origInclude}, ""
			}
			if !isThinkingLevelAllowedForModel(model, enum) {
				return nil, fmt.Sprintf("模型 %s 不支持思考强度 %s（由 thinkingBudget=%d 折算）", model, enum, *tc.ThinkingBudget)
			}
			return &ThinkingConfig{ThinkingLevel: enum, IncludeThoughts: origInclude}, ""
		}
		return &ThinkingConfig{IncludeThoughts: origInclude}, ""
	}
	return nil, fmt.Sprintf("模型 %s 不支持思考配置（thinkingConfig）", model)
}

// resolveFallbackThinkingForDefault 在回退默认策略或强制覆盖模式下，按默认思考档位结合目标模型规格生成 ThinkingConfig，
// 并尽可能保留合法的 includeThoughts。
func resolveFallbackThinkingForDefault(defaultLevel, model string, origInclude *bool, supportsThinking bool) *ThinkingConfig {
	if !supportsThinking {
		return nil
	}
	inc := cloneBoolPtr(origInclude)
	if resolved := ResolveThinkingConfig(defaultLevel, model); resolved != nil {
		resolved.IncludeThoughts = inc
		return resolved
	}
	if inc != nil {
		return &ThinkingConfig{IncludeThoughts: inc}
	}
	return nil
}

// resolveRemovedThinkingStrength 在 remove 策略下移除思考强度，仅当模型支持思考且客户端传了 includeThoughts 时保留它。
func resolveRemovedThinkingStrength(origInclude *bool, supportsThinking bool) *ThinkingConfig {
	if supportsThinking && origInclude != nil {
		return &ThinkingConfig{IncludeThoughts: cloneBoolPtr(origInclude)}
	}
	return nil
}

// ApplyThinkingPolicy 统一执行全家族思考配置策略（优先级：URL 路径思考 > force_override_thinking > 客户端思考配置 > 默认档位），
// 并按 unsupported_thinking_policy（error / default / remove）处理不受支持的思考强度，最后按需注入 includeThoughts。
func ApplyThinkingPolicy(req *GeminiRequest, model string, cfg config.ConfigProvider) {
	if req == nil || req.Unadjusted {
		return
	}
	policy := config.RequestPolicyFrom(cfg)
	gc := req.GenerationConfig
	if gc == nil {
		gc = &GenerationConfig{}
		req.GenerationConfig = gc
	}

	req.ThinkingValidationErr = ""
	capInfo, capOK := thinkingCapabilityFor(model)
	supportsThinking := capOK && capInfo.mechanism != ThinkingUnsupported

	var origInclude *bool
	if gc.ThinkingConfig != nil {
		origInclude = cloneBoolPtr(gc.ThinkingConfig.IncludeThoughts)
	}

	switch {
	case req.URLThinkingLevel != "":
		// 1. 最高优先级：URL 路径显式思考等级。
		norm, unsupportedErr := checkThinkingStrengthSupport(gc.ThinkingConfig, model)
		if unsupportedErr == "" {
			if hasExplicitThinkingStrength(norm) {
				gc.ThinkingConfig = norm
			} else {
				gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, origInclude, supportsThinking)
			}
		} else {
			switch policy.UnsupportedThinkingPolicy {
			case config.UnsupportedThinkingDefault:
				gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, origInclude, supportsThinking)
			case config.UnsupportedThinkingRemove:
				gc.ThinkingConfig = resolveRemovedThinkingStrength(origInclude, supportsThinking)
				req.SkipDefaultThinking = true
			default:
				req.ThinkingValidationErr = fmt.Sprintf("模型 %s 不支持 URL 思考等级 %s，请改为支持的等级或省略该路径参数", model, req.URLThinkingLevel)
			}
		}

	case policy.ForceOverrideThinking:
		// 2. 接管模式强制覆盖请求体思考强度，统一应用本模式默认思考等级（保留合法 includeThoughts）。
		gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, origInclude, supportsThinking)
		req.SkipDefaultThinking = false

	case req.SkipDefaultThinking:
		// 3. OpenAI 转换阶段已按 remove 策略移除思考强度：不得再填回默认思考强度。
		if !supportsThinking {
			gc.ThinkingConfig = nil
		} else if gc.ThinkingConfig != nil && !hasExplicitThinkingStrength(gc.ThinkingConfig) && gc.ThinkingConfig.IncludeThoughts == nil {
			gc.ThinkingConfig = nil
		}

	case gc.ThinkingConfig != nil:
		// 4. 客户端显式传入 thinkingConfig：按模型规格严格校验并根据 unsupported_thinking_policy 处理。
		norm, unsupportedErr := checkThinkingStrengthSupport(gc.ThinkingConfig, model)
		if unsupportedErr != "" {
			switch policy.UnsupportedThinkingPolicy {
			case config.UnsupportedThinkingDefault:
				gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, origInclude, supportsThinking)
			case config.UnsupportedThinkingRemove:
				gc.ThinkingConfig = resolveRemovedThinkingStrength(origInclude, supportsThinking)
				req.SkipDefaultThinking = true
			default:
				req.ThinkingValidationErr = unsupportedErr
			}
		} else if hasExplicitThinkingStrength(norm) {
			gc.ThinkingConfig = norm
		} else {
			// 仅传了 includeThoughts 或 AUTO / budget=-1：回退应用默认档位并保留 includeThoughts。
			gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, origInclude, supportsThinking)
		}

	default:
		// 5. 未传入 thinkingConfig：按默认档位注入。
		gc.ThinkingConfig = ResolveThinkingConfig(policy.DefaultThinkingLevel, model)
	}

	// 强制返回思考过程（OpenAI 兼容由 force_return_thoughts 控制，Gemini 原生由 force_return_thoughts_gemini 控制）。
	wantForceThoughts := (req.FromOpenAI && policy.ForceReturnThoughts) || (!req.FromOpenAI && policy.ForceReturnThoughtsGemini)
	if req.ThinkingValidationErr == "" && supportsThinking && wantForceThoughts {
		disabled := false
		if gc.ThinkingConfig != nil {
			lvl := strings.ToUpper(strings.TrimSpace(gc.ThinkingConfig.ThinkingLevel))
			if lvl == "OFF" || lvl == "NONE" || (gc.ThinkingConfig.ThinkingBudget != nil && *gc.ThinkingConfig.ThinkingBudget == 0) {
				disabled = true
			}
		}
		if !disabled {
			if gc.ThinkingConfig == nil {
				gc.ThinkingConfig = &ThinkingConfig{}
			} else {
				cp := *gc.ThinkingConfig
				gc.ThinkingConfig = &cp
			}
			tr := true
			gc.ThinkingConfig.IncludeThoughts = &tr
		}
	}
}

func fillDefaultThinkingStrength(tc *ThinkingConfig, defaultLevel, model string) *ThinkingConfig {
	var origInclude *bool
	if tc != nil {
		origInclude = tc.IncludeThoughts
	}
	if hasExplicitThinkingStrength(tc) {
		norm := NormalizeThinkingConfig(tc, model)
		if hasExplicitThinkingStrength(norm) {
			return norm
		}
		// 若客户端传入了自动档位（如 Level 模型收到 thinkingBudget=-1），折算后强度为空，
		// 继续回退应用服务端默认档位并完整保留客户端的 IncludeThoughts。
	}
	if defaults := ResolveThinkingConfig(defaultLevel, model); defaults != nil {
		defaults.IncludeThoughts = origInclude
		return defaults
	}
	return NormalizeThinkingConfig(tc, model)
}

// NormalizeThinkingConfig 规范化并归一化 ThinkingConfig：
//  1. 大写枚举规范化：将小写/混合大小写/中文档位（如 "high", "low", "高"）统一转换为 Vertex REST 全大写枚举（HIGH, MEDIUM, LOW, MINIMAL, XHIGH）；
//  2. 2.5 系列 Budget 模型：若客户端显式传入 integer thinkingBudget，精确透传并清空 thinkingLevel；若传入 thinkingLevel 字符串，按模型 maxBudget 自动折算为整数 thinkingBudget 并清空 thinkingLevel；
//  3. 3.x/4.x 系列 Level 模型：若客户端传入 thinkingLevel，规范化为全大写 REST 枚举并清空 thinkingBudget；若误传 integer thinkingBudget，自动按数值范围折算为 Level 枚举并清空 thinkingBudget；
//  4. 不支持思考的模型或空参数：返回 nil，保证 omitempty 清理。
func NormalizeThinkingConfig(tc *ThinkingConfig, model string) *ThinkingConfig {
	if tc == nil {
		return nil
	}

	capability, ok := thinkingCapabilityFor(model)
	if !ok || capability.mechanism == ThinkingUnsupported {
		return nil
	}

	// 在副本上完成归一化修改，保持输入结构体只读。
	tcCopy := *tc
	tc = &tcCopy
	tc.ThinkingLevel = strings.TrimSpace(tc.ThinkingLevel)

	switch capability.mechanism {
	case ThinkingBudget:
		// 2.5 系列模型（Budget 机制）
		if tc.ThinkingBudget != nil {
			// 100% 精确透传客户端指定的数字预算，同时清空 thinkingLevel 避免上游 Schema 冲突
			tc.ThinkingLevel = ""
			return tc
		}
		if tc.ThinkingLevel != "" {
			b := parseLevelToBudget(tc.ThinkingLevel, capability.maxBudget)
			tc.ThinkingBudget = &b
			tc.ThinkingLevel = ""
			return tc
		}

	case ThinkingLevel:
		// 3.x / 4.x 系列模型（Level 机制）
		if tc.ThinkingLevel != "" {
			tc.ThinkingLevel = normalizeThinkingLevelEnum(tc.ThinkingLevel)
			tc.ThinkingBudget = nil
			if tc.ThinkingLevel != "" {
				return tc
			}
		} else if tc.ThinkingBudget != nil {
			b := *tc.ThinkingBudget
			tc.ThinkingLevel = parseBudgetToLevelEnum(b)
			tc.ThinkingBudget = nil
			if tc.ThinkingLevel != "" {
				return tc
			}
		}
	}

	if !hasExplicitThinkingStrength(tc) && tc.IncludeThoughts == nil {
		return nil
	}
	return tc
}

// normalizeThinkingLevelEnum 把任意 level 字符串归一化为全大写枚举 (HIGH, XHIGH, MEDIUM, LOW, MINIMAL, OFF)。
func normalizeThinkingLevelEnum(level string) string {
	s := strings.TrimSpace(level)
	if s == "" {
		return ""
	}
	upper := strings.ToUpper(s)
	switch upper {
	case "HIGH", "高":
		return "HIGH"
	case "XHIGH", "超高":
		return "XHIGH"
	case "MEDIUM", "MED", "中":
		return "MEDIUM"
	case "LOW", "低":
		return "LOW"
	case "MINIMAL", "MIN", "最低":
		return "MINIMAL"
	case "OFF", "NONE", "DISABLED":
		return "OFF"
	case "AUTO", "AUTOMATIC", "自动":
		return ""
	default:
		return upper
	}
}

// parseLevelToBudget 把 level 字符串映射到 2.5 模型的 integer budget。
func parseLevelToBudget(level string, maxBudget int) int {
	enum := normalizeThinkingLevelEnum(level)
	if maxBudget <= 0 {
		maxBudget = 32768
	}
	switch enum {
	case "HIGH":
		return maxBudget
	case "MEDIUM":
		return maxBudget * 3 / 4
	case "LOW":
		return maxBudget * 2 / 4
	case "MINIMAL":
		return maxBudget * 1 / 4
	case "OFF":
		return 0
	default:
		return -1
	}
}

// parseBudgetToLevelEnum 把 integer budget 映射到 3.x 模型的 level 枚举。
func parseBudgetToLevelEnum(budget int) string {
	if budget > 20000 {
		return "HIGH"
	}
	if budget > 10000 {
		return "MEDIUM"
	}
	if budget > 0 {
		return "LOW"
	}
	if budget == 0 {
		return "MINIMAL"
	}
	return ""
}

// fixedSafetySettings4OFF 返回固定的四类 OFF 安全设置列表。
func fixedSafetySettings4OFF() []SafetySetting {
	return []SafetySetting{
		{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_DANGEROUS_CONTENT", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_SEXUALLY_EXPLICIT", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "OFF"},
	}
}

// BuildSafetySettingsTyped 返回固定 4×OFF 安全设置列表，三家族 BuildRESTRequest 统一经此取固定列表。
func BuildSafetySettingsTyped() []SafetySetting {
	return fixedSafetySettings4OFF()
}

// ResolveSafetySettings 按后台安全设置模式生成最终列表：
//   - replace：完全删除请求自带 safety_settings，仅注入后台配置的非空条目；
//   - merge：完整保留请求自带的所有旧条目（不剔除），对同名类别用后台配置覆盖并追加缺失条目。
func ResolveSafetySettings(inbound []SafetySetting, cfg config.ConfigProvider) []SafetySetting {
	if cfg == nil {
		return fixedSafetySettings4OFF()
	}
	mode := config.NormalizeSafetySettingsMode(cfg.SafetySettingsMode())
	configured := cfg.SafetySettings()
	if configured == nil {
		configured = config.DefaultSafetySettings()
	}

	if mode == config.SafetyModeReplace {
		out := make([]SafetySetting, 0, len(config.OrderedSafetyCategories))
		for _, cat := range config.OrderedSafetyCategories {
			if th := strings.ToUpper(strings.TrimSpace(configured[cat])); th != "" && config.ValidSafetyThreshold(th) {
				out = append(out, SafetySetting{Category: cat, Threshold: th})
			}
		}
		return out
	}

	// SafetyModeMerge：完整保留请求自带的所有条目，再用后台配置的阈值覆盖同名项并追加缺失项。
	out := make([]SafetySetting, 0, len(inbound)+len(config.OrderedSafetyCategories))
	idxByCat := make(map[string]int, len(inbound)+len(config.OrderedSafetyCategories))
	for _, item := range inbound {
		cat := strings.ToUpper(strings.TrimSpace(item.Category))
		th := strings.ToUpper(strings.TrimSpace(item.Threshold))
		if cat == "" || th == "" {
			continue
		}
		if existingIdx, exists := idxByCat[cat]; exists {
			out[existingIdx].Threshold = th
			continue
		}
		idxByCat[cat] = len(out)
		out = append(out, SafetySetting{Category: cat, Threshold: th})
	}
	for _, cat := range config.OrderedSafetyCategories {
		th := strings.ToUpper(strings.TrimSpace(configured[cat]))
		if th == "" || !config.ValidSafetyThreshold(th) {
			continue
		}
		if existingIdx, exists := idxByCat[cat]; exists {
			out[existingIdx].Threshold = th
		} else {
			idxByCat[cat] = len(out)
			out = append(out, SafetySetting{Category: cat, Threshold: th})
		}
	}
	return out
}

// ResolveResponseModalities 按默认配置解析图模型的 responseModalities；
// 非图像模型与空默认均返回 nil（不注入）。
func ResolveResponseModalities(defaultModalities, model string) []string {
	if !IsImageModel(model) {
		return nil
	}
	if defaultModalities == "仅图片" {
		return []string{"IMAGE"}
	}
	return []string{"TEXT", "IMAGE"}
}

// ThinkingCapInfo 返回模型族的思考机制与合法思考等级白名单（Gemini 枚举值）。
// allowedLevels 为空说明该模型不支持任何档位注入。mech 为 ThinkingUnsupported 时
// 即使模型已知也不应注入。
func ThinkingCapInfo(model string) (mech ThinkingMechanism, allowedLevels []string, ok bool) {
	capability, found := thinkingCapabilityFor(model)
	if !found {
		return ThinkingUnsupported, nil, false
	}
	levels := make([]string, 0, len(capability.levels))
	for lvl := range capability.levels {
		if gemLvl, mapOK := levelToThinkingLevel[lvl]; mapOK {
			levels = append(levels, gemLvl)
		}
	}
	return capability.mechanism, levels, true
}
