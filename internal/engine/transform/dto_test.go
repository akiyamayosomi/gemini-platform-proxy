package transform

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolConfig_UnmarshalJSON_DualAlias(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantMode string
		wantRet  bool
		wantSN   string
	}{
		{
			name:     "camelCase retrievalConfig only",
			raw:      `{"retrievalConfig": {"disableAttribution": true}}`,
			wantMode: "",
			wantRet:  true,
		},
		{
			name:     "snake_case retrieval_config fallback",
			raw:      `{"retrieval_config": {"googleSearchRetrieval": {}}}`,
			wantMode: "",
			wantRet:  true,
		},
		{
			name:     "camelCase wins when both keys present",
			raw:      `{"retrievalConfig": {"camel": 1}, "retrieval_config": {"snake": 1}}`,
			wantMode: "",
			wantRet:  true,
			wantSN:   "camel",
		},
		{
			name:     "functionCallingConfig preserved",
			raw:      `{"functionCallingConfig": {"mode": "AUTO", "allowedFunctionNames": ["f1"]}}`,
			wantMode: "AUTO",
			wantRet:  false,
		},
		{
			name:     "combined functionCallingConfig and retrievalConfig",
			raw:      `{"functionCallingConfig": {"mode": "NONE"}, "retrievalConfig": {"disableAttribution": false}}`,
			wantMode: "NONE",
			wantRet:  true,
		},
		{
			name:     "empty object",
			raw:      `{}`,
			wantMode: "",
			wantRet:  false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var tc ToolConfig
			if err := json.Unmarshal([]byte(c.raw), &tc); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if c.wantMode == "" {
				if tc.FunctionCallingConfig != nil {
					t.Fatalf("expected nil FunctionCallingConfig, got %v", tc.FunctionCallingConfig)
				}
			} else {
				if tc.FunctionCallingConfig == nil || tc.FunctionCallingConfig.Mode != c.wantMode {
					t.Fatalf("expected mode %q, got %v", c.wantMode, tc.FunctionCallingConfig)
				}
			}
			if !c.wantRet {
				if tc.RetrievalConfig != nil {
					t.Fatalf("expected nil RetrievalConfig, got %v", tc.RetrievalConfig)
				}
				return
			}
			if tc.RetrievalConfig == nil {
				t.Fatalf("expected non-nil RetrievalConfig")
			}
			if c.wantSN != "" {
				m, ok := tc.RetrievalConfig.(map[string]any)
				if !ok {
					t.Fatalf("expected map RetrievalConfig, got %T", tc.RetrievalConfig)
				}
				if _, ok := m[c.wantSN]; !ok {
					t.Fatalf("expected key %q in RetrievalConfig, got %v", c.wantSN, m)
				}
			}
		})
	}
}

func TestToolConfig_MarshalJSON_CamelCaseOnly(t *testing.T) {
	tc := &ToolConfig{
		FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO"},
		RetrievalConfig:       map[string]any{"disableAttribution": true},
	}
	b, err := json.Marshal(tc)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := m["retrievalConfig"]; !ok {
		t.Fatalf("expected camelCase retrievalConfig in marshal output, got %s", b)
	}
	if _, ok := m["retrieval_config"]; ok {
		t.Fatalf("snake_case key must not appear in marshal output, got %s", b)
	}
	if fcc, ok := m["functionCallingConfig"].(map[string]any); !ok || fcc["mode"] != "AUTO" {
		t.Fatalf("functionCallingConfig not preserved in marshal output, got %s", b)
	}
}

func TestToolConfig_UnmarshalJSON_CaseInsensitive(t *testing.T) {
	// 对齐 encoding/json 原语义：精确键缺失时大小写不敏感回退匹配
	cases := []struct {
		name     string
		raw      string
		wantMode string
		wantRet  bool
	}{
		{
			name:     "UPPERCASE functionCallingConfig matches",
			raw:      `{"FUNCTIONCALLINGCONFIG": {"mode": "AUTO"}}`,
			wantMode: "AUTO",
		},
		{
			name:    "UPPERCASE RETRIEVALCONFIG matches",
			raw:     `{"RETRIEVALCONFIG": {"disableAttribution": true}}`,
			wantRet: true,
		},
		{
			name:    "mixed case retrieval_config matches",
			raw:     `{"Retrieval_Config": {"googleSearchRetrieval": {}}}`,
			wantRet: true,
		},
		{
			name:    "exact camelCase still wins over folded match",
			raw:     `{"retrievalConfig": {"camel": 1}, "RETRIEVALCONFIG": {"upper": 1}}`,
			wantRet: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var tc ToolConfig
			if err := json.Unmarshal([]byte(c.raw), &tc); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if c.wantMode == "" {
				if tc.FunctionCallingConfig != nil {
					t.Fatalf("expected nil FunctionCallingConfig, got %v", tc.FunctionCallingConfig)
				}
			} else if tc.FunctionCallingConfig == nil || tc.FunctionCallingConfig.Mode != c.wantMode {
				t.Fatalf("expected mode %q, got %v", c.wantMode, tc.FunctionCallingConfig)
			}
			if !c.wantRet {
				if tc.RetrievalConfig != nil {
					t.Fatalf("expected nil RetrievalConfig, got %v", tc.RetrievalConfig)
				}
				return
			}
			if tc.RetrievalConfig == nil {
				t.Fatalf("expected non-nil RetrievalConfig")
			}
			if c.name == "exact camelCase still wins over folded match" {
				m, ok := tc.RetrievalConfig.(map[string]any)
				if !ok {
					t.Fatalf("expected map RetrievalConfig, got %T", tc.RetrievalConfig)
				}
				if _, ok := m["camel"]; !ok {
					t.Fatalf("expected camelCase key to win, got %v", m)
				}
			}
		})
	}
}

func TestTool_JSONTagsCamelCase(t *testing.T) {
	// 固化 Tool 字段 tag 均为 camelCase 且与官方字段名一致（防止回归）
	tool := Tool{
		GoogleSearch:          GoogleSearch{},
		GoogleMaps:            GoogleMaps{},
		GoogleSearchRetrieval: GoogleSearch{},
		CodeExecution:         GoogleSearch{},
		Retrieval:             GoogleSearch{},
		FunctionDeclarations:  []FunctionDeclaration{{Name: "fn"}},
	}
	b, err := json.Marshal(tool)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	for _, key := range []string{
		"googleSearch", "googleMaps", "googleSearchRetrieval",
		"codeExecution", "retrieval", "functionDeclarations",
	} {
		if !jsonContains(b, key) {
			t.Fatalf("expected key %q in marshal output, got %s", key, b)
		}
	}
}

func jsonContains(b []byte, key string) bool {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return false
	}
	_, ok := m[key]
	return ok
}

func TestInlineData_UnmarshalJSON_DualAlias(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantType string
		wantData string
	}{
		{
			name:     "snake_case with data uri prefix",
			raw:      `{"mime_type": "image/jpeg", "data": "data:image/jpeg;base64,YWJj"}`,
			wantType: "image/jpeg",
			wantData: "YWJj",
		},
		{
			name:     "camelCase wins over snake_case",
			raw:      `{"mimeType": "image/png", "mime_type": "image/jpeg", "data": "YQ=="}`,
			wantType: "image/png",
			wantData: "YQ==",
		},
		{
			name:     "case insensitive fold",
			raw:      `{"MIME_TYPE": "image/gif", "DATA": "Z2lm"}`,
			wantType: "image/gif",
			wantData: "Z2lm",
		},
		{
			name:     "interior whitespace stripped",
			raw:      `{"mimeType": "image/png", "data": "YW Jj"}`,
			wantType: "image/png",
			wantData: "YWJj",
		},
		{
			name:     "empty object",
			raw:      `{}`,
			wantType: "",
			wantData: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var d InlineData
			if err := json.Unmarshal([]byte(c.raw), &d); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if d.MimeType != c.wantType || d.Data != c.wantData {
				t.Errorf("got %+v，期望 MimeType=%q Data=%q", d, c.wantType, c.wantData)
			}
		})
	}
}

func TestFileData_UnmarshalJSON_DualAlias(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantURI  string
		wantType string
	}{
		{
			name:     "snake_case",
			raw:      `{"file_uri": "gs://bucket/file.mp3", "mime_type": "audio/mp3"}`,
			wantURI:  "gs://bucket/file.mp3",
			wantType: "audio/mp3",
		},
		{
			name:     "camelCase wins over snake_case",
			raw:      `{"fileUri": "gs://bucket/a.mp3", "file_uri": "gs://bucket/b.mp3", "mimeType": "audio/wav"}`,
			wantURI:  "gs://bucket/a.mp3",
			wantType: "audio/wav",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var d FileData
			if err := json.Unmarshal([]byte(c.raw), &d); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if d.FileURI != c.wantURI || d.MimeType != c.wantType {
				t.Errorf("got %+v，期望 FileURI=%q MimeType=%q", d, c.wantURI, c.wantType)
			}
		})
	}
}

func TestPart_UnmarshalJSON_DualAlias(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantDat string
		wantURI string
		wantSig string
	}{
		{
			name:    "snake_case full aliases",
			raw:     `{"inline_data": {"mime_type": "image/jpeg", "data": "data:image/jpeg;base64,YWJj"}, "file_data": {"file_uri": "gs://b/f.mp3", "mime_type": "audio/mp3"}, "thought_signature": "c2ln"}`,
			wantDat: "YWJj",
			wantURI: "gs://b/f.mp3",
			wantSig: "c2ln",
		},
		{
			name:    "camelCase wins over snake_case",
			raw:     `{"inlineData": {"mimeType": "image/png", "data": "YQ=="}, "inline_data": {"mime_type": "image/jpeg", "data": "YmJi"}}`,
			wantDat: "YQ==",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var p Part
			if err := json.Unmarshal([]byte(c.raw), &p); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if c.wantDat != "" && (p.InlineData == nil || p.InlineData.Data != c.wantDat) {
				t.Errorf("inlineData=%v，期望 data=%q", p.InlineData, c.wantDat)
			}
			if c.wantURI != "" && (p.FileData == nil || p.FileData.FileURI != c.wantURI) {
				t.Errorf("fileData=%v，期望 fileUri=%q", p.FileData, c.wantURI)
			}
			if c.wantSig != "" && p.ThoughtSignature != c.wantSig {
				t.Errorf("thoughtSignature=%q，期望 %q", p.ThoughtSignature, c.wantSig)
			}
		})
	}
}

func TestPart_UnmarshalJSON_ToolFieldAliases(t *testing.T) {
	raw := `{
		"function_call": {"name": "fn", "args": {"a": 1}, "id": "call-1"},
		"function_response": {"name": "fn", "response": {"result": 42}, "id": "resp-1"},
		"executable_code": {"code": "print(1)", "codeLanguage": "PYTHON"},
		"code_execution_result": {"output": "1", "outcome": "OUTCOME_OK"},
		"video_metadata": {"startOffset": {"seconds": 0}}
	}`
	var p Part
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if p.FunctionCall == nil || p.FunctionCall.Name != "fn" || p.FunctionCall.ID != "call-1" {
		t.Errorf("function_call 别名丢失: %+v", p.FunctionCall)
	}
	if p.FunctionResponse == nil || p.FunctionResponse.Name != "fn" || p.FunctionResponse.ID != "resp-1" {
		t.Errorf("function_response 别名丢失: %+v", p.FunctionResponse)
	}
	if p.ExecutableCode == nil || p.ExecutableCode.Code != "print(1)" || p.ExecutableCode.CodeLanguage != "PYTHON" {
		t.Errorf("executable_code 别名丢失: %+v", p.ExecutableCode)
	}
	if p.CodeExecutionResult == nil || p.CodeExecutionResult.Output != "1" || p.CodeExecutionResult.Outcome != "OUTCOME_OK" {
		t.Errorf("code_execution_result 别名丢失: %+v", p.CodeExecutionResult)
	}
	if p.VideoMetadata == nil {
		t.Error("video_metadata 别名丢失")
	}
}

func TestPart_MarshalJSON_CamelCaseOnly(t *testing.T) {
	p := Part{
		InlineData: &InlineData{MimeType: "image/png", Data: "YQ=="},
		FileData:   &FileData{FileURI: "gs://b/f.mp3", MimeType: "audio/mp3"},
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	inline, ok := m["inlineData"].(map[string]any)
	if !ok {
		t.Fatalf("期望 inlineData 键: %s", b)
	}
	if inline["mimeType"] != "image/png" || inline["data"] != "YQ==" {
		t.Errorf("inlineData 输出异常: %v", inline)
	}
	if _, has := inline["mime_type"]; has {
		t.Errorf("snake_case 键 mime_type 不得出现在输出中: %s", b)
	}
	file, ok := m["fileData"].(map[string]any)
	if !ok {
		t.Fatalf("期望 fileData 键: %s", b)
	}
	if file["fileUri"] != "gs://b/f.mp3" || file["mimeType"] != "audio/mp3" {
		t.Errorf("fileData 输出异常: %v", file)
	}
	if _, has := file["file_uri"]; has {
		t.Errorf("snake_case 键 file_uri 不得出现在输出中: %s", b)
	}
}

func TestPart_AllFieldsRoundTrip(t *testing.T) {
	// golden 测试：防 custom unmarshaler drift。
	// Part 全部 11 个字段必须完整透传，任何新增/遗漏字段都会在此暴露。
	raw := `{
		"text": "hello",
		"thought": true,
		"thoughtSignature": "c2ln",
		"inlineData": {"mimeType": "image/png", "data": "aGVsbG8="},
		"fileData": {"fileUri": "gs://bucket/file.mp3", "mimeType": "audio/mp3"},
		"functionCall": {"name": "fn", "args": {"a": 1}, "id": "call-1"},
		"functionResponse": {"name": "fn", "response": {"result": 42}, "id": "resp-1"},
		"executableCode": {"code": "print(1)", "codeLanguage": "PYTHON"},
		"codeExecutionResult": {"output": "1", "outcome": "OUTCOME_OK"},
		"videoMetadata": {"startOffset": {"seconds": 0}},
		"mediaResolution": "LOW"
	}`
	var p Part
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if p.Text != "hello" {
		t.Errorf("text 丢失: %q", p.Text)
	}
	if !p.Thought {
		t.Error("thought 丢失")
	}
	if p.ThoughtSignature != "c2ln" {
		t.Errorf("thoughtSignature 丢失: %q", p.ThoughtSignature)
	}
	if p.InlineData == nil || p.InlineData.MimeType != "image/png" || p.InlineData.Data != "aGVsbG8=" {
		t.Errorf("inlineData 丢失或损坏: %+v", p.InlineData)
	}
	if p.FileData == nil || p.FileData.FileURI != "gs://bucket/file.mp3" || p.FileData.MimeType != "audio/mp3" {
		t.Errorf("fileData 丢失或损坏: %+v", p.FileData)
	}
	if p.FunctionCall == nil || p.FunctionCall.Name != "fn" || p.FunctionCall.ID != "call-1" {
		t.Errorf("functionCall 丢失或损坏: %+v", p.FunctionCall)
	} else if args, ok := p.FunctionCall.Args.(map[string]any); !ok || args["a"] != float64(1) {
		t.Errorf("functionCall.args 丢失或损坏: %+v", p.FunctionCall.Args)
	}
	if p.FunctionResponse == nil || p.FunctionResponse.Name != "fn" || p.FunctionResponse.ID != "resp-1" {
		t.Errorf("functionResponse 丢失或损坏: %+v", p.FunctionResponse)
	} else if resp, ok := p.FunctionResponse.Response.(map[string]any); !ok || resp["result"] != float64(42) {
		t.Errorf("functionResponse.response 丢失或损坏: %+v", p.FunctionResponse.Response)
	}
	if p.ExecutableCode == nil || p.ExecutableCode.Code != "print(1)" || p.ExecutableCode.CodeLanguage != "PYTHON" {
		t.Errorf("executableCode 丢失或损坏: %+v", p.ExecutableCode)
	}
	if p.CodeExecutionResult == nil || p.CodeExecutionResult.Output != "1" || p.CodeExecutionResult.Outcome != "OUTCOME_OK" {
		t.Errorf("codeExecutionResult 丢失或损坏: %+v", p.CodeExecutionResult)
	}
	if p.VideoMetadata == nil {
		t.Error("videoMetadata 丢失")
	} else if vm, ok := p.VideoMetadata.(map[string]any); !ok {
		t.Errorf("videoMetadata 类型异常: %T", p.VideoMetadata)
	} else if so, ok := vm["startOffset"].(map[string]any); !ok || so["seconds"] != float64(0) {
		t.Errorf("videoMetadata.startOffset 丢失或损坏: %+v", vm)
	}
	if p.MediaResolution != "LOW" {
		t.Errorf("mediaResolution 丢失: %q", p.MediaResolution)
	}
}

func TestPartAndGenerationConfig_StandardGemini3Fields(t *testing.T) {
	raw := `{
		"contents": [{
			"role": "user",
			"parts": [
				{"inlineData": {"mimeType": "image/png", "data": "AAAA"}, "mediaResolution": {"level": "MEDIA_RESOLUTION_HIGH"}},
				{"functionResponse": {"id": "c1", "name": "snap", "response": {"output": "ok"}, "parts": [{"inlineData": {"mimeType": "image/jpeg", "data": "BBBB"}}]}}
			]
		}],
		"generationConfig": {
			"response_json_schema": {"type": "object", "properties": {"a": {"type": "string"}}}
		}
	}`
	var req GeminiRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal standard Gemini 3+ payload failed: %v", err)
	}
	if len(req.Contents) != 1 || len(req.Contents[0].Parts) != 2 {
		t.Fatalf("unexpected contents: %+v", req.Contents)
	}
	mr, ok := req.Contents[0].Parts[0].MediaResolution.(map[string]any)
	if !ok || mr["level"] != "MEDIA_RESOLUTION_HIGH" {
		t.Fatalf("object mediaResolution lost: %#v", req.Contents[0].Parts[0].MediaResolution)
	}
	fr := req.Contents[0].Parts[1].FunctionResponse
	if fr == nil || len(fr.Parts) != 1 || fr.Parts[0].InlineData == nil || fr.Parts[0].InlineData.Data != "BBBB" {
		t.Fatalf("multimodal functionResponse.parts lost: %+v", fr)
	}
	if req.GenerationConfig == nil || req.GenerationConfig.ResponseJSONSchema == nil {
		t.Fatalf("generationConfig.responseJsonSchema lost: %+v", req.GenerationConfig)
	}
}

func TestTool_UnmarshalJSON_SnakeAlias(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantGS   bool
		wantGM   bool
		wantFunc bool
		wantRet  bool
		wantCE   bool
		wantGSR  bool
		wantURL  bool
		wantComp bool
		wantMCP  bool
		wantFS   bool
	}{
		{
			name:   "camelCase googleSearch",
			raw:    `{"googleSearch": {}}`,
			wantGS: true,
		},
		{
			name:   "snake_case google_search",
			raw:    `{"google_search": {}}`,
			wantGS: true,
		},
		{
			name:   "camelCase googleMaps",
			raw:    `{"googleMaps": {}}`,
			wantGM: true,
		},
		{
			name:   "snake_case google_maps",
			raw:    `{"google_maps": {}}`,
			wantGM: true,
		},
		{
			name:     "snake_case function_declarations",
			raw:      `{"function_declarations": [{"name": "fn"}]}`,
			wantFunc: true,
		},
		{
			name:   "snake_case code_execution",
			raw:    `{"code_execution": {}}`,
			wantCE: true,
		},
		{
			name:    "snake_case retrieval",
			raw:     `{"retrieval": {}}`,
			wantRet: true,
		},
		{
			name:    "snake_case google_search_retrieval",
			raw:     `{"google_search_retrieval": {}}`,
			wantGSR: true,
		},
		{
			name:    "snake_case url_context",
			raw:     `{"url_context": {}}`,
			wantURL: true,
		},
		{
			name:     "snake_case computer_use",
			raw:      `{"computer_use": {}}`,
			wantComp: true,
		},
		{
			name:    "snake_case mcp_server",
			raw:     `{"mcp_server": {}}`,
			wantMCP: true,
		},
		{
			name:    "mcpTool alias",
			raw:     `{"mcpTool": {}}`,
			wantMCP: true,
		},
		{
			name:    "mcp_tool alias",
			raw:     `{"mcp_tool": {}}`,
			wantMCP: true,
		},
		{
			name:   "snake_case file_search",
			raw:    `{"file_search": {}}`,
			wantFS: true,
		},
		{
			name:   "UPPERCASE GOOGLE_SEARCH case-fold",
			raw:    `{"GOOGLE_SEARCH": {}}`,
			wantGS: true,
		},
		{
			name:   "mixed camelCase and snake_case",
			raw:    `{"googleSearch": {}, "google_maps": {}}`,
			wantGS: true,
			wantGM: true,
		},
		{
			name: "empty object yields all-nil Tool",
			raw:  `{}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var tool Tool
			if err := json.Unmarshal([]byte(c.raw), &tool); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if (tool.GoogleSearch != nil) != c.wantGS {
				t.Errorf("GoogleSearch: got %v, want %v", tool.GoogleSearch != nil, c.wantGS)
			}
			if (tool.GoogleMaps != nil) != c.wantGM {
				t.Errorf("GoogleMaps: got %v, want %v", tool.GoogleMaps != nil, c.wantGM)
			}
			if (len(tool.FunctionDeclarations) > 0) != c.wantFunc {
				t.Errorf("FunctionDeclarations: got %v, want %v", len(tool.FunctionDeclarations) > 0, c.wantFunc)
			}
			if (tool.Retrieval != nil) != c.wantRet {
				t.Errorf("Retrieval: got %v, want %v", tool.Retrieval != nil, c.wantRet)
			}
			if (tool.CodeExecution != nil) != c.wantCE {
				t.Errorf("CodeExecution: got %v, want %v", tool.CodeExecution != nil, c.wantCE)
			}
			if (tool.GoogleSearchRetrieval != nil) != c.wantGSR {
				t.Errorf("GoogleSearchRetrieval: got %v, want %v", tool.GoogleSearchRetrieval != nil, c.wantGSR)
			}
			if (tool.URLContext != nil) != c.wantURL {
				t.Errorf("URLContext: got %v, want %v", tool.URLContext != nil, c.wantURL)
			}
			if (tool.ComputerUse != nil) != c.wantComp {
				t.Errorf("ComputerUse: got %v, want %v", tool.ComputerUse != nil, c.wantComp)
			}
			if (tool.MCPTool != nil) != c.wantMCP {
				t.Errorf("MCPTool: got %v, want %v", tool.MCPTool != nil, c.wantMCP)
			}
			if (tool.FileSearch != nil) != c.wantFS {
				t.Errorf("FileSearch: got %v, want %v", tool.FileSearch != nil, c.wantFS)
			}
		})
	}
}

func TestDTOUnmarshal_FastPathAndSlowPathUnmutated(t *testing.T) {
	t.Run("canFastUnmarshal guards underscores and non-snake aliases", func(t *testing.T) {
		if !canFastUnmarshal([]byte(`{"inlineData":{"mimeType":"image/png","data":"YWJj"}}`), nil) {
			t.Fatal("standard camelCase Part should hit fast path")
		}
		if canFastUnmarshal([]byte(`{"inline_data":{"mimeType":"image/png","data":"YWJj"}}`), nil) {
			t.Fatal("snake_case payload must not hit fast path")
		}
		if !canFastUnmarshal([]byte(`{"mcpServer":{"url":"https://example.com"}}`), toolNonSnakeAliases) {
			t.Fatal("canonical mcpServer should hit fast path")
		}
		for _, raw := range []string{`{"mcpTool":{}}`, `{"MCPTOOL":{}}`, `{"McpTool":{}}`} {
			if canFastUnmarshal([]byte(raw), toolNonSnakeAliases) {
				t.Fatalf("%s must bypass fast path for mcpTool alias", raw)
			}
		}
	})

	t.Run("underscore inside value triggers slow path without mutation or re-encode", func(t *testing.T) {
		raw := []byte(`{"text":"func foo_bar_baz() {}","inlineData":{"mimeType":"image/png","data":"YWJj_def"}}`)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if normalizeAliasMap(m, partAliases) {
			t.Fatal("camelCase keys with underscores only in values must not mutate alias map")
		}
		var p Part
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("unmarshal Part failed: %v", err)
		}
		if p.Text != "func foo_bar_baz() {}" || p.InlineData == nil || p.InlineData.MimeType != "image/png" || p.InlineData.Data != "YWJj/def" {
			t.Fatalf("unexpected Part result: %+v", p)
		}
	})

	t.Run("outer camelCase with inner snake_case does not mutate outer map", func(t *testing.T) {
		raw := []byte(`{"inlineData":{"mime_type":"image/jpeg","data":"YWJj"}}`)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if normalizeAliasMap(m, partAliases) {
			t.Fatal("outer Part map should not be mutated when outer key is camelCase")
		}
		var p Part
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("unmarshal Part failed: %v", err)
		}
		if p.InlineData == nil || p.InlineData.MimeType != "image/jpeg" || p.InlineData.Data != "YWJj" {
			t.Fatalf("inner snake_case InlineData lost: %+v", p.InlineData)
		}
	})

	t.Run("folded canonical wins over snake_case without mutation", func(t *testing.T) {
		raw := []byte(`{"MIMETYPE":"image/png","mime_type":"image/jpeg","data":"YQ=="}`)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if normalizeAliasMap(m, inlineDataAliases) {
			t.Fatal("folded canonical should prevent snake_case overwrite without mutation")
		}
		var d InlineData
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("unmarshal InlineData failed: %v", err)
		}
		if d.MimeType != "image/png" || d.Data != "YQ==" {
			t.Fatalf("expected folded canonical image/png to win, got %+v", d)
		}
	})

	t.Run("mcpServer wins over mcpTool and uppercase MCPTOOL works", func(t *testing.T) {
		var t1 Tool
		if err := json.Unmarshal([]byte(`{"mcpServer":{"name":"canonical"},"mcpTool":{"name":"alias"}}`), &t1); err != nil {
			t.Fatal(err)
		}
		if m, ok := t1.MCPTool.(map[string]any); !ok || m["name"] != "canonical" {
			t.Fatalf("mcpServer should win over mcpTool, got %#v", t1.MCPTool)
		}
		var t2 Tool
		if err := json.Unmarshal([]byte(`{"MCPTOOL":{"name":"folded"}}`), &t2); err != nil {
			t.Fatal(err)
		}
		if m, ok := t2.MCPTool.(map[string]any); !ok || m["name"] != "folded" {
			t.Fatalf("uppercase MCPTOOL alias lost, got %#v", t2.MCPTool)
		}
	})
}

func TestDTOUnmarshal_AllTypeAliases(t *testing.T) {
	t.Run("FunctionDeclaration snake_case and uppercase aliases", func(t *testing.T) {
		var d FunctionDeclaration
		raw := `{"name":"lookup","parameters_json_schema":{"type":"object"},"RESPONSE_JSON_SCHEMA":{"type":"string"}}`
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatalf("unmarshal FunctionDeclaration failed: %v", err)
		}
		if d.Name != "lookup" || d.ParametersJSONSchema == nil || d.ResponseJSONSchema == nil {
			t.Fatalf("FunctionDeclaration aliases lost: %+v", d)
		}
		var dCamel FunctionDeclaration
		if err := json.Unmarshal([]byte(`{"name":"lookup","parametersJsonSchema":{"v":"camel"},"parameters_json_schema":{"v":"snake"}}`), &dCamel); err != nil {
			t.Fatal(err)
		}
		if m, ok := dCamel.ParametersJSONSchema.(map[string]any); !ok || m["v"] != "camel" {
			t.Fatalf("camelCase parametersJsonSchema should win: %#v", dCamel.ParametersJSONSchema)
		}
	})

	t.Run("GenerationConfig response_json_schema and camelCase fast path", func(t *testing.T) {
		var gSnake GenerationConfig
		if err := json.Unmarshal([]byte(`{"response_json_schema":{"type":"object"}}`), &gSnake); err != nil {
			t.Fatal(err)
		}
		if gSnake.ResponseJSONSchema == nil {
			t.Fatal("response_json_schema lost")
		}
		var gCamel GenerationConfig
		if err := json.Unmarshal([]byte(`{"responseJsonSchema":{"type":"array"},"maxOutputTokens":256}`), &gCamel); err != nil {
			t.Fatal(err)
		}
		if gCamel.ResponseJSONSchema == nil || gCamel.MaxOutputTokens == nil || *gCamel.MaxOutputTokens != 256 {
			t.Fatalf("GenerationConfig fast path malformed: %+v", gCamel)
		}
	})

	t.Run("FunctionCall partial_args and will_continue aliases", func(t *testing.T) {
		var fc FunctionCall
		raw := `{"name":"emit","id":"c1","partial_args":[{"json_path":"$.content","string_value":"hello","will_continue":false}],"will_continue":true}`
		if err := json.Unmarshal([]byte(raw), &fc); err != nil {
			t.Fatalf("unmarshal FunctionCall failed: %v", err)
		}
		if fc.Name != "emit" || fc.ID != "c1" || fc.WillContinue == nil || !*fc.WillContinue {
			t.Fatalf("FunctionCall will_continue lost: %+v", fc)
		}
		if len(fc.PartialArgs) != 1 || fc.PartialArgs[0].JSONPath != "$.content" ||
			fc.PartialArgs[0].StringValue == nil || *fc.PartialArgs[0].StringValue != "hello" ||
			!fc.PartialArgs[0].willContinueSet || fc.PartialArgs[0].WillContinue {
			t.Fatalf("nested PartialArg snake_case lost: %+v", fc.PartialArgs)
		}
	})

	t.Run("FunctionCallingConfig snake_case and camelCase", func(t *testing.T) {
		var fcc FunctionCallingConfig
		raw := `{"mode":"VALIDATED","allowed_function_names":["a","b"],"stream_function_call_arguments":true}`
		if err := json.Unmarshal([]byte(raw), &fcc); err != nil {
			t.Fatalf("unmarshal FunctionCallingConfig failed: %v", err)
		}
		if fcc.Mode != "VALIDATED" || len(fcc.AllowedFunctionNames) != 2 || !fcc.StreamFunctionCallArguments {
			t.Fatalf("FunctionCallingConfig aliases lost: %+v", fcc)
		}
		var fccFast FunctionCallingConfig
		if err := json.Unmarshal([]byte(`{"mode":"ANY","allowedFunctionNames":["x"],"streamFunctionCallArguments":true}`), &fccFast); err != nil {
			t.Fatal(err)
		}
		if fccFast.Mode != "ANY" || len(fccFast.AllowedFunctionNames) != 1 || !fccFast.StreamFunctionCallArguments {
			t.Fatalf("FunctionCallingConfig fast path malformed: %+v", fccFast)
		}
	})
}

func TestPartialArg_UnmarshalJSON_SinglePassAndPresenceFlags(t *testing.T) {
	t.Run("fast path camelCase string and bool false", func(t *testing.T) {
		raw := `{"jsonPath":"$.flag","stringValue":"ok","boolValue":false}`
		if !canFastUnmarshal([]byte(raw), partialArgFastBlockers) {
			t.Fatal("expected PartialArg without willContinue/nullValue/underscore to hit fast path")
		}
		var a PartialArg
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatal(err)
		}
		if a.JSONPath != "$.flag" || a.StringValue == nil || *a.StringValue != "ok" ||
			a.BoolValue == nil || *a.BoolValue || a.willContinueSet || a.nullValueSet {
			t.Fatalf("unexpected PartialArg: %+v", a)
		}
	})

	t.Run("explicit willContinue false and nullValue null set presence flags", func(t *testing.T) {
		var a PartialArg
		if err := json.Unmarshal([]byte(`{"jsonPath":"$.content","willContinue":false,"nullValue":null}`), &a); err != nil {
			t.Fatal(err)
		}
		if !a.willContinueSet || a.WillContinue || !a.nullValueSet || a.NullValue != nil {
			t.Fatalf("presence flags mismatch: %+v", a)
		}
	})

	t.Run("full snake_case aliases and bool_value false", func(t *testing.T) {
		var a PartialArg
		raw := `{"json_path":"$.x","string_value":"hi","number_value":3.5,"bool_value":false,"null_value":null,"will_continue":false}`
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatal(err)
		}
		if a.JSONPath != "$.x" ||
			a.StringValue == nil || *a.StringValue != "hi" ||
			a.NumberValue == nil || *a.NumberValue != 3.5 ||
			a.BoolValue == nil || *a.BoolValue ||
			!a.nullValueSet || !a.willContinueSet || a.WillContinue {
			t.Fatalf("snake_case PartialArg mismatch: %+v", a)
		}
	})

	t.Run("case-folded uppercase keys without underscores", func(t *testing.T) {
		var a PartialArg
		raw := `{"JSONPATH":"$.x","WILLCONTINUE":true,"NULLVALUE":"NULL_VALUE","BOOLVALUE":true}`
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatal(err)
		}
		if a.JSONPath != "$.x" || !a.willContinueSet || !a.WillContinue || !a.nullValueSet || a.NullValue != "NULL_VALUE" || a.BoolValue == nil || !*a.BoolValue {
			t.Fatalf("folded PartialArg mismatch: %+v", a)
		}
	})

	t.Run("blocker words inside string value do not falsely set presence flags", func(t *testing.T) {
		var a PartialArg
		raw := `{"jsonPath":"$.content","stringValue":"literal willContinue and nullValue in text"}`
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatal(err)
		}
		if a.willContinueSet || a.nullValueSet {
			t.Fatalf("string value falsely triggered presence flags: %+v", a)
		}
		if a.StringValue == nil || *a.StringValue != "literal willContinue and nullValue in text" {
			t.Fatalf("stringValue corrupted: %+v", a)
		}
	})

	t.Run("reusing dirty PartialArg resets presence flags and null clears struct", func(t *testing.T) {
		a := PartialArg{willContinueSet: true, nullValueSet: true, WillContinue: true}
		if err := json.Unmarshal([]byte(`{"jsonPath":"$.next"}`), &a); err != nil {
			t.Fatal(err)
		}
		if a.willContinueSet || a.nullValueSet || a.WillContinue || a.JSONPath != "$.next" {
			t.Fatalf("dirty PartialArg not reset: %+v", a)
		}
		if err := json.Unmarshal([]byte(`null`), &a); err != nil {
			t.Fatal(err)
		}
		if a.JSONPath != "" || a.willContinueSet || a.nullValueSet {
			t.Fatalf("null PartialArg not cleared: %+v", a)
		}
	})

	t.Run("invalid field type returns error", func(t *testing.T) {
		var a PartialArg
		if err := json.Unmarshal([]byte(`{"will_continue":"not-a-bool"}`), &a); err == nil {
			t.Fatal("expected error for invalid will_continue type")
		}
	})
}

func TestDTOUnmarshal_LargeInlineDataPayload(t *testing.T) {
	// 模拟 1MB 上游标准 Base64 响应（走零分配快路径）与含 '_' 的 URL-safe Base64（走慢路径但不触发 json.Marshal 重编码）
	stdPayload := strings.Repeat("AAAA", 64*1024) // 256KB 标准 base64
	stdJSON := []byte(`{"inlineData":{"mimeType":"image/png","data":"` + stdPayload + `"}}`)
	if !canFastUnmarshal(stdJSON, nil) {
		t.Fatal("standard base64 inlineData Part must take fast path")
	}
	var pStd Part
	if err := json.Unmarshal(stdJSON, &pStd); err != nil {
		t.Fatalf("unmarshal large standard Part failed: %v", err)
	}
	if pStd.InlineData == nil || pStd.InlineData.MimeType != "image/png" || pStd.InlineData.Data != stdPayload {
		t.Fatal("large standard inlineData mismatch")
	}

	urlSafePayload := "AAA_" + stdPayload[4:]
	urlSafeJSON := []byte(`{"inlineData":{"mimeType":"image/png","data":"` + urlSafePayload + `"}}`)
	var pURL Part
	if err := json.Unmarshal(urlSafeJSON, &pURL); err != nil {
		t.Fatalf("unmarshal large url-safe Part failed: %v", err)
	}
	if pURL.InlineData == nil || pURL.InlineData.MimeType != "image/png" || pURL.InlineData.Data != "AAA/"+stdPayload[4:] {
		t.Fatal("large url-safe inlineData normalization mismatch")
	}
}
