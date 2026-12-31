package transform

import (
	"encoding/json"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type dummyConfig struct {
	config.ConfigProvider
}

func (d *dummyConfig) ForceMaxOutputTokens() bool { return false }
func (d *dummyConfig) ForceReturnThoughts() bool  { return false }
func (d *dummyConfig) StripTrailingThoughts() bool { return false }
func (d *dummyConfig) NonStreamMode() string { return config.DefaultNonStreamMode }
func (d *dummyConfig) UnsupportedThinkingPolicy() string { return config.DefaultUnsupportedThinkingPolicy }
func (d *dummyConfig) MixedToolsPolicy() string { return config.DefaultMixedToolsPolicy }
func (d *dummyConfig) AntiTruncateOtherToolsPolicy() string { return config.DefaultAntiTruncateOtherToolsMode }
func (d *dummyConfig) InjectStreamToolArgs() bool           { return config.DefaultInjectStreamToolArgs }
func (d *dummyConfig) ForceConvertTrailingSystem() bool     { return config.DefaultForceConvertTrailingSystem }
func (d *dummyConfig) ErrorResponseMode() string            { return config.DefaultErrorResponseMode }
func (d *dummyConfig) KeywordBlockEnabled() bool            { return false }
func (d *dummyConfig) KeywordBlockRules() string            { return "" }
func (d *dummyConfig) KeywordBlockMode() string             { return config.DefaultInterceptMode }
func (d *dummyConfig) KeywordBlockMessage() string          { return "" }
func (d *dummyConfig) MaxInputTokens() int                  { return 0 }
func (d *dummyConfig) MaxInputChars() int                   { return 0 }
func (d *dummyConfig) MaxInputMode() string                 { return config.DefaultInterceptMode }
func (d *dummyConfig) MaxInputMessage() string              { return "" }
func (d *dummyConfig) MaxDurationSeconds() int              { return 0 }
func (d *dummyConfig) MaxDurationMode() string              { return config.DefaultMaxDurationMode }
func (d *dummyConfig) MaxDurationNotice() string            { return "" }
func (d *dummyConfig) TakeoverModeSettings() config.TakeoverModeSettings {
	return config.DefaultTakeoverModeSettings()
}
func (d *dummyConfig) RequestPolicy() config.EffectiveRequestPolicy {
	return config.RegularRequestPolicy(d)
}
func (d *dummyConfig) DefaultThinkingLevel() string      { return "" }
func (d *dummyConfig) DefaultImageSize() string          { return "" }
func (d *dummyConfig) DefaultResponseModalities() string { return "" }
func (d *dummyConfig) SafetySettingsMode() string { return config.SafetyModeReplace }
func (d *dummyConfig) SafetySettings() map[string]string { return config.DefaultSafetySettings() }
func (d *dummyConfig) ForcedToolSettings() config.ForcedToolSettings {
	return config.DefaultForcedToolSettings()
}

func (d *dummyConfig) ResolveModelName(m string) string {
	return m
}

func TestBuildRESTRequest_Basic(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "hello"}}},
		},
	}
	cfg := &dummyConfig{}

	out := BuildRESTRequest("gemini-1.5-flash", req, cfg)
	if out == nil {
		t.Fatal("REST request should not be nil")
	}
	if len(out.Contents) != 1 || out.Contents[0].Role != "user" {
		t.Fatalf("invalid contents in REST request: %v", out.Contents)
	}
}

func TestBuildRESTRequest_MergeContiguousRoles(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "part1"}}},
			{Role: "user", Parts: []Part{{Text: "part2"}}},
			{Role: "model", Parts: []Part{{Text: "resp"}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)
	if len(out.Contents) != 2 {
		t.Fatalf("len(contents)=%d, want 2", len(out.Contents))
	}
}

func TestBuildRESTRequest_FilterEmptyPartsAndContents(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: ""}, {Text: "valid"}}},
			{Role: "model", Parts: []Part{{Text: ""}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)
	if len(out.Contents) != 1 {
		t.Fatalf("len(contents)=%d, want 1", len(out.Contents))
	}
}

func TestBuildRESTRequest_SystemInstructionFallback(t *testing.T) {
	req := &GeminiRequest{
		SystemInstruction: &Content{Role: "system", Parts: []Part{{Text: "you are helpful"}}},
		Contents: []Content{
			{Role: "model", Parts: []Part{{Text: "prior model output"}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)
	if len(out.Contents) != 2 {
		t.Fatalf("len(contents)=%d, want 2", len(out.Contents))
	}
	if out.Contents[0].Role != "user" {
		t.Errorf("first content role=%v, want 'user'", out.Contents[0].Role)
	}
}

func TestBuildRESTRequest_ConvertTrailingPrefillPreserved(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "hi"}}},
			{Role: "model", Parts: []Part{{Text: "partial assistant prefill"}}},
		},
	}
	out := BuildRESTRequest("gemini-4-argon", req, &dummyConfig{})
	if len(out.Contents) == 0 {
		t.Fatal("expected converted contents")
	}
	last := out.Contents[len(out.Contents)-1]
	if last.Role != "user" {
		t.Fatalf("ConvertTrailingPrefill should convert trailing model turn to user, got role=%q", last.Role)
	}
}

func TestBuildRESTRequest_ToolsRESTSchema(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "read file"}}},
		},
		Tools: []Tool{
			{
				FunctionDeclarations: []FunctionDeclaration{
					{
						Name:        "fs_read",
						Description: "Read file content",
						Parameters: map[string]any{
							"type": "object",
							"properties": map[string]any{
								"path": map[string]any{
									"type":        "string",
									"description": "File path",
								},
							},
							"required": []any{"path"},
						},
					},
				},
			},
		},
	}

	out := BuildRESTRequest("gemini-3.6-flash", req, nil)
	if out == nil || len(out.Tools) != 1 {
		t.Fatalf("expected 1 tool in REST request, got %v", out.Tools)
	}

	decls := out.Tools[0].FunctionDeclarations
	if len(decls) != 1 {
		t.Fatalf("expected 1 functionDeclaration, got %v", decls)
	}

	paramsMap, ok := decls[0].Parameters.(map[string]any)
	if !ok {
		t.Fatalf("parameters not a map: %v", decls[0].Parameters)
	}

	// Verify uppercase enum for Vertex REST Schema type
	if paramsMap["type"] != "OBJECT" {
		t.Errorf("parameters.type=%v, want 'OBJECT'", paramsMap["type"])
	}

	// Verify REST properties object format
	props, ok := paramsMap["properties"].(map[string]any)
	if !ok || len(props) != 1 {
		t.Fatalf("expected properties to be map[string]any of length 1, got %T: %v", paramsMap["properties"], paramsMap["properties"])
	}

	valMap, ok := props["path"].(map[string]any)
	if !ok || valMap["type"] != "STRING" {
		t.Errorf("properties.path.type=%v, want 'STRING'", props["path"])
	}
}

func TestBuildRESTRequest_HistoryThoughtSignatureInjection(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "Find files"}}},
			{
				Role: "model",
				Parts: []Part{
					{
						FunctionCall: &FunctionCall{
							Name: "glob",
							Args: map[string]any{"pattern": "*.go"},
						},
					},
				},
			},
			{
				Role: "user",
				Parts: []Part{
					{
						FunctionResponse: &FunctionResponse{
							Name:     "glob",
							Response: map[string]any{"result": []string{"main.go"}},
						},
					},
				},
			},
		},
	}

	t.Run("legacy model injects sentinel thoughtSignature", func(t *testing.T) {
		out := BuildRESTRequest("gemini-2.5-flash", req, nil)
		if out == nil || len(out.Contents) != 3 {
			t.Fatalf("expected 3 contents, got %v", len(out.Contents))
		}
		modelTurn := out.Contents[1]
		if modelTurn.Role != "model" || len(modelTurn.Parts) != 1 {
			t.Fatalf("unexpected model turn: %+v", modelTurn)
		}
		if modelTurn.Parts[0].ThoughtSignature == "" {
			t.Fatalf("thoughtSignature missing or empty in legacy model functionCall part: %+v", modelTurn.Parts[0])
		}
	})

	t.Run("native tool protocol model does not fabricate sentinel signature", func(t *testing.T) {
		out := BuildRESTRequest("gemini-3.6-flash", req, nil)
		if out == nil || len(out.Contents) != 3 {
			t.Fatalf("expected 3 contents, got %v", len(out.Contents))
		}
		if out.Contents[1].Parts[0].ThoughtSignature != "" {
			t.Fatalf("native tool protocol must not fabricate thoughtSignature: %+v", out.Contents[1].Parts[0])
		}
	})
}

func TestBuildRESTRequest_ToolResponseIsolation(t *testing.T) {
	geminiReq := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "Find files"}}},
			{Role: "model", Parts: []Part{{FunctionCall: &FunctionCall{Name: "glob", Args: map[string]any{"pattern": "*.go"}}}}},
			{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "glob", Response: map[string]any{"result": `["main.go"]`}}}}},
			{Role: "user", Parts: []Part{{Text: "Analyze main.go"}}},
		},
	}

	out := BuildRESTRequest("gemini-3.6-flash", geminiReq, nil)
	if out == nil {
		t.Fatal("out should not be nil")
	}

	// 验证 4 个独立的 content 节点 (user -> model -> user(functionResponse) -> user(follow-up text))
	if len(out.Contents) != 4 {
		t.Fatalf("len(contents)=%d, want 4 (functionResponse must NOT be merged with follow-up user text)", len(out.Contents))
	}

	// 节点 2: tool response Content
	toolContent := out.Contents[2]
	if toolContent.Role != "user" {
		t.Fatalf("content[2] role=%v, want 'user'", toolContent.Role)
	}
	if len(toolContent.Parts) != 1 {
		t.Fatalf("len(toolParts)=%d, want 1", len(toolContent.Parts))
	}
	pTool := toolContent.Parts[0]
	fr := pTool.FunctionResponse
	if fr == nil {
		t.Fatalf("missing functionResponse in pTool: %+v", pTool)
	}
	if fr.Name != "glob" {
		t.Errorf("functionResponse.name=%v, want 'glob'", fr.Name)
	}
	respMap, ok := fr.Response.(map[string]any)
	if !ok {
		t.Fatalf("functionResponse.response must be a map, got %T (%v)", fr.Response, fr.Response)
	}
	if _, hasResult := respMap["result"]; !hasResult && len(respMap) == 0 {
		t.Errorf("functionResponse.response map is empty")
	}

	// 节点 3: follow-up user Content
	userContent := out.Contents[3]
	if userContent.Role != "user" {
		t.Fatalf("content[3] role=%v, want 'user'", userContent.Role)
	}
	if len(userContent.Parts) != 1 {
		t.Fatalf("len(userParts)=%d, want 1", len(userContent.Parts))
	}
	if userContent.Parts[0].Text != "Analyze main.go" {
		t.Errorf("content[3] part text=%v, want 'Analyze main.go'", userContent.Parts[0].Text)
	}
}

func TestBuildRESTRequest_MultipleParallelToolResponsesMerged(t *testing.T) {
	geminiReq := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "Find and read files"}}},
			{Role: "model", Parts: []Part{
				{FunctionCall: &FunctionCall{Name: "glob", Args: map[string]any{"pattern": "*.go"}}},
				{FunctionCall: &FunctionCall{Name: "read", Args: map[string]any{"path": "main.go"}}},
			}},
			{Role: "user", Parts: []Part{
				{FunctionResponse: &FunctionResponse{Name: "glob", Response: map[string]any{"result": `["main.go"]`}}},
				{FunctionResponse: &FunctionResponse{Name: "read", Response: map[string]any{"result": "package main"}}},
			}},
			{Role: "user", Parts: []Part{{Text: "Analyze the content"}}},
		},
	}

	out := BuildRESTRequest("gemini-3.6-flash", geminiReq, nil)
	if out == nil {
		t.Fatal("out should not be nil")
	}

	// 期望 4 个 Content 节点：
	// 0: user ("Find and read files")
	// 1: model (2 functionCalls)
	// 2: user (2 functionResponses 合并到同一个 Content 中！)
	// 3: user ("Analyze the content" 隔离保持独立)
	if len(out.Contents) != 4 {
		t.Fatalf("len(contents)=%d, want 4 (multiple consecutive functionResponses MUST be merged into 1 Content)", len(out.Contents))
	}

	toolContent := out.Contents[2]
	if toolContent.Role != "user" {
		t.Fatalf("content[2] role=%v, want 'user'", toolContent.Role)
	}
	if len(toolContent.Parts) != 2 {
		t.Fatalf("len(toolParts)=%d, want 2 (both tool responses merged into 1 turn)", len(toolContent.Parts))
	}

	// 校验第 1 个 part 是 glob
	fr0 := toolContent.Parts[0].FunctionResponse
	if fr0 == nil || fr0.Name != "glob" {
		t.Errorf("fr0 name=%v, want 'glob'", fr0)
	}

	// 校验第 2 个 part 是 read
	fr1 := toolContent.Parts[1].FunctionResponse
	if fr1 == nil || fr1.Name != "read" {
		t.Errorf("fr1 name=%v, want 'read'", fr1)
	}

	// 校验 follow-up user text 节点 3 独立存在
	userContent := out.Contents[3]
	if userContent.Role != "user" {
		t.Fatalf("content[3] role=%v, want 'user'", userContent.Role)
	}
	if len(userContent.Parts) != 1 {
		t.Fatalf("len(userParts)=%d, want 1", len(userContent.Parts))
	}
	if userContent.Parts[0].Text != "Analyze the content" {
		t.Errorf("content[3] part text=%v, want 'Analyze the content'", userContent.Parts[0].Text)
	}
}

func TestBuildRESTRequest_DefaultSafetySettings(t *testing.T) {
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "Draw a picture"}}},
		},
	}
	cfg := &dummyConfig{}

	t.Run("image family outputs fixed 4xOFF safety settings", func(t *testing.T) {
		out := BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		if out == nil {
			t.Fatal("out is nil")
		}
		settings := out.SafetySettings
		if len(settings) != 4 {
			t.Fatalf("expected 4 fixed safety settings, got %d: %v", len(settings), settings)
		}
		for _, s := range settings {
			if s.Threshold != "OFF" {
				t.Errorf("expected OFF threshold, got %s", s.Threshold)
			}
		}
	})

	t.Run("text family outputs fixed 4xOFF without JAILBREAK / CIVIC_INTEGRITY", func(t *testing.T) {
		out := BuildRESTRequest("gemini-2.5-flash", req, cfg)
		if out == nil {
			t.Fatal("out is nil")
		}
		settings := out.SafetySettings
		if len(settings) != 4 {
			t.Fatalf("expected 4 fixed safety settings, got %d: %v", len(settings), settings)
		}
		for _, s := range settings {
			if s.Category == "HARM_CATEGORY_JAILBREAK" || s.Category == "HARM_CATEGORY_CIVIC_INTEGRITY" {
				t.Errorf("unexpected purged category %s in fixed list", s.Category)
			}
			if s.Threshold != "OFF" {
				t.Errorf("expected OFF threshold, got %s", s.Threshold)
			}
		}
	})

	t.Run("client-provided safety settings are ignored", func(t *testing.T) {
		clientReq := &GeminiRequest{
			Contents: []Content{
				{Role: "user", Parts: []Part{{Text: "Draw a picture"}}},
			},
			SafetySettings: []SafetySetting{
				{Category: "HARM_CATEGORY_JAILBREAK", Threshold: "BLOCK_NONE"},
				{Category: "CUSTOM", Threshold: "BLOCK_LOW_AND_ABOVE"},
			},
		}
		out := BuildRESTRequest("gemini-2.5-flash", clientReq, cfg)
		settings := out.SafetySettings
		if len(settings) != 4 {
			t.Fatalf("expected 4 fixed safety settings ignoring client input, got %d: %v", len(settings), settings)
		}
	})
}

func TestSanitizeContentRolesTyped(t *testing.T) {
	cases := []struct {
		name     string
		input    []Content
		expected []string // 期望的各 content role
	}{
		{
			name:     "empty string defaults to user",
			input:    []Content{{Role: "", Parts: []Part{{Text: "hi"}}}},
			expected: []string{"user"},
		},
		{
			name:     "whitespace-only defaults to user",
			input:    []Content{{Role: "   ", Parts: []Part{{Text: "hi"}}}},
			expected: []string{"user"},
		},
		{
			name: "valid roles preserved",
			input: []Content{
				{Role: "user", Parts: []Part{{Text: "q"}}},
				{Role: "model", Parts: []Part{{Text: "a"}}},
			},
			expected: []string{"user", "model"},
		},
		{
			name: "mixed empty and valid",
			input: []Content{
				{Role: "", Parts: []Part{{Text: "turn1"}}},
				{Role: "model", Parts: []Part{{Text: "resp"}}},
				{Role: "  ", Parts: []Part{{Text: "turn2"}}},
			},
			expected: []string{"user", "model", "user"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeContentRolesTyped(tc.input)
			for i, want := range tc.expected {
				if got[i].Role != want {
					t.Errorf("content[%d] role = %q, want %q", i, got[i].Role, want)
				}
			}
		})
	}
}

func TestBuildRESTRequest_EmptyRoleSanitized(t *testing.T) {
	// 场景：Gemini 原生 REST 客户端省略 role 字段
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "", Parts: []Part{{Text: "Hello TTS"}}},
		},
		GenerationConfig: &GenerationConfig{
			ResponseModalities: []string{"AUDIO"},
		},
	}
	out := BuildRESTRequest("gemini-3.1-flash-tts-preview", req, nil)

	if len(out.Contents) != 1 {
		t.Fatalf("expected 1 content, got %d", len(out.Contents))
	}
	if out.Contents[0].Role != "user" {
		t.Errorf("empty role should default to 'user', got %q", out.Contents[0].Role)
	}
}

func TestBuildRESTRequest_WhitespaceRoleSanitized(t *testing.T) {
	// 场景：role 为纯空白
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "   ", Parts: []Part{{Text: "hi"}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)

	if out.Contents[0].Role != "user" {
		t.Errorf("whitespace-only role should default to 'user', got %q", out.Contents[0].Role)
	}
}

func TestBuildRESTRequest_ValidRolePreserved(t *testing.T) {
	// 场景：合法 role 不被改动
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "q"}}},
			{Role: "model", Parts: []Part{{Text: "a"}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)

	if out.Contents[0].Role != "user" {
		t.Errorf("user role should be preserved, got %q", out.Contents[0].Role)
	}
	if out.Contents[1].Role != "model" {
		t.Errorf("model role should be preserved, got %q", out.Contents[1].Role)
	}
}

func TestBuildRESTRequest_EmptyRoleMergeOrder(t *testing.T) {
	// 两条空 Role 的相邻 content 先补全为 "user" 再合并为单条消息。
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "", Parts: []Part{{Text: "turn1"}}},
			{Role: "", Parts: []Part{{Text: "turn2"}}},
		},
	}
	out := BuildRESTRequest("gemini-pro", req, nil)

	// 验证输出中所有 content 的 Role 均为 "user"
	for i, c := range out.Contents {
		if c.Role != "user" {
			t.Errorf("content[%d] role should be 'user', got %q", i, c.Role)
		}
	}
}

func TestBuildRESTRequest_NormalizesInlineData(t *testing.T) {
	// 模拟客户端传入 snake_case 键 + Data URI 前缀 + 夹杂换行的多模态请求，
	// 经 DTO 反序列化归一与文本家族 BuildRESTRequest 透传后，上行 payload 必须纯净。
	raw := `{
		"contents": [{
			"role": "user",
			"parts": [{
				"inline_data": {
					"mime_type": "image/png",
					"data": "data:image/png;base64,YWJj\n"
				}
			}]
		}]
	}`
	var req GeminiRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	cfg := &dummyConfig{}

	out := BuildRESTRequest("gemini-1.5-flash", &req, cfg)
	if out == nil {
		t.Fatal("out should not be nil")
	}
	if len(out.Contents) != 1 {
		t.Fatalf("expected 1 content, got %d", len(out.Contents))
	}
	parts := out.Contents[0].Parts
	if len(parts) != 1 || parts[0].InlineData == nil {
		t.Fatalf("expected 1 inlineData part, got %+v", parts)
	}
	got := parts[0].InlineData.Data
	if got != "YWJj" {
		t.Errorf("inlineData.data 未规范化: %q，期望 YWJj（无 URI 前缀、无空白、padding 完整）", got)
	}
	if parts[0].InlineData.MimeType != "image/png" {
		t.Errorf("inlineData.mimeType=%q，期望 image/png", parts[0].InlineData.MimeType)
	}
}
