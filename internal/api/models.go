package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const (
	defaultModelInputTokenLimit  = 1048576
	defaultModelOutputTokenLimit = 65536
)

// supportedGenerationMethods 返回模型条目声明的支持方法（本代理统一支持这三种）。
func supportedGenerationMethods() []any {
	return []any{"generateContent", "streamGenerateContent", "countTokens"}
}

// modelTokenLimits 返回模型的输入与输出 token 上限。
func modelTokenLimits(name string) (inputLimit, outputLimit int) {
	resolved := transform.ResolveModel(name, nil)
	spec, _ := config.ResolveModelSpec(resolved.ActualModel)
	inputLimit = spec.InputTokenLimit
	if inputLimit <= 0 {
		inputLimit = defaultModelInputTokenLimit
	}
	outputLimit = spec.MaxOutputTokens
	if outputLimit <= 0 {
		outputLimit = defaultModelOutputTokenLimit
	}
	return inputLimit, outputLimit
}

// geminiModelInfo 构造单个 Gemini 模型描述条目，包含客户端筛选所需的 supportedGenerationMethods。
func geminiModelInfo(name string) map[string]any {
	inputLimit, outputLimit := modelTokenLimits(name)
	return map[string]any{
		"name":                       "models/" + name,
		"version":                    name,
		"displayName":                name,
		"description":                "Vertex AI Express model",
		"inputTokenLimit":            inputLimit,
		"outputTokenLimit":           outputLimit,
		"supportedGenerationMethods": supportedGenerationMethods(),
	}
}

// modelsListCreated 是模型清单条目的 created 时间戳（进程启动时刻确定，保持幂等）。
// 模型清单是静态配置，无真实创建时间语义。
var modelsListCreated = time.Now().Unix() //nolint:gochecknoglobals

// openaiModelEntry 构造单个 OpenAI 模型描述条目。
func openaiModelEntry(name string) map[string]any {
	return map[string]any{
		"id":       name,
		"object":   "model",
		"created":  modelsListCreated,
		"owned_by": "gemini-platform-proxy",
	}
}

// writeModelsList 写出模型清单；adjust=false 时排除变体模型，hybrid=true 时同时返回 Gemini 与 OpenAI 列表字段。
func writeModelsList(w http.ResponseWriter, cfg config.ConfigProvider, adjust, hybrid bool) {
	models := cfg.ModelsWithVariants()
	gemini := make([]any, 0, len(models))
	var openai []any
	if hybrid {
		openai = make([]any, 0, len(models))
	}
	appendModel := func(name string) {
		gemini = append(gemini, geminiModelInfo(name))
		if hybrid {
			openai = append(openai, openaiModelEntry(name))
		}
	}
	for _, m := range models {
		resolved := transform.ResolveModel(m, cfg)
		if !adjust && (resolved.IsAntiTruncate || resolved.RequestedAntiTruncate || resolved.IsSearch) {
			continue
		}
		appendModel(m)
	}
	resp := map[string]any{"models": gemini}
	if hybrid {
		resp["object"] = "list"
		resp["data"] = openai
	}
	writeJSON(w, http.StatusOK, resp)
}

// writeModelInfo 写出单个模型的详情响应。
func writeModelInfo(w http.ResponseWriter, cfg config.ConfigProvider, modelName string, adjust, hybrid bool) {
	name := strings.TrimPrefix(modelName, "models/")
	notFound := func() {
		safeName := truncateRunes(sanitizeOutboundErrorText(modelName, true), 120)
		spec := proxyError{
			HTTPStatus:   http.StatusNotFound,
			ErrorCode:    "model_not_found",
			OpenAIType:   transform.OpenAIErrTypeInvalidRequest,
			GeminiStatus: vertex.StatusNotFound,
			Translation:  "模型 '" + safeName + "' 不存在或当前入口不支持该变体",
			Suggestion:   "请调用 /models 接口查看当前可用模型列表并核对模型名称",
		}
		applyCommonErrorHeaders(w, spec, false)
		_ = writeJSON(w, http.StatusNotFound, spec.geminiPayload())
	}
	resolved := transform.ResolveModel(name, cfg)
	if validateResolvedModelVariants(resolved, adjust) != nil {
		notFound()
		return
	}
	known := false
	for _, m := range cfg.ModelsWithVariants() {
		if m == name || cfg.ResolveModelName(m) == name {
			known = true
			break
		}
	}
	if !known {
		for _, bm := range cfg.BaseModels() {
			if bm == resolved.ActualModel || cfg.ResolveModelName(bm) == resolved.ActualModel {
				known = true
				break
			}
		}
	}
	if !known {
		notFound()
		return
	}
	info := geminiModelInfo(name)
	if hybrid {
		info["id"] = name
		info["object"] = "model"
		info["created"] = modelsListCreated
		info["owned_by"] = "gemini-platform-proxy"
	}
	writeJSON(w, http.StatusOK, info)
}
