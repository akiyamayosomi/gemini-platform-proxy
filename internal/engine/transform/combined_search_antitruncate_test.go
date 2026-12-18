package transform

import (
	"reflect"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestCombinedSearchAndAntiTruncate_ValidatedModeAndNativeArgumentStream(t *testing.T) {
	st := &TextStrategy{model: "gemini-4-argon"}
	cfg := &mockConfigProvider{defaultThinkingLevel: "高"}

	// 1. 单抗截断（无内置搜索工具）：mode == "ANY"，streamFunctionCallArguments == true
	antiOnlyReq := &GeminiRequest{
		Contents:       []Content{{Role: "user", Parts: []Part{{Text: "你好"}}}},
		ForcedToolName: "vertex_emit_test",
		ForcedToolMode: config.ForcedModeRequired,
	}
	if !RequestsNativeToolArguments("gemini-4-argon", antiOnlyReq) {
		t.Fatal("单抗截断在 gemini-4-argon 上应启用 RequestsNativeToolArguments")
	}
	antiOut := st.BuildRESTRequest("gemini-4-argon", antiOnlyReq, cfg)
	if antiOut.ToolConfig == nil || antiOut.ToolConfig.FunctionCallingConfig == nil {
		t.Fatalf("toolConfig 缺失: %+v", antiOut.ToolConfig)
	}
	if antiOut.ToolConfig.FunctionCallingConfig.Mode != "ANY" || !antiOut.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatalf("单抗截断应为 mode=ANY & streamFunctionCallArguments=true, got %+v", antiOut.ToolConfig.FunctionCallingConfig)
	}

	// 2. -抗截断与搜索 同场组合：携带 GoogleSearch + 合成函数声明，mode == "VALIDATED"，
	// 且因上游不支持 Built-in tools 与流式函数参数并存，streamFunctionCallArguments 必须为 false。
	comboReq := &GeminiRequest{
		GoogleSearchAlias: true,
		Contents:          []Content{{Role: "user", Parts: []Part{{Text: "查一下最新 Go 版本"}}}},
		Tools:             []Tool{{GoogleSearch: map[string]any{}}},
		ForcedToolName:    "vertex_emit_combo",
		ForcedToolMode:    config.ForcedModeRequired,
	}
	if ForcedModeForAntiTruncate("gemini-4-argon", comboReq) != config.ForcedModeRequired {
		t.Fatal("ForcedModeForAntiTruncate 应允许 GoogleSearch 与抗截断同场启用")
	}
	if RequestsNativeToolArguments("gemini-4-argon", comboReq) {
		t.Fatal("携带内置 GoogleSearch 时不得开启 RequestsNativeToolArguments")
	}
	comboOut := st.BuildRESTRequest("gemini-4-argon", comboReq, cfg)
	if comboOut.ToolConfig == nil || comboOut.ToolConfig.FunctionCallingConfig == nil {
		t.Fatalf("组合模式 toolConfig 缺失: %+v", comboOut.ToolConfig)
	}
	if comboOut.ToolConfig.FunctionCallingConfig.Mode != "VALIDATED" {
		t.Fatalf("组合模式 functionCallingConfig.mode 应为 VALIDATED, got %q", comboOut.ToolConfig.FunctionCallingConfig.Mode)
	}
	if comboOut.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatal("组合模式携带内置 GoogleSearch 时 streamFunctionCallArguments 必须为 false")
	}
	hasSearch := false
	hasSyntheticDecl := false
	for _, tool := range comboOut.Tools {
		if tool.GoogleSearch != nil {
			hasSearch = true
		}
		for _, decl := range tool.FunctionDeclarations {
			if decl.Name == "vertex_emit_combo" && decl.ParametersJSONSchema != nil {
				hasSyntheticDecl = true
			}
		}
	}
	if !hasSearch || !hasSyntheticDecl {
		t.Fatalf("上游 payload 必须同时携带 googleSearch 与合成函数声明: %+v", comboOut.Tools)
	}

	// 3. 若混合客户端自定义函数声明：保持 streamFunctionCallArguments == false
	mixedClientFnReq := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		Tools: []Tool{
			{GoogleSearch: map[string]any{}},
			{FunctionDeclarations: []FunctionDeclaration{{Name: "client_weather"}}},
		},
		ForcedToolName: "vertex_emit_mixed",
		ForcedToolMode: config.ForcedModeRequired,
	}
	if RequestsNativeToolArguments("gemini-4-argon", mixedClientFnReq) {
		t.Fatal("存在客户端自定义函数时不应开启 RequestsNativeToolArguments")
	}
}

func TestForcedToolUnwrap_PreservesGroundingMetadata(t *testing.T) {
	grounding := map[string]any{
		"webSearchQueries": []any{"golang 1.27 release notes"},
		"groundingChunks":  []any{map[string]any{"web": map[string]any{"uri": "https://go.dev/doc/go1.27"}}},
	}

	// 流式解包保留 groundingMetadata
	u := NewForcedToolUnwrapper("vertex_emit_1", true)
	ch1 := &GeminiChunk{
		Candidates: []*Candidate{{
			Index:             0,
			Content:           &Content{Role: "model", Parts: []Part{{FunctionCall: &FunctionCall{Name: "vertex_emit_1", Args: `{"content":"第一段`, NativeTransport: true}}}},
			GroundingMetadata: grounding,
		}},
	}
	u.Rewrite(ch1)
	if len(ch1.Candidates[0].Content.Parts) != 1 || ch1.Candidates[0].Content.Parts[0].Text != "第一段" {
		t.Fatalf("首帧解包异常: %+v", ch1.Candidates[0].Content.Parts)
	}
	if !reflect.DeepEqual(ch1.Candidates[0].GroundingMetadata, grounding) {
		t.Fatalf("流式解包丢失了 groundingMetadata: %+v", ch1.Candidates[0].GroundingMetadata)
	}

	// 非流式解包保留 groundingMetadata
	resp := &GeminiResponse{
		Candidates: []*Candidate{{
			Index:             0,
			Content:           &Content{Role: "model", Parts: []Part{{FunctionCall: &FunctionCall{Name: "vertex_emit_1", Args: map[string]any{"content": "完整回答"}}}}},
			FinishReason:      "STOP",
			GroundingMetadata: grounding,
		}},
	}
	UnwrapForcedToolCall(resp, "vertex_emit_1")
	if len(resp.Candidates[0].Content.Parts) != 1 || resp.Candidates[0].Content.Parts[0].Text != "完整回答" {
		t.Fatalf("非流式解包异常: %+v", resp.Candidates[0].Content.Parts)
	}
	if !reflect.DeepEqual(resp.Candidates[0].GroundingMetadata, grounding) {
		t.Fatalf("非流式解包丢失了 groundingMetadata: %+v", resp.Candidates[0].GroundingMetadata)
	}
}
