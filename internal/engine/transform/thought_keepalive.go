package transform

import (
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ShouldInjectUpstreamThoughts 判断是否应为 Express 流式上游自动注入 includeThoughts: true 保活：
// 仅当非透传（!req.Unadjusted）、文本家族、模型支持思考、下游未显式请求 includeThoughts==true
// 且未关闭思考（非 OFF/NONE 且非 thinkingBudget==0）时返回 true。
func ShouldInjectUpstreamThoughts(model string, req *GeminiRequest) bool {
	if req == nil || req.Unadjusted {
		return false
	}
	resolved := config.ResolveModelName(model)
	if FamilyFor(resolved) != FamilyText {
		return false
	}
	cap, ok := thinkingCapabilityFor(resolved)
	if !ok || cap.mechanism == ThinkingUnsupported {
		return false
	}
	if req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
		tc := req.GenerationConfig.ThinkingConfig
		if tc.IncludeThoughts != nil && *tc.IncludeThoughts {
			return false
		}
		level := strings.ToUpper(strings.TrimSpace(tc.ThinkingLevel))
		if level == "OFF" || level == "NONE" {
			return false
		}
		if tc.ThinkingBudget != nil && *tc.ThinkingBudget == 0 {
			return false
		}
	}
	return true
}

// InjectUpstreamThoughts 在满足保活注入条件时返回携带 includeThoughts: true 的浅拷贝请求与 true，
// 不修改调用方传入的 req 实例。
func InjectUpstreamThoughts(model string, req *GeminiRequest) (*GeminiRequest, bool) {
	if !ShouldInjectUpstreamThoughts(model, req) {
		return req, false
	}
	reqCopy := *req
	var gcCopy GenerationConfig
	if req.GenerationConfig != nil {
		gcCopy = *req.GenerationConfig
	}
	var tcCopy ThinkingConfig
	if gcCopy.ThinkingConfig != nil {
		tcCopy = *gcCopy.ThinkingConfig
	}
	include := true
	tcCopy.IncludeThoughts = &include
	gcCopy.ThinkingConfig = &tcCopy
	reqCopy.GenerationConfig = &gcCopy
	return &reqCopy, true
}

// StripThoughtParts 剥离候选中的 p.Thought == true 思考文本；
// 若该 Part 同时携带 ThoughtSignature 或 FunctionCall / InlineData 等非文本载荷，
// 则仅清除 Thought 与 Text 并保留签名及非文本载荷。无思考块时零分配返回 false。
func StripThoughtParts(chunk *GeminiChunk) bool {
	if chunk == nil || len(chunk.Candidates) == 0 {
		return false
	}
	hasThought := false
	for _, cand := range chunk.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			if p.Thought {
				hasThought = true
				break
			}
		}
		if hasThought {
			break
		}
	}
	if !hasThought {
		return false
	}

	stripped := false
	for _, cand := range chunk.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		candHasThought := false
		for _, p := range cand.Content.Parts {
			if p.Thought {
				candHasThought = true
				break
			}
		}
		if !candHasThought {
			continue
		}
		kept := make([]Part, 0, len(cand.Content.Parts))
		for _, p := range cand.Content.Parts {
			if !p.Thought {
				kept = append(kept, p)
				continue
			}
			stripped = true
			if partHasRetainedPayloadAfterThoughtStrip(p) {
				pCopy := p
				pCopy.Thought = false
				pCopy.Text = ""
				kept = append(kept, pCopy)
			}
		}
		cand.Content.Parts = kept
	}
	return stripped
}

func partHasRetainedPayloadAfterThoughtStrip(p Part) bool {
	return p.ThoughtSignature != "" ||
		p.FunctionCall != nil ||
		p.FunctionResponse != nil ||
		p.InlineData != nil ||
		p.FileData != nil ||
		p.ExecutableCode != nil ||
		p.CodeExecutionResult != nil ||
		p.VideoMetadata != nil ||
		p.MediaResolution != nil
}

// HasVisibleOrTerminalPayload 判定剥离思考后的流帧是否仍包含对下游有意义的可见内容、签名、
// 工具调用、终帧标记或 GroundingMetadata / CitationMetadata 等搜索接地元数据。
func HasVisibleOrTerminalPayload(chunk *GeminiChunk) bool {
	if chunk == nil {
		return false
	}
	if chunk.PromptFeedback != nil {
		return true
	}
	for _, cand := range chunk.Candidates {
		if cand == nil {
			continue
		}
		if cand.FinishReason != "" && cand.FinishReason != FinishReasonUnspecified {
			return true
		}
		if cand.GroundingMetadata != nil || cand.CitationMetadata != nil || cand.LogprobsResult != nil {
			return true
		}
		if cand.Content == nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			if (!p.Thought && p.Text != "") ||
				p.ThoughtSignature != "" ||
				p.FunctionCall != nil ||
				p.FunctionResponse != nil ||
				p.InlineData != nil ||
				p.FileData != nil ||
				p.ExecutableCode != nil ||
				p.CodeExecutionResult != nil {
				return true
			}
		}
	}
	return false
}
