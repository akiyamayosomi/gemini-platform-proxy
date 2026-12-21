package transform

import (
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// TextStrategy 文本/思考模型家族策略。
type TextStrategy struct {
	model string
}

// Family 返回文本家族。
func (s *TextStrategy) Family() ModelFamily { return FamilyText }

// FamilyStreamMode 文本家族支持真流式。
func (s *TextStrategy) FamilyStreamMode() StreamMode { return StreamModeTrue }

// Enhance 注入 thinkingConfig 默认档位：
//   - 客户端显式传入的 thinkingConfig 优先（经过 NormalizeThinkingConfig 大写规范化与机制折算，不被覆盖）；
//   - 否则按 (DefaultThinkingLevel, model) 解析注入控制台默认值（自动→-1 预算 / 档位→level 或 budget）。
func (s *TextStrategy) Enhance(req *GeminiRequest, cfg config.ConfigProvider) {
	gc := req.GenerationConfig
	if gc == nil {
		gc = &GenerationConfig{}
		req.GenerationConfig = gc
	}
	defaultLevel := ""
	if cfg != nil {
		defaultLevel = cfg.DefaultThinkingLevel()
	}
	gc.ThinkingConfig = fillDefaultThinkingStrength(gc.ThinkingConfig, defaultLevel, s.model)
	if cfg != nil && cfg.ForceReturnThoughts() && req.FromOpenAI && !req.Unadjusted {
		if capInfo, ok := thinkingCapabilityFor(s.model); ok && capInfo.mechanism != ThinkingUnsupported {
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
}

// Validate 结合 TextModelSpec 进行强约束拦截：
//   - 若模型属于 ThinkingUnsupported 且客户端显式传入 thinkingConfig 时抛出 400 Invalid Argument；
//   - 若模型属于 ThinkingLevel 机制，校验档位是否在 Spec 准许列表（如 HIGH/MEDIUM/LOW/MINIMAL）；
//   - 校验工具透传约束。
func (s *TextStrategy) Validate(req *GeminiRequest) error {
	if req == nil {
		return nil
	}
	for _, tool := range req.Tools {
		for _, d := range tool.FunctionDeclarations {
			if d.Parameters != nil && d.ParametersJSONSchema != nil {
				return fmt.Errorf("tool %q: parameters and parametersJsonSchema are mutually exclusive", d.Name)
			}
			if d.Response != nil && d.ResponseJSONSchema != nil {
				return fmt.Errorf("tool %q: response and responseJsonSchema are mutually exclusive", d.Name)
			}
		}
	}
	spec := TextSpecFor(s.model)
	if spec.RejectExplicitCache && req.CachedContent != "" {
		name := config.NormalizeModelSpecKey(s.model)
		if name == "" {
			name = s.model
		}
		return fmt.Errorf("%s does not support explicit cachedContent", name)
	}

	if req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil && !isXHighThinking(req.GenerationConfig.ThinkingConfig) {
		tc := req.GenerationConfig.ThinkingConfig
		if spec.Mechanism == ThinkingUnsupported {
			return fmt.Errorf("thinkingConfig is not supported for model %s", s.model)
		}
		if spec.Mechanism == ThinkingLevel && tc.ThinkingLevel != "" {
			level := strings.ToUpper(strings.TrimSpace(tc.ThinkingLevel))
			if len(spec.AllowedLevels) > 0 && !spec.AllowedLevels[level] {
				return fmt.Errorf("invalid thinking level %s for model %s", level, s.model)
			}
		}
	}

	if (!spec.SupportsTools) && (len(req.Tools) > 0 || req.ToolConfig != nil) {
		return fmt.Errorf("tools and toolConfig are not supported for model %s", s.model)
	}

	return nil
}

// Prepare 保留空实现（文本家族的参数清洗与安全设置统一在 BuildRESTRequest 中完成）。
func (s *TextStrategy) Prepare(req *GeminiRequest) {}

// applyTextSamplingParams 文本家族单点采样参数处理（模型感知，纯函数）：
//   - maxOutputTokens：force_max_output_tokens → 强制注入 spec.MaxOutputTokens（忽视客户端传入值）；
//     未开启且未传 → 注入 spec.MaxOutputTokens；未开启且客户端自带 → 原样保留（不截断）；
//   - temperature：不支持模型 → nil；未传 → 注入 spec.DefaultTemperature；越界 → clamp [0, MaxTemperature]；
//   - topP：不支持模型 → nil；未传 → 注入 spec.DefaultTopP；越界 → clamp [0, MaxTopP]（MaxTopP<=0 回退 1.0）。
//
// 在 GenerationConfig 副本上执行默认值注入、范围裁剪与不支持参数剥离，保持输入只读。
func applyTextSamplingParams(gc *GenerationConfig, spec TextModelSpec, cfg config.ConfigProvider) *GenerationConfig {
	if gc == nil {
		gc = &GenerationConfig{}
	} else {
		gcCopy := *gc
		gc = &gcCopy
	}

	if (cfg != nil && cfg.ForceMaxOutputTokens()) || gc.MaxOutputTokens == nil {
		maxVal := spec.MaxOutputTokens
		gc.MaxOutputTokens = &maxVal
	}

	if !spec.AllowTemperature {
		gc.Temperature = nil
	} else if gc.Temperature == nil && spec.DefaultTemperature != nil {
		gc.Temperature = spec.DefaultTemperature
	} else if gc.Temperature != nil {
		t := *gc.Temperature
		if t < 0 {
			t = 0
		} else if t > spec.MaxTemperature {
			t = spec.MaxTemperature
		}
		gc.Temperature = &t
	}

	if !spec.AllowTopP {
		gc.TopP = nil
	} else if gc.TopP == nil && spec.DefaultTopP != nil {
		gc.TopP = spec.DefaultTopP
	} else if gc.TopP != nil {
		maxTopP := spec.MaxTopP
		if maxTopP <= 0 {
			maxTopP = 1.0
		}
		p := *gc.TopP
		if p < 0 {
			p = 0
		} else if p > maxTopP {
			p = maxTopP
		}
		gc.TopP = &p
	}

	// 模型不支持 topK 或采样惩罚参数时直接剥离，避免触发上游参数校验错误。
	if !spec.AllowTopK {
		gc.TopK = nil
	}
	if !spec.AllowPenalty {
		gc.FrequencyPenalty = nil
		gc.PresencePenalty = nil
	}

	return gc
}

// DroppedParamsFor 返回该请求发往上游前会被剥离的不支持参数名清单
// （OpenAI 兼容层命名，与 Google 文档措辞一致）。供响应头
// x-gemini-dropped-params 透出（对齐 vertex-streaming-anti-truncation），
// 与 applyTextSamplingParams 的实际剥离共用 TextModelSpec 判定，保证不漂移。
// 仅文本家族适用；未命中任何剥离时返回 nil。
func DroppedParamsFor(model string, req *GeminiRequest) []string {
	if req == nil || req.GenerationConfig == nil {
		return nil
	}
	return droppedParamsForSpec(req.GenerationConfig, TextSpecFor(model))
}

// droppedParamsForSpec 按规格表与请求实际携带的字段，返回将被剥离的参数名。
func droppedParamsForSpec(gc *GenerationConfig, spec TextModelSpec) []string {
	if gc == nil {
		return nil
	}
	var dropped []string
	if !spec.AllowTemperature && gc.Temperature != nil {
		dropped = append(dropped, "temperature")
	}
	if !spec.AllowTopP && gc.TopP != nil {
		dropped = append(dropped, "top_p")
	}
	if !spec.AllowTopK && gc.TopK != nil {
		dropped = append(dropped, "top_k")
	}
	if !spec.AllowPenalty {
		if gc.FrequencyPenalty != nil {
			dropped = append(dropped, "frequency_penalty")
		}
		if gc.PresencePenalty != nil {
			dropped = append(dropped, "presence_penalty")
		}
	}
	return dropped
}

// bindSearchAndMapsTools 文本家族搜索/地图工具追加绑定（纯函数）：
// 客户端传任意 googleSearch / googleMaps 工具 → 在原工具数组（含 functionDeclarations 等）基础上
// 追加去重后的 [googleSearch, googleMaps]（追加共存，非替换）；未触发则过滤空工具后返回。
// 客户端重复的 googleSearch / googleMaps 标记会被折叠（仅保留首个，其它字段如 functionDeclarations 不受影响）。
// googleSearchRetrieval 不计入触发条件，也不参与追加/删除（透传保留）。
// 约束：不修改原数组元素（range 拷贝上折叠标记），追加项仅空结构标记，不复制客户端字段。
func bindSearchAndMapsTools(tools []Tool) []Tool {
	if len(tools) == 0 {
		return nil
	}
	triggered := false
	for _, t := range tools {
		if t.GoogleSearch != nil || t.GoogleMaps != nil {
			triggered = true
			break
		}
	}
	if !triggered {
		return FilterEmptyTools(tools)
	}

	out := make([]Tool, 0, len(tools)+2)
	hasGS, hasGM := false, false
	for _, t := range tools {
		if t.GoogleSearch != nil {
			if hasGS {
				t.GoogleSearch = nil
			} else {
				hasGS = true
			}
		}
		if t.GoogleMaps != nil {
			if hasGM {
				t.GoogleMaps = nil
			} else {
				hasGM = true
			}
		}
		// 折叠后为空壳（纯重复标记）直接跳过，避免输出空工具
		if IsToolEmpty(t) {
			continue
		}
		out = append(out, t)
	}
	if !hasGS {
		out = append(out, Tool{GoogleSearch: GoogleSearch{}})
	}
	if !hasGM {
		out = append(out, Tool{GoogleMaps: GoogleMaps{}})
	}
	return out
}

// BuildRESTRequest 构建发往 Vertex REST 上游的文本家族请求体，处理工具协议、历史签名补齐、系统指令转换与抗截断工具注入。
func (s *TextStrategy) BuildRESTRequest(model string, req *GeminiRequest, cfg config.ConfigProvider) *GeminiRequest {
	if req == nil {
		req = &GeminiRequest{}
	}

	spec := TextSpecFor(model)
	var forcedSettings config.ForcedToolSettings

	contents := sanitizeContentRolesTyped(req.Contents)
	if spec.ConvertTrailingPrefill {
		contents = convertArgonPrefill(contents)
	}
	// 控制指令在合并相邻回合前追加至末尾。
	if req.ForcedToolName != "" {
		if req.ForcedToolSettings != nil {
			forcedSettings = *req.ForcedToolSettings
		} else if cfg != nil {
			forcedSettings = cfg.ForcedToolSettings()
		} else {
			forcedSettings = config.DefaultForcedToolSettings()
		}
		if control, enabled := BuildConfiguredControlMessage(req.ForcedToolName, req.Continuation, forcedSettings); enabled {
			contents = append(contents, control)
		}
	}
	if spec.NativeToolProtocol {
		// Keep signed model turns and part ordering exactly as supplied. Only pack
		// adjacent tool responses, without changing their IDs or order.
		contents = packParallelToolResponses(contents)
	} else {
		contents = mergeContiguousRolesTyped(contents)
	}
	contents = filterEmptyContentsTyped(contents, spec.NativeToolProtocol)
	if !spec.NativeToolProtocol {
		applyModelSignatures(contents, model)
	}
	sysInstruction := req.SystemInstruction

	// contents 不含 user 回合时，将 systemInstruction 文本转为首条 user 消息。
	if sysInstruction != nil && !contentsHasUser(contents) {
		if text := extractTextTyped(sysInstruction); text != "" {
			contents = append([]Content{{Role: "user", Parts: []Part{{Text: text}}}}, contents...)
			sysInstruction = nil
		}
	}

	// 合成工具与客户端工具共存（追加而非替换），先入列再按 REST 协议转换。
	rawTools := req.Tools
	if req.ForcedToolName != "" {
		tool := BuildForcedTool(req.ForcedToolName)
		decl := &tool.FunctionDeclarations[0]
		decl.ParametersJSONSchema, decl.Parameters = decl.Parameters, nil
		decl.Description = forcedSettings.Description
		rawTools = append(append([]Tool(nil), rawTools...), tool)
	}
	if !req.GoogleSearchAlias {
		if spec.SearchAutoBindMaps {
			rawTools = bindSearchAndMapsTools(rawTools)
		} else {
			rawTools = FilterEmptyTools(rawTools)
		}
	}
	tools := prepareTools(rawTools)
	toolConfig := prepareToolConfig(req.ToolConfig)
	// 强制档才覆盖 mode；优先档保留客户端 toolConfig（nil 时上游 payload 中整个字段不出现）。
	// 同场携带内置工具（如 GoogleSearch / GoogleMaps）与抗截断合成工具时采用 VALIDATED，
	// 允许模型先发起服务端联网搜索再经校验 Schema 调用抗截断工具返回正文。
	if req.ForcedToolMode == config.ForcedModeRequired {
		if hasBuiltinTool(tools) {
			toolConfig = ForcedValidatedToolConfig()
		} else {
			toolConfig = ForcedToolConfig()
		}
	}
	if RequestsNativeToolArguments(model, req) {
		if toolConfig == nil {
			toolConfig = &ToolConfig{}
		}
		if toolConfig.FunctionCallingConfig == nil {
			toolConfig.FunctionCallingConfig = &FunctionCallingConfig{}
		}
		toolConfig.FunctionCallingConfig.StreamFunctionCallArguments = true
	} else if toolConfig != nil && toolConfig.FunctionCallingConfig != nil {
		toolConfig.FunctionCallingConfig.StreamFunctionCallArguments = false
	}

	generation := prepareNativeGenerationConfig(applyTextSamplingParams(req.GenerationConfig, spec, cfg))
	return &GeminiRequest{
		Contents:          contents,
		SystemInstruction: sysInstruction,
		Tools:             tools,
		ToolConfig:        toolConfig,
		SafetySettings:    ResolveSafetySettings(req.SafetySettings, cfg),
		GenerationConfig:  generation,
		CachedContent:     req.CachedContent,
		ServiceTier:       req.ServiceTier,
		Store:             req.Store,
	}
}

// IsValidChunk 判定文本/思考 Chunk 是否包含有效内容或真实安全拦截。
func (s *TextStrategy) IsValidChunk(chunk *GeminiChunk) bool {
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
					if strings.TrimSpace(p.Text) != "" || p.Thought || (p.FunctionCall != nil && !p.FunctionCall.TransportPending) || (p.InlineData != nil && p.InlineData.Data != "") || p.FileData != nil || p.ExecutableCode != nil || p.CodeExecutionResult != nil {
						return true
					}
				}
			}
		}
	}
	return false
}

// IsValidResponse 判定非流式文本响应是否包含有效交付内容或真实安全拦截。
func (s *TextStrategy) IsValidResponse(resp *GeminiResponse) bool {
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
			if cand.Content != nil {
				for _, p := range cand.Content.Parts {
					if strings.TrimSpace(p.Text) != "" || p.Thought || p.FunctionCall != nil || (p.InlineData != nil && p.InlineData.Data != "") || p.FileData != nil || p.ExecutableCode != nil || p.CodeExecutionResult != nil {
						return true
					}
				}
			}
		}
	}
	return false
}
