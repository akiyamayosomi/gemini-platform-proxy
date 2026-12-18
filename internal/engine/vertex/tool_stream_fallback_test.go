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
