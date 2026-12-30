package api

import (
	"context"
	"log"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// prepareForcedTool 为显式请求 -抗截断 或 -抗截断与搜索 变体的文本请求初始化合成工具上下文。
func (h *handler) prepareForcedTool(resolved *transform.ResolvedModel, req *transform.GeminiRequest) {
	h.prepareForcedToolWithConfig(resolved, req, h.cfg)
}

func (h *handler) prepareForcedToolWithConfig(resolved *transform.ResolvedModel, req *transform.GeminiRequest, cfg config.ConfigProvider) {
	if resolved == nil || req == nil {
		return
	}
	req.ToolAudit = &transform.ToolTransportAudit{SkipReason: "disabled", Continuation: req.Continuation}
	if req.Unadjusted {
		req.ToolAudit.SkipReason = "request_adjustments_disabled"
		return
	}
	if resolved.Family != transform.FamilyText {
		req.ToolAudit.SkipReason = "unsupported_model_family"
		return
	}
	if !resolved.IsAntiTruncate {
		return
	}
	mode := transform.ForcedModeForAntiTruncate(resolved.ActualModel, req)
	if mode == config.ForcedModeOff {
		req.ToolAudit.SkipReason = transform.ForcedToolSkipReason(resolved.ActualModel, req)
		return
	}
	settings := config.DefaultForcedToolSettings()
	if cfg != nil {
		settings = cfg.ForcedToolSettings()
	}
	name, err := transform.GenerateForcedToolName(transform.CollectToolNames(req.Tools), settings)
	if err != nil {
		req.ToolAudit.SkipReason = "name_generation_failed"
		log.Printf("[Server] [ForcedTool] 生成抗截断合成工具名失败，本次不启用: %v", err)
		return
	}
	req.ForcedToolName = name
	req.ForcedToolSettings = &settings
	req.ForcedToolMode = mode
	req.ToolAudit.Enabled = true
	req.ToolAudit.SkipReason = ""
}

// prepareRequestToolsAndPolicy 按严格顺序执行请求级工具与容错策略：
//  1. 接管模式前置清洗（剥离显式缓存、结构化输出、客户端外部工具、强制抗截断、强制关闭搜索）；
//  2. 抗截断遇其它工具策略（先于 preparePublicSearch 与 mixed_tools_policy）；
//  3. 搜索工具准备（-搜索 / -抗截断与搜索 冲突校验或接管模式强制开启搜索）；
//  4. 抗截断合成工具注入；
//  5. 混合工具策略（在最终上行工具列表中判定，含 strip_external 清除抗截断与 strip_builtin 恢复流式参数联动）。
//
// 对 /express/no（Unadjusted=true）完全不介入。
func (h *handler) prepareRequestToolsAndPolicy(ctx context.Context, resolved *transform.ResolvedModel, req *transform.GeminiRequest) error {
	if resolved == nil || req == nil {
		return nil
	}
	if req.Unadjusted {
		h.prepareForcedToolWithConfig(resolved, req, h.cfg)
		return nil
	}
	effCfg := h.effectiveCfg(ctx)
	policy := config.RequestPolicyFrom(effCfg)

	if policy.StripExplicitCache {
		req.CachedContent = ""
	}
	if policy.StripStructuredOutput && req.GenerationConfig != nil {
		req.GenerationConfig.ResponseSchema = nil
		req.GenerationConfig.ResponseJSONSchema = nil
		mime := strings.TrimSpace(req.GenerationConfig.ResponseMimeType)
		if mime != "" && !strings.EqualFold(mime, "text/plain") {
			req.GenerationConfig.ResponseMimeType = ""
		}
	}
	if policy.StripExternalTools {
		req.Tools = transform.StripExternalTools(req.Tools)
		transform.ClearFunctionCallingConfig(req)
	}
	spec, _ := config.ResolveModelSpec(resolved.ActualModel)
	if policy.ForceAntiTruncate && resolved.Family == transform.FamilyText && spec.SupportsTools {
		resolved.IsAntiTruncate = true
	}
	if policy.SearchGroundingMode == config.SearchGroundingForceOff {
		req.Tools = transform.StripSearchAndMapsTools(req.Tools)
		req.GoogleSearchAlias = false
		resolved.IsSearch = false
	}

	skipAntiTruncate := false
	if resolved.Family == transform.FamilyText && resolved.IsAntiTruncate {
		var err error
		skipAntiTruncate, err = transform.ApplyAntiTruncateOtherToolsPolicy(req, resolved.IsSearch, policy.AntiTruncateOtherToolsPolicy)
		if err != nil {
			return err
		}
	}

	if resolved.IsSearch {
		if err := preparePublicSearch(req, resolved.ActualModel); err != nil {
			return err
		}
	} else if policy.SearchGroundingMode == config.SearchGroundingForceOn &&
		spec.AllowSearch && resolved.Family != transform.FamilyAudio && spec.Family != config.ModelFamilyAudio {
		hasGS := false
		for _, t := range req.Tools {
			if t.GoogleSearch != nil {
				hasGS = true
				break
			}
		}
		if !hasGS {
			req.Tools = append(append([]transform.Tool(nil), req.Tools...), transform.Tool{GoogleSearch: transform.GoogleSearch{}})
		}
	}

	if skipAntiTruncate {
		req.ToolAudit = &transform.ToolTransportAudit{
			SkipReason:   "other_tools",
			Continuation: req.Continuation,
		}
	} else {
		h.prepareForcedToolWithConfig(resolved, req, effCfg)
	}

	return transform.ApplyMixedToolsPolicy(req, policy.MixedToolsPolicy)
}
