package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestToolStreamFallbackRequiresExplicitParameterRejection(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&express.UpstreamError{Status: 400, Body: []byte(`{"error":{"message":"streamFunctionCallArguments is not supported"}}`)}, true},
		{fmt.Errorf("wrapped: %w", &express.UpstreamError{Status: 400, Body: []byte(`Unknown name stream_function_call_arguments`)}), true},
		{&express.UpstreamError{Status: 429, Body: []byte(`streamFunctionCallArguments is not supported`)}, false},
		{&express.UpstreamError{Status: 400, Body: []byte(`Invalid tools parameters schema`)}, false},
		{&express.UpstreamError{Status: 400, Body: []byte(`Invalid value of streamFunctionCallArguments`)}, false},
		{errors.New("unexpected EOF"), false},
	} {
		if got := unsupportedArgumentStreaming(tc.err); got != tc.want {
			t.Errorf("error=%v fallback=%v want=%v", tc.err, got, tc.want)
		}
	}
}

func TestExpressCarbonArgumentStreamFallbackKeepsSyntheticTool(t *testing.T) {
	c := raceExpressClient()
	const name = "test_emit"
	req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello"}}}}, ForcedToolName: name, ForcedToolMode: config.ForcedModeRequired}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-carbon")
	calls := 0
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
		calls++
		var body transform.GeminiRequest
		if err := json.NewDecoder(r.Body.Section(0, r.Body.Len())).Decode(&body); err != nil {
			t.Fatal(err)
		}
		enabled := body.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments
		if enabled != (calls == 1) {
			t.Errorf("attempt %d streaming=%v", calls, enabled)
		}
		if len(body.Tools) != 1 || body.Tools[0].FunctionDeclarations[0].Name != name || body.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
			t.Error("fallback removed anti-truncation instead of only argument streaming")
		}
		if !strings.Contains(r.Path, ":streamGenerateContent") {
			t.Error("fallback changed upstream stream method")
		}
		if calls == 1 {
			return nil, express.Node{}, &express.UpstreamError{Status: 400, Body: []byte(`{"error":{"message":"streamFunctionCallArguments is not supported"}}`)}
		}
		return officialResponse("data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"test_emit\",\"args\":{\"content\":\"done\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"totalTokenCount\":5}}\n\n"), express.Node{}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output := false
	for chunk := range c.expressRaceStream(ctx, "gemini-4-carbon", req, strategy) {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if chunk.Data != nil {
			output = true
		}
	}
	if !output || calls != 2 {
		t.Fatalf("output=%v attempts=%d", output, calls)
	}
	if req.ToolConfig != nil {
		t.Fatal("fallback mutated shared input")
	}
}

func TestExpressToolStreamUsesActualUpstreamMethodAndKeepsRawNoMode(t *testing.T) {
	c := raceExpressClient()
	req := &transform.GeminiRequest{ForcedToolName: "test_emit", ForcedToolMode: config.ForcedModePrefer}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-carbon")
	for _, stream := range []bool{true, false} {
		body, err := c.expressRaceBody(context.Background(), "gemini-4-carbon", req, strategy, stream)
		if err != nil {
			t.Fatal(err)
		}
		reader, _ := body.Reader()
		var parsed transform.GeminiRequest
		err = json.NewDecoder(reader).Decode(&parsed)
		body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if parsed.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments != stream || parsed.ToolConfig.FunctionCallingConfig.Mode == "ANY" {
			t.Fatal("upstream method or prefer mode lost")
		}
	}
	raw := `{ "tools":[],"unrecognized":"preserve me" }`
	rawReq := &transform.GeminiRequest{Unadjusted: true, RawRequest: json.RawMessage(raw)}
	body, err := c.expressRaceBody(context.Background(), "gemini-4-carbon", rawReq, strategy, true)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	reader, _ := body.Reader()
	data, _ := io.ReadAll(reader)
	if string(data) != raw {
		t.Fatal("no mode no longer passed through exactly")
	}
}

func TestExpressInjectStreamToolArgs_StreamOnlyAndFallback(t *testing.T) {
	c := raceExpressClient()
	pol := config.DefaultEffectiveRequestPolicy()
	pol.InjectStreamToolArgs = true
	c.cfg = config.WithRequestPolicy(c.cfg, pol)

	req := &transform.GeminiRequest{
		Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "查询天气"}}}},
		Tools: []transform.Tool{{
			FunctionDeclarations: []transform.FunctionDeclaration{{Name: "get_weather"}},
		}},
	}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-argon")

	// 1. 流式载荷启用 streamFunctionCallArguments=true；非流式载荷绝不启用且不凭空残留空 toolConfig
	streamBody, err := c.expressRaceBody(context.Background(), "gemini-4-argon", req, strategy, true)
	if err != nil {
		t.Fatal(err)
	}
	rStream, _ := streamBody.Reader()
	var parsedStream transform.GeminiRequest
	_ = json.NewDecoder(rStream).Decode(&parsedStream)
	_ = streamBody.Close()
	if parsedStream.ToolConfig == nil || parsedStream.ToolConfig.FunctionCallingConfig == nil || !parsedStream.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatalf("开启开关后流式纯外部工具应注入 streamFunctionCallArguments=true: %+v", parsedStream.ToolConfig)
	}

	nonStreamBody, err := c.expressRaceBody(context.Background(), "gemini-4-argon", req, strategy, false)
	if err != nil {
		t.Fatal(err)
	}
	rNonStream, _ := nonStreamBody.Reader()
	var parsedNonStream transform.GeminiRequest
	_ = json.NewDecoder(rNonStream).Decode(&parsedNonStream)
	_ = nonStreamBody.Close()
	if parsedNonStream.ToolConfig != nil {
		t.Fatalf("非流式纯外部工具绝不能注入 streamFunctionCallArguments 或空 toolConfig: %+v", parsedNonStream.ToolConfig)
	}

	// 2. 流式遇到上游 400 不支持 streamFunctionCallArguments 时自动降级关闭重试成功
	calls := 0
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
		calls++
		var body transform.GeminiRequest
		if err := json.NewDecoder(r.Body.Section(0, r.Body.Len())).Decode(&body); err != nil {
			t.Fatal(err)
		}
		gotFlag := body.ToolConfig != nil && body.ToolConfig.FunctionCallingConfig != nil && body.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments
		if gotFlag != (calls == 1) {
			t.Errorf("attempt %d streamFunctionCallArguments=%v want=%v", calls, gotFlag, calls == 1)
		}
		if calls == 1 {
			return nil, express.Node{}, &express.UpstreamError{Status: 400, Body: []byte(`{"error":{"message":"streamFunctionCallArguments is not supported"}}`)}
		}
		return officialResponse("data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"get_weather\",\"args\":{\"city\":\"北京\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"totalTokenCount\":5}}\n\n"), express.Node{}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	gotCall := false
	for chunk := range c.expressRaceStream(ctx, "gemini-4-argon", req, strategy) {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if chunk.Data != nil && len(chunk.Data.Candidates) > 0 && chunk.Data.Candidates[0].Content != nil {
			for _, p := range chunk.Data.Candidates[0].Content.Parts {
				if p.FunctionCall != nil && p.FunctionCall.Name == "get_weather" {
					gotCall = true
				}
			}
		}
	}
	if !gotCall || calls != 2 {
		t.Fatalf("400 降级重试失败: gotCall=%v calls=%d", gotCall, calls)
	}
}

func TestMergeFunctionCallPartsTyped_PartialArgs(t *testing.T) {
	contTrue := true
	contFalse := false
	s1 := "Shang"
	s2 := "hai"
	tag0 := "warm"
	num := 2.0

	parts := []transform.Part{
		{
			ThoughtSignature: "sig-keep",
			FunctionCall: &transform.FunctionCall{
				Name:         "get_weather",
				ID:           "c1",
				WillContinue: &contTrue,
				PartialArgs: []transform.PartialArg{
					{JSONPath: "$.city", StringValue: &s1, WillContinue: true},
				},
			},
		},
		{
			FunctionCall: &transform.FunctionCall{
				WillContinue: &contTrue,
				PartialArgs: []transform.PartialArg{
					{StringValue: &s2},
					{JSONPath: "$.days", NumberValue: &num},
					{JSONPath: "$.tags[0]", StringValue: &tag0},
				},
			},
		},
		{
			FunctionCall: &transform.FunctionCall{WillContinue: &contFalse},
		},
		{
			FunctionCall: &transform.FunctionCall{Name: "get_time", ID: "c2", WillContinue: &contTrue},
		},
		{
			FunctionCall: &transform.FunctionCall{},
		},
	}

	merged := mergeFunctionCallPartsTyped(parts)
	if len(merged) != 2 {
		t.Fatalf("期望合并为 2 个函数调用，实得 %d: %+v", len(merged), merged)
	}
	if merged[0].ThoughtSignature != "sig-keep" || merged[0].FunctionCall.Name != "get_weather" {
		t.Fatalf("首个调用元信息丢失: %+v", merged[0])
	}
	args0, ok := merged[0].FunctionCall.Args.(map[string]any)
	if !ok || args0["city"] != "Shanghai" || args0["days"] != float64(2) {
		t.Fatalf("partialArgs 聚合参数异常: %+v", merged[0].FunctionCall.Args)
	}
	tags, _ := args0["tags"].([]any)
	if len(tags) != 1 || tags[0] != "warm" {
		t.Fatalf("partialArgs 数组聚合异常: %+v", args0["tags"])
	}
	args1, ok := merged[1].FunctionCall.Args.(map[string]any)
	if !ok || merged[1].FunctionCall.Name != "get_time" || len(args1) != 0 {
		t.Fatalf("无参流式调用聚合异常: %+v", merged[1].FunctionCall)
	}
}
