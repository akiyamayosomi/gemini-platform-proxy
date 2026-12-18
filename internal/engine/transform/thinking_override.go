package transform

import (
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ValidateExplicitThinkingLevel 校验 URL 路径显式指定的思考档位是否受目标模型支持。
func ValidateExplicitThinkingLevel(model, level string) error {
	if level == "XHIGH" {
		return nil
	}
	supported := false
	switch FamilyFor(model) {
	case FamilyText:
		spec := TextSpecFor(model)
		supported = spec.Mechanism == ThinkingLevel && spec.AllowedLevels[level]
	case FamilyImage:
		spec := ImageSpecFor(model)
		supported = spec.SupportsThinking && spec.ThinkingLevels[level]
	}
	if !supported {
		return fmt.Errorf("模型 %s 不支持 URL 思考等级 %s，请改为支持的等级或省略该路径参数", model, level)
	}
	return nil
}

// ThinkingOverrideStrategy 在单次请求内覆盖思考档位，其余行为委托原模型家族策略。
type ThinkingOverrideStrategy struct {
	ModelStrategy
	Level string
}

func (s ThinkingOverrideStrategy) Enhance(req *GeminiRequest, cfg config.ConfigProvider) {
	if req.GenerationConfig == nil {
		req.GenerationConfig = &GenerationConfig{}
	}
	thinking := &ThinkingConfig{ThinkingLevel: s.Level}
	if original := req.GenerationConfig.ThinkingConfig; original != nil {
		thinking.IncludeThoughts = original.IncludeThoughts
	}
	req.GenerationConfig.ThinkingConfig = thinking
	s.ModelStrategy.Enhance(req, cfg)
}
