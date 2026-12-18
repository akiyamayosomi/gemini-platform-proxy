package api

import (
	"errors"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type publicSearchKey struct{}

func publicSearchModel(name string, cfg config.ConfigProvider) *transform.ResolvedModel {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	resolved := transform.ResolveModel(name, cfg)
	if !resolved.IsSearch || strings.TrimSpace(resolved.ActualModel) == "" {
		return nil
	}
	spec, _ := config.ResolveModelSpec(resolved.ActualModel)
	if !spec.AllowSearch || resolved.Family == transform.FamilyAudio || spec.Family == config.ModelFamilyAudio {
		return nil
	}
	return resolved
}

// validateResolvedModelVariants 校验请求模型变体后缀与真实模型规格/入口模式的能力边界，
// 不满足时在请求入口阶段返回清晰的 400 错误文案。
func validateResolvedModelVariants(resolved *transform.ResolvedModel, adjust bool) error {
	if resolved == nil {
		return nil
	}
	switches := config.CurrentVariantSwitches()
	wantAnti := resolved.IsAntiTruncate || resolved.RequestedAntiTruncate
	if resolved.IsFake && !switches.FakeStream {
		return errors.New("当前已关闭 -假流式 后缀模型")
	}
	if wantAnti && resolved.IsSearch && !switches.AntiTruncateSearch {
		return errors.New("当前已关闭 -抗截断与搜索 后缀模型")
	}
	if wantAnti && !resolved.IsSearch && !switches.AntiTruncate {
		return errors.New("当前已关闭 -抗截断 后缀模型")
	}
	if resolved.IsSearch && !wantAnti && !switches.Search {
		return errors.New("当前已关闭 -搜索 后缀模型")
	}
	if !adjust && (resolved.IsAntiTruncate || resolved.RequestedAntiTruncate || resolved.IsSearch) {
		return errors.New("no 原样转发模式不支持 -抗截断 或 -搜索 变体模型，请去掉模型后缀或改用 yes 模式")
	}
	spec, _ := config.ResolveModelSpec(resolved.ActualModel)
	if (resolved.IsAntiTruncate || resolved.RequestedAntiTruncate) &&
		(resolved.Family != transform.FamilyText || !spec.SupportsTools) {
		return errors.New("模型 " + resolved.ActualModel + " 不支持工具调用，无法使用 -抗截断 变体")
	}
	if resolved.IsSearch && (!spec.AllowSearch || resolved.Family == transform.FamilyAudio || spec.Family == config.ModelFamilyAudio) {
		return errors.New("模型 " + resolved.ActualModel + " 不支持 Google 搜索，无法使用 -搜索 变体")
	}
	return nil
}

func preparePublicSearch(req *transform.GeminiRequest, model string) error {
	conflict := errors.New("-搜索 模型仅支持 Google 原生搜索，请关闭客户端自定义工具或改用不带 -搜索 的模型")
	if req.ToolConfig != nil && (req.ToolConfig.FunctionCallingConfig != nil || req.ToolConfig.RetrievalConfig != nil) {
		return conflict
	}
	var options map[string]any
	var keptSynthetic []transform.Tool
	for _, tool := range req.Tools {
		other := tool
		other.GoogleSearch = nil
		if req.ForcedToolName != "" && len(other.FunctionDeclarations) > 0 {
			var remaining []transform.FunctionDeclaration
			var own []transform.FunctionDeclaration
			for _, d := range other.FunctionDeclarations {
				if d.Name == req.ForcedToolName {
					own = append(own, d)
				} else {
					remaining = append(remaining, d)
				}
			}
			other.FunctionDeclarations = remaining
			if len(own) > 0 {
				keptSynthetic = append(keptSynthetic, transform.Tool{FunctionDeclarations: own})
			}
		}
		if !transform.IsToolEmpty(other) {
			return conflict
		}
		if options == nil && tool.GoogleSearch != nil {
			var ok bool
			options, ok = tool.GoogleSearch.(map[string]any)
			if !ok {
				return errors.New("Google 搜索工具的配置必须是 JSON 对象")
			}
		}
	}
	search := make(map[string]any, len(options)+1)
	for key, value := range options {
		if key != "searchTypes" && key != "search_types" {
			search[key] = value
		}
	}
	spec, _ := config.ResolveModelSpec(model)
	if spec.SearchWebAndImage {
		search["searchTypes"] = map[string]any{"webSearch": struct{}{}, "imageSearch": struct{}{}}
	}
	tools := make([]transform.Tool, 0, 1+len(keptSynthetic))
	tools = append(tools, transform.Tool{GoogleSearch: search})
	tools = append(tools, keptSynthetic...)
	req.Tools = tools
	req.GoogleSearchAlias = true
	return nil
}
