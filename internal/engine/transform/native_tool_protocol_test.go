package transform

import (
	"encoding/json"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestModernRESTNativeHistory(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	for _, model := range []string{"gemini-4-carbon", "gemini-4-argon", "gemini-3.1-flash-lite", "google/gemini-5-future-preview"} {
		t.Run(model, func(t *testing.T) {
			req := &GeminiRequest{Contents: []Content{
				{Role: "user", Parts: []Part{{Text: "hello"}}},
				{Role: "model", Parts: []Part{{Text: "thinking", Thought: true, ThoughtSignature: "opaque-A"}, {FunctionCall: &FunctionCall{Name: "lookup", ID: "id-a"}, ThoughtSignature: "opaque-B"}, {FunctionCall: &FunctionCall{Name: "lookup", ID: "id-b"}}}},
				{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "lookup", ID: "id-b", Response: map[string]any{"result": "B"}}}}},
				{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "lookup", ID: "id-a", Response: map[string]any{"result": "A"}}}}},
				{Role: "model", Parts: []Part{{Text: "reply", ThoughtSignature: "opaque-text"}}},
				{Role: "model", Parts: []Part{{ThoughtSignature: "opaque-only"}}},
			}}
			before, _ := json.Marshal(req)
			out := SharedModelFamilyRouter().For(model).BuildRESTRequest(model, req, cfg)
			if len(out.Contents) != 5 || len(out.Contents[2].Parts) != 2 {
				t.Fatalf("history turns changed: %#v", out.Contents)
			}
			if !reflect.DeepEqual(out.Contents[1], req.Contents[1]) || !reflect.DeepEqual(out.Contents[3], req.Contents[4]) || !reflect.DeepEqual(out.Contents[4], req.Contents[5]) {
				t.Fatal("native signatures, IDs, signed parts or model turns changed")
			}
			if out.Contents[2].Parts[0].FunctionResponse.ID != "id-b" || out.Contents[2].Parts[1].FunctionResponse.ID != "id-a" {
				t.Fatal("parallel response IDs/order lost")
			}
			after, _ := json.Marshal(req)
			if string(before) != string(after) {
				t.Fatal("shared request mutated")
			}
		})
	}
}

func TestCarbonToolHistoryOpenAIRoundTrip(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	resp := &GeminiResponse{Candidates: []*Candidate{{Content: &Content{Parts: []Part{
		{ThoughtSignature: "signature-A", FunctionCall: &FunctionCall{Name: "lookup", ID: "native-A", Args: map[string]any{"q": "A"}}},
		{FunctionCall: &FunctionCall{Name: "lookup", ID: "native-B", Args: map[string]any{"q": "B"}}},
	}}, FinishReason: "STOP"}}}
	oa := OpenAICompleteResponse(resp, "gemini-4-carbon", "reply", 0, 0, 0)
	calls := oa.Choices[0].Message.ToolCalls
	in := &OpenAIChatRequest{Messages: []OpenAIMessage{*oa.Choices[0].Message, {Role: "tool", ToolCallID: calls[1].ID, Content: "B"}, {Role: "tool", ToolCallID: calls[0].ID, Content: "A"}}}
	req, _, err := OpenAIChatToGemini(in, "gemini-4-carbon", cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := SharedModelFamilyRouter().For("gemini-4-carbon").BuildRESTRequest("gemini-4-carbon", req, cfg)
	if !reflect.DeepEqual(out.Contents[0].Parts, resp.Candidates[0].Content.Parts) {
		t.Fatal("native tool history failed round trip")
	}
	if out.Contents[1].Parts[0].FunctionResponse.ID != "native-B" || out.Contents[1].Parts[1].FunctionResponse.ID != "native-A" {
		t.Fatal("results assigned to wrong call")
	}
}

func TestRESTJSONSchemaPreservedAndValidated(t *testing.T) {
	var req GeminiRequest
	raw := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"function_declarations":[{"name":"lookup","parameters_json_schema":{"type":"object","$defs":{"x":{"type":"string"}},"properties":{"q":{"$ref":"#/$defs/x"}},"additionalProperties":false},"response_json_schema":{"type":"string","enum":["A","B"]}}]}]}`
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	s := SharedModelFamilyRouter().For("gemini-4-carbon")
	before, _ := json.Marshal(req)
	if err := s.Validate(&req); err != nil {
		t.Fatal(err)
	}
	out := s.BuildRESTRequest("gemini-4-carbon", &req, config.StaticProvider(config.DefaultConfig()))
	if !reflect.DeepEqual(out.Tools, req.Tools) {
		t.Fatal("native JSON Schema keywords lost")
	}
	after, _ := json.Marshal(req)
	if string(before) != string(after) {
		t.Fatal("schema mutated")
	}
	req.Tools[0].FunctionDeclarations[0].Parameters = map[string]any{}
	if err := s.Validate(&req); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatal("conflicting schemas accepted")
	}
	req.Tools[0].FunctionDeclarations[0].Parameters = nil
	req.Tools[0].FunctionDeclarations[0].Response = map[string]any{}
	if err := s.Validate(&req); err == nil {
		t.Fatal("conflicting response schemas accepted")
	}
}

func TestNativeStreamCompatibleFragments(t *testing.T) {
	for _, path := range []string{"$.content", "$['content']", `$["content"]`, ".content", "content"} {
		t.Run(path, func(t *testing.T) {
			n := NewNativeToolStream("emit")
			u := NewForcedToolUnwrapper("emit", true)
			frames := []map[string]any{
				{"name": "emit", "id": "id", "willContinue": true},
				{"partialArgs": []any{map[string]any{"jsonPath": path, "stringValue": "中文😀\n"}}},
				{"partialArgs": []any{map[string]any{"stringValue": "重复重复"}}},
				{"args": map[string]any{"content": "中文😀\n重复重复尾巴"}},
				{"args": map[string]any{"content": "中文😀\n重复重复尾巴"}, "willContinue": false},
				{"willContinue": false},
			}
			var text strings.Builder
			for i, fc := range frames {
				raw, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"functionCall": fc}}}}}})
				ch := toolStreamChunk(t, string(raw))
				if err := n.Rewrite(ch); err != nil {
					t.Fatal(i, err)
				}
				u.Rewrite(ch)
				for _, p := range ch.Candidates[0].Content.Parts {
					text.WriteString(p.Text)
				}
				if i == 1 && text.String() != "中文😀\n" {
					t.Fatal("buffered first data", text.String())
				}
			}
			if err := n.Finish(); err != nil {
				t.Fatal(err)
			}
			if text.String() != "中文😀\n重复重复尾巴" {
				t.Fatal("duplicated snapshot or lost text", text.String())
			}
		})
	}
}

func TestNativeStreamSTOPAndInvalidFrames(t *testing.T) {
	cases := []struct {
		name, first, last string
		bad               bool
	}{
		{"legacy-to-native", `{"name":"emit","args":{"content":"first"}}`, `{"partialArgs":[{"jsonPath":"$.content","stringValue":"next"}]}`, true},
		{"stop-only", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok"}]}`, ``, false},
		// Google proto3 省略默认值 willContinue=false：已输出内容后收到 STOP 终帧应干净闭合。
		{"stop-closes-pending-will-continue", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok","willContinue":true}]}`, ``, false},
		{"stop-without-content", `{"name":"emit","willContinue":true}`, ``, true},
		{"conflict", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok"}]}`, `{"args":{"content":"wrong"}}`, true},
		{"changed-id", `{"name":"emit","id":"a","partialArgs":[{"jsonPath":"$.content","stringValue":"ok"}]}`, `{"name":"emit","id":"b","willContinue":false}`, true},
		{"closed-field", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok","willContinue":false}]}`, `{"partialArgs":[{"jsonPath":"$.content","stringValue":"bad"}]}`, true},
		{"null-union", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok","nullValue":null}]}`, ``, true},
		{"unknown-path", `{"name":"emit","partialArgs":[{"stringValue":"ok"}]}`, ``, true},
		{"same-frame-snapshot", `{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"ok"}],"args":{"content":"ok"}}`, ``, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			n := NewNativeToolStream("emit")
			u := NewForcedToolUnwrapper("emit", true)
			var err error
			var text strings.Builder
			for _, fc := range []string{tt.first, tt.last} {
				var raw string
				if fc == "" {
					raw = `{"candidates":[{"finishReason":"STOP"}]}`
				} else {
					raw = `{"candidates":[{"content":{"parts":[{"functionCall":` + fc + `}]}}]}`
				}
				ch := toolStreamChunk(t, raw)
				err = n.Rewrite(ch)
				if err != nil {
					break
				}
				u.Rewrite(ch)
				if ch.Candidates[0].Content != nil {
					for _, p := range ch.Candidates[0].Content.Parts {
						text.WriteString(p.Text)
					}
				}
			}
			if err == nil {
				err = n.Finish()
			}
			if (err != nil) != tt.bad {
				t.Fatalf("bad=%v err=%v", tt.bad, err)
			}
			if !tt.bad && text.String() != "ok" {
				t.Fatal(text.String())
			}
		})
	}
	n := NewNativeToolStream("emit")
	err := n.Rewrite(toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"x","willContinue":true}]}}]}}]}`))
	if err != nil || n.Finish() == nil {
		t.Fatal("missing marker must await completion and reject EOF", err)
	}
}

func TestNativeStreamIsolationAndRealTools(t *testing.T) {
	var wg sync.WaitGroup
	for k := 0; k < 32; k++ {
		k := k
		wg.Go(func() {
			n := NewNativeToolStream("emit")
			var u = [2]*ForcedToolUnwrapper{NewForcedToolUnwrapper("emit", true), NewForcedToolUnwrapper("emit", true)}
			var got [2]strings.Builder
			for i := 0; i < 2; i++ {
				value := fmt.Sprintf("request-%d-candidate-%d", k, i)
				fc := &FunctionCall{Name: "emit", ID: fmt.Sprintf("id-%d", i), PartialArgs: []PartialArg{{JSONPath: "$.content", StringValue: &value}}}
				ch := &GeminiChunk{Candidates: []*Candidate{{Index: i, Content: &Content{Parts: []Part{{FunctionCall: fc}, {ThoughtSignature: "real-signature", FunctionCall: &FunctionCall{Name: "real", ID: "real-id", Args: map[string]any{"q": "real"}}}}}}}}
				if err := n.Rewrite(ch); err != nil {
					t.Error(err)
					return
				}
				real := ch.Candidates[0].Content.Parts[1]
				if real.FunctionCall.ID != "real-id" || real.ThoughtSignature != "real-signature" {
					t.Error("real tool modified")
				}
				u[i].Rewrite(ch)
				for _, p := range ch.Candidates[0].Content.Parts {
					got[i].WriteString(p.Text)
				}
			}
			for i := 0; i < 2; i++ {
				ch := &GeminiChunk{Candidates: []*Candidate{{Index: i, FinishReason: "STOP"}}}
				if err := n.Rewrite(ch); err != nil {
					t.Error(err)
					return
				}
				u[i].Rewrite(ch)
				for _, p := range ch.Candidates[0].Content.Parts {
					got[i].WriteString(p.Text)
				}
				if got[i].String() != fmt.Sprintf("request-%d-candidate-%d", k, i) {
					t.Error("candidate/request data crossed", got[i].String())
				}
			}
			if err := n.Finish(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
