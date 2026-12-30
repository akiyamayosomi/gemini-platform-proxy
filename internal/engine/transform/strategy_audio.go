package transform

import (
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// AudioStrategy TTS 语音家族策略。
type AudioStrategy struct {
	model string
}

// Family 返回音频家族。
func (s *AudioStrategy) Family() ModelFamily { return FamilyAudio }

// FamilyStreamMode 音频 TTS 家族禁用流式通道。
func (s *AudioStrategy) FamilyStreamMode() StreamMode { return StreamModeForbidden }

// Enhance 默认注入 AUDIO 响应模态，清理音频不支持的工具，并按 unsupported_thinking_policy 处理思考配置。
func (s *AudioStrategy) Enhance(req *GeminiRequest, cfg config.ConfigProvider) {
	if req == nil || req.Unadjusted {
		return
	}
	if config.RequestPolicyFrom(cfg).StripExplicitCache {
		req.CachedContent = ""
	}
	gc := req.GenerationConfig
	if gc == nil {
		gc = &GenerationConfig{}
		req.GenerationConfig = gc
	}
	if len(gc.ResponseModalities) == 0 {
		gc.ResponseModalities = []string{"AUDIO"}
	}
	req.Tools = nil
	ApplyThinkingPolicy(req, s.model, cfg)
}

// Validate 过滤语音工具调用及所有思考配置（含 XHIGH）。
func (s *AudioStrategy) Validate(req *GeminiRequest) error {
	if req == nil {
		return nil
	}
	if len(req.Tools) > 0 {
		return fmt.Errorf("音频模型不支持工具调用")
	}
	if req.ThinkingValidationErr != "" {
		return fmt.Errorf("%s", req.ThinkingValidationErr)
	}
	if req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
		return fmt.Errorf("音频模型不支持设置 thinkingConfig")
	}
	return nil
}

// Prepare 清理语音参数并确保有 AUDIO 响应模态。
func (s *AudioStrategy) Prepare(req *GeminiRequest) {
	req.Tools = nil
	if req.GenerationConfig != nil {
		req.GenerationConfig.ThinkingConfig = nil
		if len(req.GenerationConfig.ResponseModalities) == 0 {
			req.GenerationConfig.ResponseModalities = []string{"AUDIO"}
		}
	}
}

// BuildRESTRequest 实现语音家族独占的上行 Vertex REST 请求载荷构建：
// 过滤 Tools、ToolConfig 及所有思考配置。
func (s *AudioStrategy) BuildRESTRequest(model string, req *GeminiRequest, cfg config.ConfigProvider) *GeminiRequest {
	if req == nil {
		req = &GeminiRequest{}
	}
	policy := config.RequestPolicyFrom(cfg)

	contents := sanitizeContentRolesTyped(req.Contents)
	contents = filterEmptyContentsTyped(contents)

	gc := prepareNativeGenerationConfig(req.GenerationConfig)
	if gc != nil {
		gc.ThinkingConfig = nil
		if len(gc.ResponseModalities) == 0 {
			gc.ResponseModalities = []string{"AUDIO"}
		}
	}

	cachedContent := req.CachedContent
	if policy.StripExplicitCache {
		cachedContent = ""
	}
	return &GeminiRequest{
		Contents:          contents,
		SystemInstruction: req.SystemInstruction,
		Tools:             nil, // 语音硬性过滤 Tools
		ToolConfig:        nil, // 语音硬性过滤 ToolConfig
		SafetySettings:    ResolveSafetySettings(req.SafetySettings, cfg),
		GenerationConfig:  gc,
		CachedContent:     cachedContent,
		ServiceTier:       req.ServiceTier,
		Store:             req.Store,
	}
}

// IsValidChunk 判定语音 Chunk 是否包含有效音频 InlineData 或真实安全拦截（完全忽略纯文本 Chunk）。
func (s *AudioStrategy) IsValidChunk(chunk *GeminiChunk) bool {
	if chunk == nil {
		return false
	}
	if chunk.PromptFeedback != nil && IsBlockReason(chunk.PromptFeedback.BlockReason) {
		return true
	}
	if len(chunk.Candidates) > 0 {
		for _, cand := range chunk.Candidates {
			if cand == nil {
				continue
			}
			if IsSafetyFinishReason(cand.FinishReason) {
				return true
			}
			if cand.Content != nil {
				for _, p := range cand.Content.Parts {
					if p.InlineData != nil && p.InlineData.Data != "" {
						mime := strings.ToLower(p.InlineData.MimeType)
						if mime == "" || mime == "audio" || strings.HasPrefix(mime, "audio/") {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// IsValidResponse 判定非流式语音响应是否包含有效音频 Payload 或真实安全拦截。
func (s *AudioStrategy) IsValidResponse(resp *GeminiResponse) bool {
	if resp == nil {
		return false
	}
	if resp.PromptFeedback != nil && IsBlockReason(resp.PromptFeedback.BlockReason) {
		return true
	}
	if len(resp.Candidates) > 0 {
		for _, cand := range resp.Candidates {
			if cand == nil {
				continue
			}
			if IsSafetyFinishReason(cand.FinishReason) {
				return true
			}
		}
	}
	audio := ExtractAudioTyped(resp)
	return len(audio.Bytes) > 0
}
