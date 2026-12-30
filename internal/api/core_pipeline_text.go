package api

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// errLocalStrategyValidation 标记请求在发起上游尝试前即被本地模型策略校验拦截，
// 供上层准确区分 LocalIntercept=true 与上游返回的 400 错误。
var errLocalStrategyValidation = errors.New("local strategy validation failed")

// executePipelineChat 执行非流式对话生成流程。
func (h *handler) executePipelineChat(ctx context.Context, resolved *transform.ResolvedModel, req *transform.GeminiRequest) (*transform.GeminiResponse, *vertex.VertexError) {
	effCfg := h.effectiveCfg(ctx)
	policy := config.RequestPolicyFrom(effCfg)
	if !req.Unadjusted {
		ctx = config.WithContextRequestPolicy(ctx, policy)
	}
	strategy := resolved.Strategy
	strategy.Enhance(req, effCfg)
	if err := strategy.Validate(req); err != nil {
		return nil, vertex.NewInvalidArgumentError(err.Error(), fmt.Errorf("%w: %v", errLocalStrategyValidation, err))
	}
	strategy.Prepare(req)

	// 抗截断变体、强制工具调用，或文本模型在 non_stream_mode="upstream_stream" 下：
	// 改走真流式竞速引擎再聚合，既耐受长思考与半路截断，也兼容下游 JSON 响应。
	var resp *transform.GeminiResponse
	var err error
	useUpstreamStream := AntiTruncateEnabled(resolved, req) ||
		(!req.Unadjusted && resolved.Family == transform.FamilyText && policy.NonStreamMode == config.NonStreamModeUpstreamStream)
	if useUpstreamStream {
		var truncated bool
		resp, truncated, err = h.vc.StreamChatCollect(ctx, resolved.ActualModel, req, strategy)
		if truncated {
			// partial 交付：不补假 STOP，finishReason 留空即客户端可区分的截断信号。
			log.Printf("[Server] 上游流式聚合路径交付部分内容: 模型=%s, 请求ID=%s",
				resolved.ActualModel, vertex.RequestIDFromContext(ctx))
		}
	} else {
		resp, err = h.vc.CompleteChat(ctx, resolved.ActualModel, req, strategy)
	}
	if err != nil {
		return nil, toVertexError(err)
	}
	req.ToolAudit.CaptureResponse(resp, req.ForcedToolName)
	transform.UnwrapForcedToolCall(resp, req.ForcedToolName)
	if !req.Unadjusted && effCfg != nil && effCfg.StripTrailingThoughts() {
		transform.StripLateThoughtParts(resp, map[int]bool{})
	}
	transform.CleanFinishReasonUnspecified(resp)
	if req.ForcedToolName != "" && req.ToolAudit != nil && req.ToolAudit.CallReceived &&
		!req.ToolAudit.Restored && !req.ToolAudit.PlainFallback && !responseHasVisibleContent(resp) {
		log.Printf("[ForcedTool] 非流式抗截断解包失败且无可见内容: 模型=%s, 请求ID=%s",
			resolved.ActualModel, vertex.RequestIDFromContext(ctx))
		return nil, vertex.NewNetworkError(errors.New("forced tool call unwrap failed: empty content"))
	}
	return resp, nil
}

func responseHasVisibleContent(resp *transform.GeminiResponse) bool {
	if resp == nil {
		return false
	}
	for _, cand := range resp.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			if (!p.Thought && p.Text != "") ||
				p.FunctionCall != nil || p.FunctionResponse != nil ||
				p.InlineData != nil || p.FileData != nil ||
				p.ExecutableCode != nil || p.CodeExecutionResult != nil {
				return true
			}
		}
	}
	return false
}

// ExecuteTextStream 执行文本/语言模型原生真流式 Stream 生成。
func (h *handler) ExecuteTextStream(ctx context.Context, resolved *transform.ResolvedModel, req *transform.GeminiRequest, onChunk func(chunk *transform.GeminiChunk, err *vertex.VertexError) bool) {
	effCfg := h.effectiveCfg(ctx)
	if !req.Unadjusted {
		ctx = config.WithContextRequestPolicy(ctx, config.RequestPolicyFrom(effCfg))
	}
	strategy := resolved.Strategy
	strategy.Enhance(req, effCfg)
	if err := strategy.Validate(req); err != nil {
		onChunk(nil, vertex.NewInvalidArgumentError(err.Error(), fmt.Errorf("%w: %v", errLocalStrategyValidation, err)))
		return
	}
	strategy.Prepare(req)

	// 强制模式下先缓冲普通文本（预期正文经工具调用返回）；优先模式下直接流出。
	unwrapper := transform.NewForcedToolUnwrapper(req.ForcedToolName, req.ForcedToolMode == config.ForcedModeRequired)
	defer func() { req.ToolAudit.Capture(unwrapper) }()
	stripTrailing := !req.Unadjusted && effCfg != nil && effCfg.StripTrailingThoughts()
	var bodyStarted map[int]bool
	if stripTrailing {
		bodyStarted = map[int]bool{}
	}

	h.vc.StreamChat(ctx, resolved.ActualModel, req, func(ch vertex.StreamChunk) bool {
		if ch.Err != nil {
			return onChunk(nil, ch.Err)
		}
		if ch.SegmentStart {
			unwrapper.BeginContinuationSegment()
		}
		transform.CleanFinishReasonUnspecified(ch.Data)
		unwrapper.Rewrite(ch.Data)
		if ch.StripThoughts {
			stripped := transform.StripThoughtParts(ch.Data)
			if stripped && !transform.HasVisibleOrTerminalPayload(ch.Data) {
				if ch.Data != nil && ch.Data.UsageMetadata != nil {
					updateExpressLiveUsage(ctx)
				}
				return true
			}
		} else if stripTrailing {
			if transform.StripLateThoughtParts(ch.Data, bodyStarted) && !transform.HasVisibleOrTerminalPayload(ch.Data) {
				if ch.Data != nil && ch.Data.UsageMetadata != nil {
					updateExpressLiveUsage(ctx)
				}
				return true
			}
		}
		return onChunk(ch.Data, nil)
	}, strategy)
	if ctx.Err() != nil {
		return
	}

	// 流未返回正常结束标记时，写出已缓冲的普通文本，避免内容丢失。
	if extra := unwrapper.Flush(); extra != nil {
		onChunk(extra, nil)
	}
}
