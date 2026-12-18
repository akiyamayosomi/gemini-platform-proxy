package vertex

import (
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

func TestDecodeExpressFrame_SinglePassCases(t *testing.T) {
	t.Run("normal chunk with candidate continuation token", func(t *testing.T) {
		raw := []byte(`{"candidates":[{"content":{"parts":[{"text":"hi"}]},"continuationToken":"tok-cand-1","finishReason":"CONTINUATION"}],"usageMetadata":{"totalTokenCount":12}}`)
		got, err := decodeExpressFrame(raw, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.HasError || got.ContinuationToken != "tok-cand-1" || got.Chunk == nil {
			t.Fatalf("unexpected decoded frame: %+v", got)
		}
		if got.Chunk.UsageMetadata == nil || got.Chunk.UsageMetadata.TotalTokenCount != 12 {
			t.Fatalf("usage missing: %+v", got.Chunk.UsageMetadata)
		}
		if firstPartText(got.Chunk) != "hi" || chunkFinishReasonTyped(got.Chunk) != "CONTINUATION" {
			t.Fatalf("chunk content mismatch: %+v", got.Chunk)
		}
	})

	t.Run("inline error envelope detected in single pass", func(t *testing.T) {
		raw := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)
		got, err := decodeExpressFrame(raw, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !got.HasError || got.Chunk != nil {
			t.Fatalf("expected HasError=true, got %+v", got)
		}
	})

	t.Run("malformed JSON returns redacted protocol error", func(t *testing.T) {
		_, err := decodeExpressFrame([]byte(`{"candidates":[{"continuationToken":"top-secret",}]}`), true)
		if err == nil {
			t.Fatal("expected protocol error")
		}
		if !strings.Contains(err.Error(), "protocol error") || strings.Contains(err.Error(), "top-secret") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("malformed nested text falls back to legacy", func(t *testing.T) {
		raw := []byte(`{"candidates":[{"content":{"parts":[{"text":[{"text":"a"},{"text":"b"}]}]}}],"continuationToken":"tok-top"}`)
		got, err := decodeExpressFrame(raw, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.HasError || got.ContinuationToken != "tok-top" || firstPartText(got.Chunk) != "ab" {
			t.Fatalf("legacy fallback failed: %+v", got)
		}
	})
}

// _extract_chunk: 无 candidates 但有 metadata → 保留 metadata（空 candidates 帧传递元数据）。
func TestExtractChunk_NoCandidates(t *testing.T) {
	chunk := extractChunk(map[string]any{"usageMetadata": map[string]any{"totalTokenCount": float64(5)}})
	if chunk == nil {
		t.Fatal("有 usageMetadata 应返回 chunk，不应为 nil")
	}
	if _, ok := chunk["usageMetadata"]; !ok {
		t.Error("usageMetadata 应保留")
	}
	if _, ok := chunk["candidates"]; ok {
		t.Error("不应有 candidates key")
	}
}

// _extract_chunk 附带元数据：usageMetadata/modelVersion 等非空时带上。
func TestExtractChunk_AttachesMetadata(t *testing.T) {
	data := map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "hi"}}}}},
		"usageMetadata": map[string]any{"totalTokenCount": float64(3)},
		"modelVersion":  "gemini-3.1-flash",
	}
	chunk := extractChunk(data)
	if chunk == nil {
		t.Fatal("chunk 不应为 nil")
	}
	if _, ok := chunk["usageMetadata"]; !ok {
		t.Error("usageMetadata 未附带")
	}
	if chunk["modelVersion"] != "gemini-3.1-flash" {
		t.Errorf("modelVersion=%v", chunk["modelVersion"])
	}
}

// _clean_parts: 畸形嵌套 text（list/dict）递归展开为纯字符串。
func TestCleanStreamParts_MalformedNestedText(t *testing.T) {
	parts := []any{
		map[string]any{"text": []any{map[string]any{"text": "nested"}, map[string]any{"text": " text"}}},
	}
	cleaned := cleanStreamParts(parts)
	if len(cleaned) != 1 {
		t.Fatalf("cleaned len=%d, want 1", len(cleaned))
	}
	p := cleaned[0].(map[string]any)
	if p["text"] != "nested text" {
		t.Errorf("text=%q, want 'nested text'", p["text"])
	}
}

// 正常字符串 text 原样保留。
func TestCleanStreamParts_NormalText(t *testing.T) {
	parts := []any{map[string]any{"text": "plain"}}
	cleaned := cleanStreamParts(parts)
	if len(cleaned) != 1 || cleaned[0].(map[string]any)["text"] != "plain" {
		t.Errorf("normal text 被改动: %v", cleaned)
	}
}

func TestCleanPart_FunctionResponseNonStringName(t *testing.T) {
	part := map[string]any{
		"functionResponse": map[string]any{
			"response": map[string]any{"result": "ok"},
		},
	}
	got := cleanPart(part)
	if got == nil {
		t.Fatal("expected non-nil part when response is present")
	}
	fr, ok := got["functionResponse"].(map[string]any)
	if !ok {
		t.Fatal("expected functionResponse in cleaned part")
	}
	if _, exists := fr["name"]; exists && fr["name"] != "" {
		t.Errorf("name should be empty or absent when missing in input, got %v", fr["name"])
	}
}

func TestCleanStreamParts_SkipsEmpty(t *testing.T) {
	parts := []any{
		map[string]any{"data": "text", "fileData": map[string]any{}, "text": "hi"},
		map[string]any{"data": "text", "fileData": map[string]any{}, "functionCall": map[string]any{}, "functionResponse": map[string]any{}},
	}
	cleaned := cleanStreamParts(parts)
	if len(cleaned) != 1 {
		t.Fatalf("cleaned len=%d, want 1 (only first part should survive)", len(cleaned))
	}
	p := cleaned[0].(map[string]any)
	if p["text"] != "hi" {
		t.Errorf("text=%q, want 'hi'", p["text"])
	}
}

func TestCleanPart_ThoughtOnly(t *testing.T) {
	part := map[string]any{"thought": true}
	got := cleanPart(part)
	if got == nil {
		t.Fatal("纯 thought part 不应返回 nil")
	}
	if got["thought"] != true {
		t.Errorf("thought 字段应保留，got %v", got)
	}
}

func TestCleanPart_ExecutableCode(t *testing.T) {
	part := map[string]any{"executableCode": map[string]any{"code": "print('hello')", "language": "python"}}
	got := cleanPart(part)
	if got == nil {
		t.Fatal("executableCode part should NOT return nil")
	}
	if _, ok := got["executableCode"]; !ok {
		t.Error("executableCode field should be preserved")
	}
}

func TestCleanPart_CodeExecutionResult(t *testing.T) {
	part := map[string]any{"codeExecutionResult": map[string]any{"output": "hello", "outcome": "OK"}}
	got := cleanPart(part)
	if got == nil {
		t.Fatal("codeExecutionResult part should NOT return nil")
	}
	if _, ok := got["codeExecutionResult"]; !ok {
		t.Error("codeExecutionResult field should be preserved")
	}
}

func TestCleanPart_InlineData(t *testing.T) {
	part := map[string]any{"inlineData": map[string]any{"data": "base64content", "mimeType": "image/png"}}
	got := cleanPart(part)
	if got == nil {
		t.Fatal("inlineData part should NOT return nil")
	}
	if _, ok := got["inlineData"]; !ok {
		t.Error("inlineData field should be preserved")
	}
}

func TestIsValidContentChunk_ThoughtBool(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{Thought: true}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("thought:true 的 chunk 应 valid")
	}
}

func TestExtractTextRecursive_DepthGuard(t *testing.T) {
	if got := extractTextRecursive(map[string]any{"text": map[string]any{"text": "deep"}}, 0); got != "deep" {
		t.Errorf("嵌套 text 提取失败：got %q，want deep", got)
	}
	if got := extractTextRecursive([]any{map[string]any{"text": "a"}, map[string]any{"text": "b"}}, 0); got != "ab" {
		t.Errorf("数组 text 拼接失败：got %q，want ab", got)
	}
	var deep any = "x"
	for i := 0; i < 25; i++ {
		deep = map[string]any{"text": deep}
	}
	_ = extractTextRecursive(deep, 0)
}

func TestChunkFinishReasonTyped(t *testing.T) {
	if got := chunkFinishReasonTyped(&transform.GeminiChunk{Candidates: []*transform.Candidate{{FinishReason: "STOP"}}}); got != "STOP" {
		t.Errorf("got %q, want STOP", got)
	}
	if got := chunkFinishReasonTyped(&transform.GeminiChunk{Candidates: []*transform.Candidate{}}); got != "" {
		t.Errorf("空 candidates 应返回空串, got %q", got)
	}
	if got := chunkFinishReasonTyped(&transform.GeminiChunk{}); got != "" {
		t.Errorf("无 candidates 应返回空串, got %q", got)
	}
}

func TestIsValidContentChunk_TextContent(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{Text: "hello"}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("text content chunk should be valid")
	}
}

func TestIsValidContentChunk_ThoughtContent(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{Thought: true, Text: "hello"}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("thought content chunk should be valid")
	}
}

func TestIsValidContentChunk_FunctionCall(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{FunctionCall: &transform.FunctionCall{Name: "get_weather"}}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("functionCall chunk should be valid")
	}
}

func TestIsValidContentChunk_FinishReasonStopWithoutContent(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{FinishReason: "STOP"}},
	}
	if isValidContentChunkTyped(chunk) {
		t.Error("STOP finishReason without content should NOT be valid")
	}
}

func TestIsValidContentChunk_FinishReasonSafety(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{FinishReason: "SAFETY"}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("SAFETY finishReason chunk should be valid")
	}
}

func TestIsValidContentChunk_UnspecifiedFinishReason(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{FinishReason: "FINISH_REASON_UNSPECIFIED"}},
	}
	if isValidContentChunkTyped(chunk) {
		t.Error("UNSPECIFIED finishReason should NOT be valid")
	}
}

func TestIsValidContentChunk_BlockReason(t *testing.T) {
	chunk := &transform.GeminiChunk{PromptFeedback: &transform.PromptFeedback{BlockReason: "SAFETY"}}
	if !isValidContentChunkTyped(chunk) {
		t.Error("blockReason chunk should be valid")
	}
}

func TestIsValidContentChunk_BlockReasonUnspecified(t *testing.T) {
	chunk := &transform.GeminiChunk{PromptFeedback: &transform.PromptFeedback{BlockReason: "BLOCKED_REASON_UNSPECIFIED"}}
	if isValidContentChunkTyped(chunk) {
		t.Error("UNSPECIFIED blockReason should NOT be valid")
	}
}

func TestIsValidContentChunk_EmptyStopFrame(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			FinishReason: "STOP",
			Content:      &transform.Content{Role: "model", Parts: []transform.Part{{Text: ""}}},
		}},
		PromptFeedback: &transform.PromptFeedback{BlockReason: "BLOCKED_REASON_UNSPECIFIED"},
	}
	if isValidContentChunkTyped(chunk) {
		t.Error("空 STOP 帧（无真实内容）不应判为有效")
	}
}

func TestIsValidContentChunk_FinishReasonMaxTokensWithoutContent(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{FinishReason: "MAX_TOKENS"}},
	}
	if isValidContentChunkTyped(chunk) {
		t.Error("MAX_TOKENS finishReason without content should NOT be valid")
	}
}

func TestIsValidContentChunk_StopWithContent(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			FinishReason: "STOP",
			Content:      &transform.Content{Role: "model", Parts: []transform.Part{{Text: "hello"}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("STOP frame with real content should be valid")
	}
}

func TestIsValidContentChunk_ExecutableCode(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{ExecutableCode: &transform.ExecutableCode{Code: "print('hello')"}}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("executableCode chunk should be valid")
	}
}

func TestIsValidContentChunk_CodeExecutionResult(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{CodeExecutionResult: &transform.CodeExecutionResult{Output: "hello"}}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("codeExecutionResult chunk should be valid")
	}
}

func TestIsValidContentChunk_InlineData(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{InlineData: &transform.InlineData{Data: "base64...", MimeType: "image/png"}}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("inlineData chunk should be valid")
	}
}

func TestIsValidContentChunk_FileData(t *testing.T) {
	chunk := &transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{Role: "model", Parts: []transform.Part{{FileData: &transform.FileData{FileURI: "gs://bucket/file", MimeType: "image/png"}}}},
		}},
	}
	if !isValidContentChunkTyped(chunk) {
		t.Error("fileData chunk should be valid")
	}
}

func TestIsValidContentChunk_MetadataOnly(t *testing.T) {
	chunk := &transform.GeminiChunk{UsageMetadata: &transform.UsageMetadata{TotalTokenCount: 5}}
	if isValidContentChunkTyped(chunk) {
		t.Error("metadata-only chunk should NOT be valid")
	}
}

func TestIsValidContentChunk_EmptyCandidates(t *testing.T) {
	chunk := &transform.GeminiChunk{Candidates: []*transform.Candidate{}}
	if isValidContentChunkTyped(chunk) {
		t.Error("empty candidates chunk should NOT be valid")
	}
}
