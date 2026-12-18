package transform

import (
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// TestGenerateForcedToolName 覆盖名字形态与唯一性。
// The default suffix is sixteen hexadecimal characters.
func TestGenerateForcedToolName(t *testing.T) {
	name, err := GenerateForcedToolName(nil)
	if err != nil {
		t.Fatalf("GenerateForcedToolName 返回错误: %v", err)
	}
	if !strings.HasPrefix(name, ForcedToolNamePrefix) {
		t.Fatalf("名字缺少前缀: %q", name)
	}
	if got := len(name) - len(ForcedToolNamePrefix); got != 16 {
		t.Fatalf("随机段长度应为 16 位十六进制，实际 %d (%q)", got, name)
	}
	if name != strings.ToLower(name) {
		t.Fatalf("随机段应为小写十六进制: %q", name)
	}
	if !IsForcedToolName(name) {
		t.Fatalf("IsForcedToolName 未识别合成工具名: %q", name)
	}

	// 连续两次不得相同，且不与已有名冲突。
	existing := map[string]bool{name: true}
	second, err := GenerateForcedToolName(existing)
	if err != nil {
		t.Fatalf("GenerateForcedToolName 第二次返回错误: %v", err)
	}
	if second == name {
		t.Fatalf("两次生成的名字重复: %q", name)
	}
	if existing[second] {
		t.Fatalf("生成的名字与已有名冲突: %q", second)
	}

	if IsForcedToolName("search") {
		t.Fatal("普通工具名被误判为合成工具")
	}
}

func TestCollectToolNames(t *testing.T) {
	tools := []Tool{
		{FunctionDeclarations: []FunctionDeclaration{{Name: "a"}, {Name: " b "}, {Name: ""}}},
		{GoogleSearch: map[string]any{}},
		{FunctionDeclarations: []FunctionDeclaration{{Name: "c"}, {Name: "a"}}},
	}
	got := CollectToolNames(tools)
	for _, want := range []string{"a", "b", "c"} {
		if !got[want] {
			t.Fatalf("未收集到函数名 %q，实际 %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("应收集 3 个函数名，实际 %d (%v)", len(got), got)
	}
}

func TestBuildForcedTool_SchemaShape(t *testing.T) {
	tool := BuildForcedTool("vertex_emit_test")
	if len(tool.FunctionDeclarations) != 1 {
		t.Fatalf("应声明 1 个函数，实际 %d", len(tool.FunctionDeclarations))
	}
	decl := tool.FunctionDeclarations[0]
	if decl.Name != "vertex_emit_test" {
		t.Fatalf("函数名不符: %q", decl.Name)
	}
	if !strings.Contains(decl.Description, "content") {
		t.Fatalf("描述应要求把回答放入 content: %q", decl.Description)
	}
	params, ok := decl.Parameters.(map[string]any)
	if !ok {
		t.Fatalf("parameters 应为 map[string]any，实际 %T", decl.Parameters)
	}
	if params["type"] != "object" {
		t.Fatalf("parameters.type 应为 object: %v", params["type"])
	}
	required, ok := params["required"].([]string)
	if !ok || len(required) != 1 || required[0] != forcedContentKey {
		t.Fatalf("required 应为 [content]: %v", params["required"])
	}
}

// TestBuildForcedTool_ThroughRESTConversion 锁定合成工具经 prepareTools 转换后的 REST Schema 形态：
// type 大写化为 OBJECT/STRING，properties 保持 JSON 对象而非数组。
func TestBuildForcedTool_ThroughRESTConversion(t *testing.T) {
	tools := prepareTools([]Tool{BuildForcedTool("vertex_emit_test")})
	if len(tools) != 1 || len(tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("prepareTools 丢弃了合成工具: %+v", tools)
	}
	params, ok := tools[0].FunctionDeclarations[0].Parameters.(map[string]any)
	if !ok {
		t.Fatalf("转换后 parameters 应为 map[string]any，实际 %T", tools[0].FunctionDeclarations[0].Parameters)
	}
	if params["type"] != "OBJECT" {
		t.Fatalf("type 应大写化为 OBJECT: %v", params["type"])
	}
	props, ok := params["properties"].(map[string]any)
	if !ok {
		t.Fatalf("REST properties 应保持为 map[string]any，实际 %T", params["properties"])
	}
	if len(props) != 1 {
		t.Fatalf("properties 应有 1 项，实际 %d", len(props))
	}
	entry, ok := props[forcedContentKey].(map[string]any)
	if !ok || entry["type"] != "STRING" {
		t.Fatalf("properties[%q] 应为 {type:STRING}: %v", forcedContentKey, props[forcedContentKey])
	}
}

func TestBuildControlMessage(t *testing.T) {
	msg := BuildControlMessage("vertex_emit_test")
	if msg.Role != "user" {
		t.Fatalf("控制指令应为 user 角色: %q", msg.Role)
	}
	if len(msg.Parts) != 1 || !strings.Contains(msg.Parts[0].Text, "vertex_emit_test") {
		t.Fatalf("控制指令应点名合成工具: %+v", msg.Parts)
	}
}

func TestForcedToolConfig_ModeOnly(t *testing.T) {
	tc := ForcedToolConfig()
	if tc == nil || tc.FunctionCallingConfig == nil {
		t.Fatal("ForcedToolConfig 返回空")
	}
	if tc.FunctionCallingConfig.Mode != "ANY" {
		t.Fatalf("mode 应为 ANY: %q", tc.FunctionCallingConfig.Mode)
	}
	if tc.FunctionCallingConfig.AllowedFunctionNames != nil {
		t.Fatalf("allowedFunctionNames 应保持 nil（依赖 omitempty 省略）: %v",
			tc.FunctionCallingConfig.AllowedFunctionNames)
	}
}

func TestForcedModeForAntiTruncate(t *testing.T) {
	userText := &GeminiRequest{Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}}}
	withFuncDecl := &GeminiRequest{Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "real"}}}}}
	withSearch := &GeminiRequest{Tools: []Tool{{GoogleSearch: map[string]any{}}}}
	withMaps := &GeminiRequest{Tools: []Tool{{GoogleMaps: map[string]any{}}}}
	withCodeExec := &GeminiRequest{Tools: []Tool{{CodeExecution: map[string]any{}}}}
	cfgNone := &GeminiRequest{ToolConfig: &ToolConfig{
		FunctionCallingConfig: &FunctionCallingConfig{Mode: "NONE"}}}
	cfgLowerNone := &GeminiRequest{ToolConfig: &ToolConfig{
		FunctionCallingConfig: &FunctionCallingConfig{Mode: "none"}}}
	cfgAuto := &GeminiRequest{ToolConfig: &ToolConfig{
		FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO"}}}

	cases := []struct {
		name  string
		model string
		req   *GeminiRequest
		want  string
	}{
		{name: "req 为 nil", model: "gemini-3.7-flash", req: nil, want: config.ForcedModeOff},
		{name: "普通文本请求启用强制档", model: "gemini-3.7-flash", req: userText, want: config.ForcedModeRequired},
		{name: "客户端真实工具=共存不跳过", model: "gemini-3.7-flash", req: withFuncDecl, want: config.ForcedModeRequired},
		{name: "内置 googleSearch=共存启用强制档(VALIDATED)", model: "gemini-3.7-flash", req: withSearch, want: config.ForcedModeRequired},
		{name: "内置 googleMaps=共存启用强制档(VALIDATED)", model: "gemini-3.7-flash", req: withMaps, want: config.ForcedModeRequired},
		{name: "内置 codeExecution=跳过", model: "gemini-3.7-flash", req: withCodeExec, want: config.ForcedModeOff},
		{name: "客户端显式 NONE=尊重", model: "gemini-3.7-flash", req: cfgNone, want: config.ForcedModeOff},
		{name: "客户端 NONE 小写=尊重", model: "gemini-3.7-flash", req: cfgLowerNone, want: config.ForcedModeOff},
		{name: "客户端 AUTO=不阻止", model: "gemini-3.7-flash", req: cfgAuto, want: config.ForcedModeRequired},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ForcedModeForAntiTruncate(c.model, c.req)
			if got != c.want {
				t.Fatalf("ForcedModeForAntiTruncate = %q, 期望 %q", got, c.want)
			}
		})
	}
}
