package transform

import (
	"encoding/json"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"strings"
	"testing"
)

func TestArgonPoliciesAndToolHistoryRoundTrip(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	penalty := 0.5
	topK := 8.0
	req := &GeminiRequest{Contents: []Content{{Role: "model", Parts: []Part{{Text: "prefill"}}}}, GenerationConfig: &GenerationConfig{FrequencyPenalty: &penalty, PresencePenalty: &penalty, TopK: &topK}}
	out := BuildRESTRequest("gemini-4-argon", req, cfg)
	if out.GenerationConfig.FrequencyPenalty != nil || out.GenerationConfig.PresencePenalty != nil || out.GenerationConfig.TopK != nil {
		t.Fatal("Argon forwarded unsupported sampling fields")
	}
	if out.Contents[0].Role != "user" || req.Contents[0].Role != "model" {
		t.Fatal("prefill conversion mutated history or was skipped")
	}
	native := &GeminiResponse{Candidates: []*Candidate{{Content: &Content{Parts: []Part{
		{ThoughtSignature: "signed-native-value", FunctionCall: &FunctionCall{Name: "lookup", ID: "id-A", Args: map[string]any{"q": "a"}}},
		{FunctionCall: &FunctionCall{Name: "lookup", ID: "id-B", Args: map[string]any{"q": "b"}}},
	}}, FinishReason: "STOP"}}}
	openai := OpenAICompleteResponse(native, "gemini-4-argon", "reply", 0, 0, 0)
	calls := openai.Choices[0].Message.ToolCalls
	if calls[0].ID == calls[1].ID || *calls[0].Index == *calls[1].Index {
		t.Fatal("parallel same-name calls collapsed")
	}
	input := &OpenAIChatRequest{Messages: []OpenAIMessage{*openai.Choices[0].Message, {Role: "tool", ToolCallID: calls[0].ID, Content: "result-A"}, {Role: "tool", ToolCallID: calls[1].ID, Content: "result-B"}}}
	converted, _, err := OpenAIChatToGemini(input, "gemini-4-argon", cfg)
	if err != nil {
		t.Fatal(err)
	}
	history := BuildRESTRequest("gemini-4-argon", converted, cfg)
	first := history.Contents[0].Parts
	if first[0].FunctionCall.ID != "id-A" || first[1].FunctionCall.ID != "id-B" || first[0].ThoughtSignature != "signed-native-value" {
		t.Fatal("native ID or signature lost")
	}
	results := history.Contents[1].Parts
	if results[0].FunctionResponse.ID != "id-A" || results[1].FunctionResponse.ID != "id-B" {
		t.Fatal("tool results no longer match calls")
	}
}

func TestContinuationTemplateAndAuditPrivacy(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	input := &OpenAIChatRequest{Type: "continue", Messages: []OpenAIMessage{{Role: "assistant", Content: "already written"}}}
	req, _, err := OpenAIChatToGemini(input, "gemini-4-argon", cfg)
	if err != nil {
		t.Fatal(err)
	}
	req.ForcedToolName = testForcedName
	req.ForcedToolMode = config.ForcedModeRequired
	body, _ := json.Marshal(BuildRESTRequest("gemini-4-argon", req, cfg))
	if !strings.Contains(string(body), "仅返回从原文结尾继续追加的新内容") {
		t.Fatal(string(body))
	}
	audit := &ToolTransportAudit{Enabled: true, Continuation: true}
	response := &GeminiResponse{Candidates: []*Candidate{{Content: &Content{Parts: []Part{{FunctionCall: &FunctionCall{Name: testForcedName, Args: map[string]any{"content": "private text"}}}}}}}}
	audit.CaptureResponse(response, testForcedName)
	if !audit.Restored || strings.Contains(audit.JSON(), "private text") || strings.Contains(audit.JSON(), testForcedName) {
		t.Fatal(audit.JSON())
	}
}

func TestArgonStreamToolIDStaysStableWithoutRepeatedSignature(t *testing.T) {
	registry := NewOpenAIToolCallRegistry()
	first := &Candidate{Content: &Content{Parts: []Part{{ThoughtSignature: "signature", FunctionCall: &FunctionCall{Name: "lookup", ID: "id-A", Args: `{"q":"`}}}}}
	second := &Candidate{Content: &Content{Parts: []Part{{FunctionCall: &FunctionCall{Name: "lookup", ID: "id-A", Args: `x"}`}}}}}
	third := &Candidate{Content: &Content{Parts: []Part{{FunctionCall: &FunctionCall{Name: "lookup", Args: ` `}}}}}
	a := geminiToolCalls(first, registry.Resolve)[0]
	b := geminiToolCalls(second, registry.Resolve)[0]
	c := geminiToolCalls(third, registry.Resolve)[0]
	if a.ID != b.ID || b.ID != c.ID || *a.Index != *b.Index || a.Function.Arguments+b.Function.Arguments != `{"q":"x"}` {
		t.Fatal(a, b, c)
	}
	metadata, err := decodeNativeToolID(c.ID)
	if err != nil || metadata.ID != "id-A" || metadata.Signature != "signature" {
		t.Fatal(metadata, err)
	}
}
