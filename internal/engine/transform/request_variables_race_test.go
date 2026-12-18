package transform

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// 本文件验证多个 goroutine 并发对同一 *GeminiRequest 调用 BuildRESTRequest 时无数据竞争且不修改原请求对象。

// buildSharedRaceRequest 构造覆盖空 Role 补全、相邻消息合并、FunctionCall ID 清理及配置归一化的测试请求。
func buildSharedRaceRequest() *GeminiRequest {
	mx := 8192
	temp := 3.5
	topP := 1.5
	return &GeminiRequest{
		Contents: []Content{
			// Role 为空：触发默认 Role 补全
			{Role: "", Parts: []Part{{Text: "hi"}}},
			// 相邻同 role 文本：触发 mergeContiguousTextRoles 的 Parts 合并
			{Role: "user", Parts: []Part{{Text: "part-a"}}},
			{Role: "user", Parts: []Part{{Text: "part-b"}}},
			// FunctionResponse 相邻回合：触发 packParallelToolResponses 的 Parts 合并
			{Role: "", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "t", Response: map[string]any{"r": "1"}}}}},
			{Role: "", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "t", Response: map[string]any{"r": "2"}}}}},
			// model 回合带 FunctionCall（含临时 ID 与明文签名）：触发 ApplyPart
			{Role: "model", Parts: []Part{
				{FunctionCall: &FunctionCall{Name: "get_weather", Args: map[string]any{"city": "x"}, ID: "temp-id-1"}},
				{Thought: true, ThoughtSignature: "plain_sig"},
			}},
		},
		Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{
			Name:       "client_tool",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		}}}},
		ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "validated"}},
		GenerationConfig: &GenerationConfig{
			MaxOutputTokens:    &mx,
			Temperature:        &temp,
			TopP:               &topP,
			MediaResolution:    "low",
			ResponseModalities: []string{"text"},
			ThinkingConfig:     &ThinkingConfig{ThinkingLevel: "high"},
		},
	}
}

// TestBuildRESTRequest_ConcurrentSharedRequest 守护并发安全：
// 多 goroutine 并行对同一请求执行三家族 BuildRESTRequest，`-race` 下无告警即通过；
// 结束后校验请求对象逐字节未被修改（纯函数性）。
func TestBuildRESTRequest_ConcurrentSharedRequest(t *testing.T) {
	req := buildSharedRaceRequest()
	before, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal before: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				out := BuildRESTRequest("gemini-3.7-flash", req, &dummyConfig{})
				if out.ToolConfig == nil || out.ToolConfig.FunctionCallingConfig == nil || out.ToolConfig.FunctionCallingConfig.Mode != "VALIDATED" {
					t.Errorf("expected REST VALIDATED mode preserved, got %+v", out.ToolConfig)
				}
				_ = BuildRESTRequest("gemini-2.5-flash", req, &dummyConfig{})
				_ = BuildRESTRequest("gemini-3.1-flash-image", req, &dummyConfig{})
				_ = BuildRESTRequest("gemini-2.5-flash-tts", req, &dummyConfig{})
			}
		}()
	}
	wg.Wait()

	after, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("BuildRESTRequest 修改了共享请求对象:\nbefore=%s\nafter=%s", before, after)
	}
}

// TestBuildRESTRequest_ConcurrentForcedToolName 验证启用合成工具注入时并发调用 BuildRESTRequest 不修改原请求对象。
func TestBuildRESTRequest_ConcurrentForcedToolName(t *testing.T) {
	req := buildSharedRaceRequest()
	req.ForcedToolName = testForcedName
	req.ForcedToolMode = config.ForcedModeRequired
	before, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal before: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_ = BuildRESTRequest("gemini-3.7-flash", req, &dummyConfig{})
			}
		}()
	}
	wg.Wait()

	after, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("注入路径下 BuildRESTRequest 修改了共享请求对象:\nbefore=%s\nafter=%s", before, after)
	}

	// 单次调用产物必须同时包含客户端工具与合成工具（共存，非替换）。
	out := BuildRESTRequest("gemini-3.7-flash", req, &dummyConfig{})
	foundClient, foundForced := false, false
	for _, tl := range out.Tools {
		for _, d := range tl.FunctionDeclarations {
			switch d.Name {
			case "client_tool":
				foundClient = true
			case testForcedName:
				foundForced = true
			}
		}
	}
	if !foundClient || !foundForced {
		t.Fatalf("注入产物应同时含客户端工具与合成工具: %+v", out.Tools)
	}
}

// TestNormalizeThinkingConfig_PureFunction 直接守护 NormalizeThinkingConfig 不改输入：
// 其输入经 ImageStrategy.BuildRESTRequest 的 orig.ThinkingConfig 共享指针在候选内并行可达。
func TestNormalizeThinkingConfig_PureFunction(t *testing.T) {
	for _, model := range []string{"gemini-3.7-flash", "gemini-2.5-flash", "gemini-3.1-flash-image"} {
		in := &ThinkingConfig{ThinkingLevel: "high", ThinkingBudget: nil}
		_ = NormalizeThinkingConfig(in, model)
		if in.ThinkingLevel != "high" || in.ThinkingBudget != nil {
			t.Fatalf("model=%s: NormalizeThinkingConfig 修改了输入: %+v", model, in)
		}
		in2 := &ThinkingConfig{ThinkingBudget: intPtr(1024)}
		_ = NormalizeThinkingConfig(in2, model)
		if in2.ThinkingBudget == nil || *in2.ThinkingBudget != 1024 || in2.ThinkingLevel != "" {
			t.Fatalf("model=%s: NormalizeThinkingConfig 修改了输入: %+v", model, in2)
		}
	}
}
