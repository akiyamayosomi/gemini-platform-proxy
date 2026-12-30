package transform

import (
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ValidateExplicitThinkingLevel 校验 URL 路径显式指定的思考档位是否受目标模型支持。
// 所有思考档位（含 XHIGH）统一按模型规格表的 thinking_mechanism 与 allowed_levels 校验。
func ValidateExplicitThinkingLevel(model, level string) error {
	norm := normalizeThinkingLevelEnum(level)
	if norm == "" {
		return fmt.Errorf("模型 %s 不支持 URL 思考等级 %s，请改为支持的等级或省略该路径参数", model, level)
	}
	supported := false
	switch FamilyFor(model) {
	case FamilyText:
		spec := TextSpecFor(model)
		supported = spec.Mechanism == ThinkingLevel && spec.AllowedLevels[norm]
	case FamilyImage:
		spec := ImageSpecFor(model)
		supported = spec.SupportsThinking && spec.ThinkingLevels[norm]
	}
	if !supported {
		return fmt.Errorf("模型 %s 不支持 URL 思考等级 %s，请改为支持的等级或省略该路径参数", model, norm)
	}
	return nil
}

// ThinkingOverrideStrategy 在单次请求内覆盖思考档位（最高优先级），其余行为委托原模型家族策略。
type ThinkingOverrideStrategy struct {
	ModelStrategy
	Level string
}

func (s ThinkingOverrideStrategy) Enhance(req *GeminiRequest, cfg config.ConfigProvider) {
	if req == nil || req.Unadjusted {
		s.ModelStrategy.Enhance(req, cfg)
		return
	}
	if req.GenerationConfig == nil {
		req.GenerationConfig = &GenerationConfig{}
	}
	norm := normalizeThinkingLevelEnum(s.Level)
	if norm == "" {
		norm = s.Level
	}
	thinking := &ThinkingConfig{ThinkingLevel: norm}
	if original := req.GenerationConfig.ThinkingConfig; original != nil {
		thinking.IncludeThoughts = original.IncludeThoughts
	}
	req.GenerationConfig.ThinkingConfig = thinking
	req.URLThinkingLevel = norm
	req.SkipDefaultThinking = false
	req.ThinkingValidationErr = ""
	s.ModelStrategy.Enhance(req, cfg)
}
