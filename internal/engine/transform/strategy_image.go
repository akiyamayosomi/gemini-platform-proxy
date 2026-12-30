package transform

import (
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ImageStrategy 图模型家族策略。
//
// 图像请求的 imageSize 与 aspectRatio 按模型支持范围过滤；
// thinkingConfig 仅允许模型能力白名单内的档位。
type ImageStrategy struct {
	model string
}

// Family 返回图像家族。
func (s *ImageStrategy) Family() ModelFamily { return FamilyImage }

// FamilyStreamMode 图像家族默认聚合单包流（降级保护）。
func (s *ImageStrategy) FamilyStreamMode() StreamMode { return StreamModeAggregate }

// Enhance 唯一注入 imageConfig / responseModalities / thinkingConfig：
//   - imageSize：客户端未设置时用默认档位（按能力回退 1K）；
//   - responseModalities：客户端未设置时按默认配置（["TEXT","IMAGE"] 或 ["IMAGE"]）；
//   - thinkingConfig：统一经 ApplyThinkingPolicy 按模型规格与 unsupported_thinking_policy 处理。
//
// 本方法只做"默认值填充 + 思考策略判定"，白名单清洗（Tools/SafetySettings）统一由 BuildRESTRequest 唯一处理。
func (s *ImageStrategy) Enhance(req *GeminiRequest, cfg config.ConfigProvider) {
	if req == nil || req.Unadjusted {
		return
	}
	policy := config.RequestPolicyFrom(cfg)
	if policy.StripExplicitCache {
		req.CachedContent = ""
	}

	gc := req.GenerationConfig
	if gc == nil {
		gc = &GenerationConfig{}
		req.GenerationConfig = gc
	}

	ic := gc.ImageConfig
	if gc.ImageConfig == nil {
		ic = &ImageConfig{}
		gc.ImageConfig = ic
	}
	if ic.ImageSize == "" && cfg != nil {
		ic.ImageSize = ResolveImageSize(cfg.DefaultImageSize(), s.model)
	}

	if len(gc.ResponseModalities) == 0 && cfg != nil {
		if mods := ResolveResponseModalities(cfg.DefaultResponseModalities(), s.model); mods != nil {
			gc.ResponseModalities = mods
		}
	}

	ApplyThinkingPolicy(req, s.model, cfg)
}

// filterAllowedSearchTools 过滤出合法的 GoogleSearch 工具定义（生图仅支持纯搜索）：
// 仅保留 googleSearch 字段非 nil 的 Tool，硬剥离 googleMaps / googleSearchRetrieval /
// functionDeclarations 等一切其它字段；返回全新数组。
// 统一正向生成标准的 GoogleSearch{} 空结构体标记，丢弃反序列化后的原始 any 值，
// 确保类型安全且与文本家族 bindSearchAndMapsTools 的追加项对齐。
func filterAllowedSearchTools(tools []Tool) []Tool {
	for _, t := range tools {
		if t.GoogleSearch != nil {
			return []Tool{{GoogleSearch: GoogleSearch{}}}
		}
	}
	return nil
}

// Validate 校验图载荷的 thinkingConfig 合法性（严格按模型规格表，含 XHIGH）。
func (s *ImageStrategy) Validate(req *GeminiRequest) error {
	if req == nil {
		return nil
	}
	if req.ThinkingValidationErr != "" {
		return fmt.Errorf("%s", req.ThinkingValidationErr)
	}
	gc := req.GenerationConfig
	if gc == nil || gc.ThinkingConfig == nil {
		return nil
	}
	if _, errMsg := checkThinkingStrengthSupport(gc.ThinkingConfig, s.model); errMsg != "" {
		return fmt.Errorf("%s", errMsg)
	}
	return nil
}

// Prepare 保留空实现（图像家族的参数过滤统一在 BuildRESTRequest 中完成）。
func (s *ImageStrategy) Prepare(req *GeminiRequest) {}

// BuildRESTRequest 实现生图家族独占的上行 Vertex REST 请求载荷构建：
// 从零正向构建 GeminiRequest，严格按照生图模型白名单抽取参数，彻底屏蔽语言模型的思维链签名注入与无关字段。
func (s *ImageStrategy) BuildRESTRequest(model string, req *GeminiRequest, cfg config.ConfigProvider) *GeminiRequest {
	if req == nil {
		req = &GeminiRequest{}
	}

	spec := ImageSpecFor(model)
	policy := config.RequestPolicyFrom(cfg)

	// 2. 内容部分：清理角色并过滤空内容
	contents := sanitizeContentRolesTyped(req.Contents)
	contents = filterEmptyContentsTyped(contents)

	// 3. GenerationConfig：正向构建（客户端未传 GC 也构造并注入默认采样参数，对齐官方示例）
	gc := &GenerationConfig{}
	orig := req.GenerationConfig

	// 3.1 基础超参限制：缺省注入 + 采样参数 clamp（若开启 ignore_client_sampling_params 则忽略客户端值，统一用规格默认值）
	if spec.AllowTemperature {
		maxTemp := spec.MaxTemperature
		if maxTemp <= 0 {
			maxTemp = 2.0
		}
		if !policy.IgnoreClientSamplingParams && orig != nil && orig.Temperature != nil {
			t := min(max(*orig.Temperature, 0), maxTemp)
			gc.Temperature = &t
		} else if spec.DefaultTemperature != nil {
			t := *spec.DefaultTemperature
			gc.Temperature = &t
		}
	}
	if spec.AllowTopP {
		maxTopP := spec.MaxTopP
		if maxTopP <= 0 {
			maxTopP = 1.0
		}
		if !policy.IgnoreClientSamplingParams && orig != nil && orig.TopP != nil {
			p := min(max(*orig.TopP, 0), maxTopP)
			gc.TopP = &p
		} else if spec.DefaultTopP != nil {
			p := *spec.DefaultTopP
			gc.TopP = &p
		}
	}
	if (cfg != nil && cfg.ForceMaxOutputTokens()) || orig == nil || orig.MaxOutputTokens == nil {
		maxVal := spec.MaxOutputTokens
		gc.MaxOutputTokens = &maxVal
	} else {
		tokens := *orig.MaxOutputTokens
		gc.MaxOutputTokens = &tokens
	}

	if orig != nil {
		// 3.2 响应模态 (ResponseModalities)
		if len(orig.ResponseModalities) > 0 {
			modalities := make([]string, 0, len(orig.ResponseModalities))
			for _, m := range orig.ResponseModalities {
				mod := strings.ToUpper(strings.TrimSpace(m))
				if mod == "IMAGE" || mod == "TEXT" {
					modalities = append(modalities, mod)
				}
			}
			if len(modalities) > 0 {
				gc.ResponseModalities = modalities
			}
		}

		// 3.3 图像配置 (ImageConfig)：严格白名单
		if orig.ImageConfig != nil {
			origIC := orig.ImageConfig
			ic := &ImageConfig{}

			// aspectRatio 校验与回退
			if origIC.AspectRatio != "" {
				ar := strings.ToLower(strings.TrimSpace(origIC.AspectRatio))
				if spec.SupportedRatios[ar] {
					ic.AspectRatio = ar
				} else if ar == "auto" {
					// pro-image 等不支持 auto 的模型回退为 1:1
					ic.AspectRatio = "1:1"
				}
			}

			// imageSize 校验与回退（支持标准档位 512/1K/2K/4K/8K 以及 512..2048 自定义像素 WxH）
			if origIC.ImageSize != "" {
				trimmedSize := strings.TrimSpace(origIC.ImageSize)
				upperSize := strings.ToUpper(trimmedSize)
				if spec.SupportedSizes[upperSize] {
					ic.ImageSize = upperSize
				} else if customPx, ok := parseCustomImagePixelSize(trimmedSize); ok {
					ic.ImageSize = customPx
					// 自定义像素尺寸自带精确宽高比，清空固定 aspectRatio 以防上游互斥报 400
					ic.AspectRatio = ""
				} else {
					ic.ImageSize = "1K"
				}
			}

			// outputMimeType 校验
			if origIC.OutputMimeType != "" {
				mime := strings.ToLower(strings.TrimSpace(origIC.OutputMimeType))
				if spec.SupportedMimes[mime] {
					ic.OutputMimeType = mime
				}
			}

			if ic.AspectRatio != "" || ic.ImageSize != "" || ic.OutputMimeType != "" {
				gc.ImageConfig = ic
			}
		}

		// 3.4 思考配置 (ThinkingConfig)：仅支持模型按规格校验保留，不再静默降级或绕过 XHIGH。
		if orig.ThinkingConfig != nil && spec.SupportsThinking {
			if norm, errMsg := checkThinkingStrengthSupport(orig.ThinkingConfig, model); errMsg == "" {
				if hasExplicitThinkingStrength(norm) || (norm != nil && norm.IncludeThoughts != nil) {
					gc.ThinkingConfig = norm
				}
			} else {
				switch policy.UnsupportedThinkingPolicy {
				case config.UnsupportedThinkingDefault:
					gc.ThinkingConfig = resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, model, orig.ThinkingConfig.IncludeThoughts, true)
				case config.UnsupportedThinkingRemove:
					gc.ThinkingConfig = resolveRemovedThinkingStrength(orig.ThinkingConfig.IncludeThoughts, true)
				}
			}
		}
	}

	// 4. 工具配置 (Tools / ToolConfig)：仅 AllowSearch 模型正向保留 GoogleSearch
	var tools []Tool
	if req.GoogleSearchAlias && spec.AllowSearch {
		tools = req.Tools
	} else if spec.AllowSearch && len(req.Tools) > 0 {
		tools = filterAllowedSearchTools(req.Tools)
	}

	cachedContent := req.CachedContent
	if policy.StripExplicitCache {
		cachedContent = ""
	}
	return &GeminiRequest{
		Contents:          contents,
		SystemInstruction: req.SystemInstruction,
		Tools:             tools,
		ToolConfig:        nil, // 生图不保留 FunctionCalling ToolConfig
		SafetySettings:    ResolveSafetySettings(req.SafetySettings, cfg),
		GenerationConfig:  gc,
		CachedContent:     cachedContent,
		ServiceTier:       req.ServiceTier,
		Store:             req.Store,
	}
}

// isImageTextHybridModel 甄别模型是否支持图文混合输出（由模型规格 HybridTextImage 决定）。
func isImageTextHybridModel(model string) bool {
	return ImageSpecFor(model).HybridTextImage
}

// IsValidChunk 判定图像 Chunk 是否包含有效 Payload 或真实安全拦截。
func (s *ImageStrategy) IsValidChunk(chunk *GeminiChunk) bool {
	if chunk == nil {
		return false
	}
	// 优先判定 Safety 拦截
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
					// 1. 检查包含有效数据的 InlineData（MIME 包含 image/ 或为空）
					if p.InlineData != nil && p.InlineData.Data != "" {
						mime := strings.ToLower(p.InlineData.MimeType)
						if mime == "" || strings.HasPrefix(mime, "image/") {
							return true
						}
					}
					// 2. 检查 Markdown 图片链接
					if strings.Contains(p.Text, "![") && strings.Contains(p.Text, "data:image/") {
						return true
					}
					// 3. 检查思考过程或代码/功能调用
					if p.Thought || p.FunctionCall != nil || p.ExecutableCode != nil || p.CodeExecutionResult != nil {
						return true
					}
					// 4. 仅图文混合模型放行非空文本 Part，纯生图模型拒绝纯文本 Chunk
					if strings.TrimSpace(p.Text) != "" && isImageTextHybridModel(s.model) {
						return true
					}
				}
			}
		}
	}
	return false
}

// IsValidResponse 判定非流式图像响应是否包含有效交付内容（至少有 1 张图像或安全拦截）。
func (s *ImageStrategy) IsValidResponse(resp *GeminiResponse) bool {
	if resp == nil {
		return false
	}
	if resp.PromptFeedback != nil && IsBlockReason(resp.PromptFeedback.BlockReason) {
		return true
	}
	if len(resp.Candidates) > 0 {
		for _, cand := range resp.Candidates {
			if cand != nil && IsSafetyFinishReason(cand.FinishReason) {
				return true
			}
		}
	}
	// 提取出至少 1 张图像
	imgs := ExtractImagesTyped(resp)
	return len(imgs) > 0
}
