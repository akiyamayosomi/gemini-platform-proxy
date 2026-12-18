package vertex

import (
	"encoding/json"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

// EstimatePartsTokens 对 parts 做本地 token 估算（导出给 api 层统计输出用量）。
// 与 CountTokens 使用同一套折算规则，保证输入/输出两侧口径一致。
func EstimatePartsTokens(parts []transform.Part) int {
	return estimatePartsTokensTyped(parts)
}

// EstimateRequestTokens 估算一次请求的输入 token：contents + systemInstruction + tools。
// 用于在上游未回传 usageMetadata 或 countTokens 离线估算时提供统一输入折算口径。
func EstimateRequestTokens(req *transform.GeminiRequest) int {
	if req == nil {
		return 0
	}
	total := estimateTokensTyped(req.Contents)
	if req.SystemInstruction != nil {
		total += estimatePartsTokensTyped(req.SystemInstruction.Parts)
	}
	for _, t := range req.Tools {
		total += estimateToolTokens(t)
	}
	return total
}

// estimateToolTokens 估算单个工具声明的 token 开销（函数名/描述/参数 schema 序列化）。
func estimateToolTokens(t transform.Tool) int {
	total := 0
	for _, fd := range t.FunctionDeclarations {
		total += estimateTextTokens(fd.Name)
		total += estimateTextTokens(fd.Description)
		total += estimateJSONTokens(fd.Parameters)
		total += estimateJSONTokens(fd.ParametersJSONSchema)
	}
	// 内置工具（googleSearch / codeExecution 等）无显式声明体，按固定开销估算。
	if t.GoogleSearch != nil || t.GoogleSearchRetrieval != nil || t.CodeExecution != nil ||
		t.Retrieval != nil || t.URLContext != nil || t.ComputerUse != nil ||
		t.MCPTool != nil || t.FileSearch != nil || t.GoogleMaps != nil {
		total += 32
	}
	return total
}

// estimateTokensTyped 对强类型 contents 进行纯本地 token 估算（零 map 中转）。
func estimateTokensTyped(contents []transform.Content) int {
	total := 0
	for _, cm := range contents {
		total += estimatePartsTokensTyped(cm.Parts)
	}
	return total
}

// estimatePartsTokensTyped 统计单个 content 内 parts 的 token 估算。
// 覆盖文本、内联/文件媒体，以及工具调用、工具结果、可执行代码等结构化 part，
// 避免"纯 functionCall 响应"被折算成 0 输出 token。
func estimatePartsTokensTyped(parts []transform.Part) int {
	total := 0
	for _, p := range parts {
		if p.Text != "" {
			total += estimateTextTokens(p.Text)
		}
		if p.InlineData != nil {
			total += 1024
		} else if p.FileData != nil {
			total += 1024
		}
		if p.FunctionCall != nil {
			total += estimateTextTokens(p.FunctionCall.Name)
			total += estimateJSONTokens(p.FunctionCall.Args)
		}
		if p.FunctionResponse != nil {
			total += estimateTextTokens(p.FunctionResponse.Name)
			total += estimateJSONTokens(p.FunctionResponse.Response)
			if len(p.FunctionResponse.Parts) > 0 {
				total += estimatePartsTokensTyped(p.FunctionResponse.Parts)
			}
		}
		if p.ExecutableCode != nil {
			total += estimateTextTokens(p.ExecutableCode.Code)
			total += estimateTextTokens(p.ExecutableCode.CodeLanguage)
		}
		if p.CodeExecutionResult != nil {
			total += estimateTextTokens(p.CodeExecutionResult.Output)
		}
	}
	return total
}

// estimateJSONTokens 估算任意值序列化后的 token 数；nil 返回 0，字符串直接按文本折算。
func estimateJSONTokens(v any) int {
	if v == nil {
		return 0
	}
	if s, ok := v.(string); ok {
		return estimateTextTokens(s)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return estimateTextTokens(string(b))
}

func estimateTextTokens(text string) int {
	ascii := 0
	nonAscii := 0
	for _, r := range text {
		if r <= 127 {
			ascii++
		} else {
			nonAscii++
		}
	}
	// ASCII: 0.25 token/char, 即每 4 字符 1 token
	// 非 ASCII: 1.5 token/char, 即每字符 1.5 token (nonAscii + nonAscii/2)
	return ascii/4 + nonAscii + nonAscii/2
}
