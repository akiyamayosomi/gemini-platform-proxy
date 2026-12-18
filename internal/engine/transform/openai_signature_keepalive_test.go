package transform

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIExtraContentThoughtSignatureRoundTrip(t *testing.T) {
	// 1. 请求侧：extra_content.google.thought_signature 优先于 vtx4. ID；支持驼峰 thoughtSignature 与 vertex 命名空间；缺失回退 vtx4.
	vtxFallbackID := encodeNativeToolID("call_legacy", "sig-from-vtx4")
	vtxOverriddenID := encodeNativeToolID("call_dual", "sig-old-vtx4")
	rawReq := `{
		"model": "gemini-4-carbon",
		"messages": [
			{"role": "user", "content": "hello"},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "` + vtxOverriddenID + `",
						"type": "function",
						"extra_content": {"google": {"thought_signature": "sig-from-extra-snake"}},
						"function": {"name": "fn_a", "arguments": "{\"x\":1}"}
					},
					{
						"id": "call_camel",
						"type": "function",
						"extra_content": {"vertex": {"thoughtSignature": "sig-from-vertex-camel"}},
						"function": {"name": "fn_b", "arguments": "{}"}
					},
					{
						"id": "` + vtxFallbackID + `",
						"type": "function",
						"function": {"name": "fn_c", "arguments": "{}"}
					}
				]
			},
			{"role": "tool", "tool_call_id": "` + vtxOverriddenID + `", "content": "ok"},
			{"role": "tool", "tool_call_id": "call_camel", "content": "ok"},
			{"role": "tool", "tool_call_id": "` + vtxFallbackID + `", "content": "ok"},
			{
				"role": "assistant",
				"content": "text with sig",
				"extra_content": {"google": {"thought_signature": "sig-msg-text"}}
			},
			{"role": "user", "content": "next"},
			{
				"role": "assistant",
				"extra_content": {"google": {"thought_signature": "sig-msg-empty"}}
			},
			{"role": "user", "content": "final"}
		]
	}`
	var chatReq OpenAIChatRequest
	if err := json.Unmarshal([]byte(rawReq), &chatReq); err != nil {
		t.Fatalf("unmarshal OpenAIChatRequest: %v", err)
	}
	gemReq, _, err := OpenAIChatToGemini(&chatReq, "gemini-4-carbon", nil)
	if err != nil {
		t.Fatalf("OpenAIChatToGemini: %v", err)
	}
	restReq := BuildRESTRequest("gemini-4-carbon", gemReq, nil)
	// contents: [0]=user, [1]=model(3 calls), [2]=user(3 responses packed), [3]=model(text+sig), [4]=user, [5]=model(sig-only), [6]=user
	if len(restReq.Contents) != 7 {
		t.Fatalf("BuildRESTRequest contents len=%d, want 7", len(restReq.Contents))
	}
	toolParts := restReq.Contents[1].Parts
	if len(toolParts) != 3 ||
		toolParts[0].ThoughtSignature != "sig-from-extra-snake" ||
		toolParts[1].ThoughtSignature != "sig-from-vertex-camel" ||
		toolParts[2].ThoughtSignature != "sig-from-vtx4" {
		t.Fatalf("unexpected tool call signatures: %+v", toolParts)
	}
	if p := restReq.Contents[3].Parts[0]; p.Text != "text with sig" || p.ThoughtSignature != "sig-msg-text" {
		t.Fatalf("assistant text message signature lost: %+v", p)
	}
	if p := restReq.Contents[5].Parts[0]; p.Text != "" || p.ThoughtSignature != "sig-msg-empty" {
		t.Fatalf("assistant signature-only turn lost: %+v", p)
	}

	// 2. 响应侧（非流式 + 流式）：保留 vtx4. 编码 ID 的同时输出 extra_content.google.thought_signature
	gemResp := &GeminiResponse{
		Candidates: []*Candidate{{
			Index:        0,
			FinishReason: "STOP",
			Content: &Content{
				Role: "model",
				Parts: []Part{{
					ThoughtSignature: "sig-out-tool",
					FunctionCall:     &FunctionCall{ID: "call_native_1", Name: "lookup", Args: map[string]any{"q": "go"}},
				}},
			},
		}},
	}
	complete := OpenAICompleteResponse(gemResp, "gemini-4-carbon", "chatcmpl-1", 100, 10, 5)
	tcOut := complete.Choices[0].Message.ToolCalls[0]
	if !strings.HasPrefix(tcOut.ID, "vtx4.") {
		t.Fatalf("expected vtx4. tool call ID preserved, got %q", tcOut.ID)
	}
	if tcOut.ExtraContent == nil || tcOut.ExtraContent.Google == nil || tcOut.ExtraContent.Google.ThoughtSignature != "sig-out-tool" {
		t.Fatalf("missing tool extra_content.google.thought_signature: %+v", tcOut.ExtraContent)
	}
	b, _ := json.Marshal(tcOut)
	if !strings.Contains(string(b), `"extra_content":{"google":{"thought_signature":"sig-out-tool"}}`) {
		t.Fatalf("serialized tool call missing standard extra_content JSON: %s", b)
	}

	// 流式纯消息级签名帧不应被当作空帧丢弃
	reg := NewOpenAIToolCallRegistry()
	sigOnlyChunk := &GeminiChunk{
		Candidates: []*Candidate{{
			Index:   0,
			Content: &Content{Role: "model", Parts: []Part{{ThoughtSignature: "sig-stream-msg"}}},
		}},
	}
	streamOut := OpenAIStreamChunk(sigOnlyChunk, "gemini-4-carbon", "chatcmpl-2", 100, false, reg.Resolve)
	if streamOut == nil || streamOut.Choices[0].Delta.ExtraContent == nil ||
		streamOut.Choices[0].Delta.ExtraContent.Google.ThoughtSignature != "sig-stream-msg" {
		t.Fatalf("stream signature-only chunk dropped or missing extra_content: %+v", streamOut)
	}
}

func TestThoughtKeepaliveInjectAndStripInvariants(t *testing.T) {
	zero := 0
	tr := true
	fa := false

	// 1. ShouldInjectUpstreamThoughts 各边界条件
	baseReq := &GeminiRequest{Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}}}
	if !ShouldInjectUpstreamThoughts("gemini-4-carbon", baseReq) {
		t.Fatal("expected injection enabled for default thinking model")
	}
	if !ShouldInjectUpstreamThoughts("gemini-4-carbon", &GeminiRequest{
		GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{IncludeThoughts: &fa, ThinkingLevel: "HIGH"}},
	}) {
		t.Fatal("expected injection enabled when client explicitly set includeThoughts=false")
	}
	if ShouldInjectUpstreamThoughts("gemini-4-carbon", &GeminiRequest{Unadjusted: true}) {
		t.Fatal("must not inject for /express/no/ unadjusted requests")
	}
	if ShouldInjectUpstreamThoughts("gemini-4-carbon", &GeminiRequest{
		GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{IncludeThoughts: &tr}},
	}) {
		t.Fatal("must not re-inject or strip when client requested includeThoughts=true")
	}
	if ShouldInjectUpstreamThoughts("gemini-4-carbon", &GeminiRequest{
		GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{ThinkingLevel: "OFF"}},
	}) {
		t.Fatal("must not inject when thinkingLevel=OFF")
	}
	if ShouldInjectUpstreamThoughts("gemini-2.5-flash", &GeminiRequest{
		GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{ThinkingBudget: &zero}},
	}) {
		t.Fatal("must not inject when thinkingBudget=0")
	}
	if ShouldInjectUpstreamThoughts("gemini-3-pro-image", baseReq) {
		t.Fatal("must not inject for image family")
	}

	// 2. InjectUpstreamThoughts 绝不污染原请求指针
	origTC := &ThinkingConfig{ThinkingLevel: "HIGH"}
	origReq := &GeminiRequest{GenerationConfig: &GenerationConfig{ThinkingConfig: origTC}}
	injected, strip := InjectUpstreamThoughts("gemini-4-carbon", origReq)
	if !strip || injected == origReq || injected.GenerationConfig.ThinkingConfig.IncludeThoughts == nil || !*injected.GenerationConfig.ThinkingConfig.IncludeThoughts {
		t.Fatal("InjectUpstreamThoughts failed to set includeThoughts=true")
	}
	if origTC.IncludeThoughts != nil {
		t.Fatal("InjectUpstreamThoughts mutated original ThinkingConfig")
	}

	// 3. StripThoughtParts：纯思考移除，带签名或工具载荷保留签名/载荷并清 Thought+Text，GroundingMetadata 视为可见载荷
	pureThought := &GeminiChunk{
		Candidates:    []*Candidate{{Content: &Content{Role: "model", Parts: []Part{{Thought: true, Text: "secret reasoning"}}}}},
		UsageMetadata: &UsageMetadata{PromptTokenCount: 10, ThoughtsTokenCount: 8},
	}
	if !StripThoughtParts(pureThought) || HasVisibleOrTerminalPayload(pureThought) {
		t.Fatalf("pure thought frame should be stripped and have no visible payload: %+v", pureThought)
	}

	thoughtWithSigAndGrounding := &GeminiChunk{
		Candidates: []*Candidate{{
			GroundingMetadata: map[string]any{"webSearchQueries": []string{"go 1.24"}},
			Content: &Content{
				Role: "model",
				Parts: []Part{
					{Thought: true, Text: "reasoning", ThoughtSignature: "sig-keep"},
					{Text: "final answer"},
				},
			},
		}},
	}
	if !StripThoughtParts(thoughtWithSigAndGrounding) || !HasVisibleOrTerminalPayload(thoughtWithSigAndGrounding) {
		t.Fatal("frame with signature, text and grounding should remain deliverable")
	}
	parts := thoughtWithSigAndGrounding.Candidates[0].Content.Parts
	if len(parts) != 2 || parts[0].Thought || parts[0].Text != "" || parts[0].ThoughtSignature != "sig-keep" || parts[1].Text != "final answer" {
		t.Fatalf("unexpected parts after StripThoughtParts: %+v", parts)
	}

	groundingOnly := &GeminiChunk{
		Candidates: []*Candidate{{
			GroundingMetadata: map[string]any{"groundingChunks": []any{}},
			Content:           &Content{Role: "model", Parts: []Part{{Thought: true, Text: "search thought"}}},
		}},
	}
	if !StripThoughtParts(groundingOnly) || !HasVisibleOrTerminalPayload(groundingOnly) {
		t.Fatal("groundingMetadata frame must not be swallowed after stripping thoughts")
	}
}
