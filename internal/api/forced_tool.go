package api

import (
	"log"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// prepareForcedTool 为显式请求 -抗截断 或 -抗截断与搜索 变体的文本请求初始化合成工具上下文。
func (h *handler) prepareForcedTool(resolved *transform.ResolvedModel, req *transform.GeminiRequest) {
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
	if h.cfg != nil {
		settings = h.cfg.ForcedToolSettings()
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
