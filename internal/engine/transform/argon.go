package transform

import (
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func IsGemini4Argon(model string) bool {
	return config.NormalizeModelSpecKey(model) == "gemini-4-argon"
}

// supportsArgumentStream 查询模型规格是否支持 REST 原生工具参数流式传输。
func supportsArgumentStream(model string) bool {
	spec, _ := config.ResolveModelSpec(model)
	return spec.SupportsArgumentStream
}

// RequestsNativeToolArguments 判断当前请求是否满足纯抗截断合成工具场景下自动启用 streamFunctionCallArguments 的条件。
// Google 上游不支持在携带任何内置工具（googleSearch / googleMaps / codeExecution 等）时开启 streamFunctionCallArguments。
func RequestsNativeToolArguments(model string, req *GeminiRequest) bool {
	return req != nil && !req.Unadjusted && req.ForcedToolName != "" &&
		!req.GoogleSearchAlias &&
		canStreamForcedToolArguments(req.Tools, req.ForcedToolName) &&
		FamilyFor(model) == FamilyText && supportsArgumentStream(model)
}

// ShouldStreamToolArguments 结合请求策略判断发往上游流式接口时是否应启用 streamFunctionCallArguments：
//   - 当策略关闭 InjectStreamToolArgs（默认）时，保持既有行为，仅纯抗截断合成工具场景启用；
//   - 当策略开启 InjectStreamToolArgs 且非 /express/no（!req.Unadjusted）时，
//     只要存在外部函数工具、不存在 Google 原生/托管工具且模型规格支持流式工具参数即启用。
func ShouldStreamToolArguments(model string, req *GeminiRequest, cfg config.ConfigProvider) bool {
	if req == nil || req.Unadjusted {
		return false
	}
	policy := config.RequestPolicyFrom(cfg)
	if !policy.InjectStreamToolArgs {
		return RequestsNativeToolArguments(model, req)
	}
	hasExternal := HasExternalTool(req.Tools) || req.ForcedToolName != ""
	return shouldStreamExternalToolArguments(model, req, hasExternal, HasBuiltinTool(req.Tools))
}

func shouldStreamToolArgumentsForREST(model string, req *GeminiRequest, finalTools []Tool, policy config.EffectiveRequestPolicy) bool {
	if req == nil || req.Unadjusted {
		return false
	}
	if !policy.InjectStreamToolArgs {
		return RequestsNativeToolArguments(model, req)
	}
	return shouldStreamExternalToolArguments(model, req, HasExternalTool(finalTools), HasBuiltinTool(finalTools))
}

func shouldStreamExternalToolArguments(model string, req *GeminiRequest, hasExternal, hasBuiltin bool) bool {
	return req != nil && !req.Unadjusted &&
		hasExternal && !hasBuiltin && !req.GoogleSearchAlias &&
		FamilyFor(model) == FamilyText && supportsArgumentStream(model)
}

func canStreamForcedToolArguments(tools []Tool, forcedName string) bool {
	if hasBuiltinTool(tools) {
		return false
	}
	for _, t := range tools {
		for _, d := range t.FunctionDeclarations {
			if d.Name != "" && d.Name != forcedName {
				return false
			}
		}
	}
	return true
}

func convertArgonPrefill(contents []Content) []Content {
	if len(contents) == 0 {
		return contents
	}
	last := contents[len(contents)-1]
	if last.Role != "model" || len(last.Parts) == 0 {
		return contents
	}
	for _, p := range last.Parts {
		if !isPlainTextPart(p) || p.ThoughtSignature != "" {
			return contents
		}
	}
	out := append([]Content(nil), contents...)
	out[len(out)-1].Role = "user"
	return out
}

func applyModelSignatures(contents []Content, model string) {
	if !IsGemini4Argon(model) {
		NewSignatureResolver().ApplyContents(contents)
		return
	}
	// 原生协议模型的历史签名保持原样，不做重编码或补齐。
}
