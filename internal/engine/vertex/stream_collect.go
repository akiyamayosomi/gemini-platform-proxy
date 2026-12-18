package vertex

import (
	"context"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

// StreamChatCollect 通过流式通道接收上游分片并聚合为单个完整响应返回；
// 若流未收到正常终止原因即结束，在已有内容时返回聚合结果并标记 truncated=true。
func (c *VertexAIClient) StreamChatCollect(ctx context.Context, model string, req *transform.GeminiRequest,
	strategy transform.ModelStrategy) (*transform.GeminiResponse, bool, error) {
	var chunks []*transform.GeminiChunk
	var lastUsage *transform.UsageMetadata
	var streamErr *VertexError

	c.StreamChat(ctx, model, req, func(ch StreamChunk) bool {
		if ch.Err != nil {
			streamErr = ch.Err
			return false
		}
		if ch.Data != nil {
			if ch.Data.UsageMetadata != nil {
				lastUsage = ch.Data.UsageMetadata
			}
			if req.ToolAudit != nil {
				for _, cand := range ch.Data.Candidates {
					if cand != nil && cand.Content != nil {
						for _, p := range cand.Content.Parts {
							if p.FunctionCall != nil && p.FunctionCall.NativeTransport {
								req.ToolAudit.NativeArguments = true
							}
						}
					}
				}
			}
			if ch.StripThoughts {
				stripped := transform.StripThoughtParts(ch.Data)
				if stripped && !transform.HasVisibleOrTerminalPayload(ch.Data) {
					return true
				}
			}
			chunks = append(chunks, ch.Data)
		}
		return true
	}, strategy)

	if streamErr != nil && streamErr.Kind == "safety" {
		return nil, false, streamErr
	}

	resp, err := c.buildCompleteResponseTyped(collectChunksToParseResultTyped(chunks))
	if err != nil {
		// 无内容可交付：优先透传上游真实错误，避免把网络/协议故障伪装成空响应。
		if streamErr != nil {
			return nil, false, streamErr
		}
		return nil, false, err
	}
	if resp.UsageMetadata == nil && lastUsage != nil {
		resp.UsageMetadata = lastUsage
	}
	// 截断有两种形态：显式错误，以及干净 EOF 但始终未出现真实 finishReason。
	// 完整流必须以真实终帧收尾，否则向上层报告 truncated=true。
	truncated := streamErr != nil || !chunksHaveRealFinish(chunks)
	return resp, truncated, nil
}

// chunksHaveRealFinish 判定收集到的 chunk 中是否出现过真实 finishReason。
func chunksHaveRealFinish(chunks []*transform.GeminiChunk) bool {
	for _, ch := range chunks {
		if fr := chunkFinishReasonTyped(ch); fr != "" && fr != finishReasonUnspecified {
			return true
		}
	}
	return false
}
