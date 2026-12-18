package vertex

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
)

// ── typed 直解链单元测试（stream_transform.go 快路径）──

// TestRawTruthy_MatchesJsonxTruthy 对照 jsonx.Truthy 全类别验证纯字节 rawTruthy 等价，
// 并校验含空白与畸形 JSON 边界以及零分配属性。
func TestRawTruthy_MatchesJsonxTruthy(t *testing.T) {
	cases := []string{
		`null`, `  null  `, `false`, `true`, `""`, `"x"`, `{}`, ` { } `, `{"a":1}`, `[]`, "[ \n\t ]", `[1]`,
		`0`, `0.5`, `-0`, `0e0`, `0.0`, `-0.0`, `0.00e+5`, `1e-3`, `5`, `"0"`, `"false"`,
	}
	for _, c := range cases {
		raw := json.RawMessage(c)
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("fixture %q 解码失败: %v", c, err)
		}
		if got := rawTruthy(raw); got != jsonx.Truthy(v) {
			t.Errorf("rawTruthy(%q)=%v, jsonx.Truthy=%v 不一致", c, got, jsonx.Truthy(v))
		}
	}
	for _, bad := range []string{"", "   ", "{bad", "[bad", "tru", "01", "1abc", "-"} {
		if rawTruthy(json.RawMessage(bad)) {
			t.Errorf("malformed rawTruthy(%q) = true, want false", bad)
		}
	}
	sample := json.RawMessage(`{"promptTokenCount":10,"totalTokenCount":15}`)
	if allocs := testing.AllocsPerRun(100, func() {
		_ = rawTruthy(sample)
	}); allocs != 0 {
		t.Errorf("rawTruthy should be zero-alloc, got %.1f allocs/op", allocs)
	}
}

func TestCleanTypedPart_EmptyDefaults(t *testing.T) {
	p := &transform.Part{
		FileData:         &transform.FileData{},
		FunctionCall:     &transform.FunctionCall{},
		FunctionResponse: &transform.FunctionResponse{},
		InlineData:       &transform.InlineData{},
	}
	if cleanTypedPart(p) {
		t.Error("empty defaults should be dropped")
	}
}

func TestCleanTypedPart_KeepsTextThought(t *testing.T) {
	p := &transform.Part{Text: "hi", Thought: true}
	if !cleanTypedPart(p) {
		t.Error("text+thought part should be kept")
	}
	p2 := &transform.Part{ThoughtSignature: "sig_x"}
	if !cleanTypedPart(p2) {
		t.Error("thoughtSignature-only part should be kept")
	}
}

func TestCleanTypedPart_FunctionCallStringArgs(t *testing.T) {
	p := &transform.Part{FunctionCall: &transform.FunctionCall{Name: "search", Args: `{"q":"hello"}`}}
	if !cleanTypedPart(p) {
		t.Fatal("expected kept part")
	}
	args, ok := p.FunctionCall.Args.(map[string]any)
	if !ok {
		t.Fatalf("args should be map after normalization, got %T", p.FunctionCall.Args)
	}
	if args["q"] != "hello" {
		t.Errorf("args.q=%v, want hello", args["q"])
	}
}

func TestCleanTypedPart_FunctionCallEmptyArgs(t *testing.T) {
	p := &transform.Part{FunctionCall: &transform.FunctionCall{Name: "no_args", Args: ""}}
	if !cleanTypedPart(p) {
		t.Fatal("expected kept part when name present")
	}
	if m, ok := p.FunctionCall.Args.(map[string]any); !ok || len(m) != 0 {
		t.Errorf("空 args 应转为空 map, got %#v", p.FunctionCall.Args)
	}
}

func TestCleanTypedPart_FunctionResponseString(t *testing.T) {
	p := &transform.Part{FunctionResponse: &transform.FunctionResponse{Name: "search", Response: "result text"}}
	if !cleanTypedPart(p) {
		t.Fatal("expected kept part")
	}
	if m, ok := p.FunctionResponse.Response.(map[string]any); !ok || m["result"] != "result text" {
		t.Errorf("response should be wrapped as {\"result\":...}, got %#v", p.FunctionResponse.Response)
	}
}

func TestCleanTypedPart_FileDataEmptyURI(t *testing.T) {
	p := &transform.Part{FileData: &transform.FileData{FileURI: "gs://b/f", MimeType: "image/png"}}
	if !cleanTypedPart(p) {
		t.Fatal("fileData with uri should be kept")
	}
	p2 := &transform.Part{FileData: &transform.FileData{}}
	if cleanTypedPart(p2) {
		t.Error("empty fileData should be dropped")
	}
}

func TestDecodeChunkTyped_Normal(t *testing.T) {
	payload := []byte(`{"candidates":[{"content":{"parts":[{"text":"Hello"}],"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"totalTokenCount":3}}`)
	ch := decodeChunkTyped(payload)
	if ch == nil {
		t.Fatal("expected chunk")
	}
	if len(ch.Candidates) != 1 || ch.Candidates[0].Content.Parts[0].Text != "Hello" {
		t.Errorf("text extraction failed: %+v", ch.Candidates)
	}
	if ch.UsageMetadata == nil || ch.UsageMetadata.TotalTokenCount != 3 {
		t.Errorf("usageMetadata extraction failed: %+v", ch.UsageMetadata)
	}
}

func TestDecodeChunkTyped_MalformedTextFallsBackToLegacy(t *testing.T) {
	payload := []byte(`{"candidates":[{"content":{"parts":[{"text":[{"text":"nested"},{"text":" text"}]}],"role":"model"},"finishReason":"STOP"}]}`)
	ch := decodeChunkTyped(payload)
	if ch == nil {
		t.Fatal("expected chunk via legacy fallback")
	}
	if got := ch.Candidates[0].Content.Parts[0].Text; got != "nested text" {
		t.Errorf("text=%q, want 'nested text'", got)
	}
}

func TestDecodeChunkTyped_EmptyCandidatesList(t *testing.T) {
	ch := decodeChunkTyped([]byte(`{"candidates":[]}`))
	if ch == nil {
		t.Fatal("空 candidates 列表应返回 chunk，不应为 nil")
	}
	if ch.Candidates == nil || len(ch.Candidates) != 0 {
		t.Errorf("candidates=%v, want non-nil empty list", ch.Candidates)
	}
}

func TestDecodeChunkTyped_CompletelyEmpty(t *testing.T) {
	if ch := decodeChunkTyped([]byte(`{}`)); ch != nil {
		t.Errorf("空帧应返回 nil, got %+v", ch)
	}
}

func TestDecodeChunkTyped_MetaTruthyFilter(t *testing.T) {
	ch := decodeChunkTyped([]byte(`{"candidates":[{"content":{"parts":[{"text":"x"}],"role":"model"}}],"usageMetadata":{}}`))
	if ch == nil {
		t.Fatal("expected chunk")
	}
	if ch.UsageMetadata != nil {
		t.Errorf("假值 usageMetadata 应置 nil, got %+v", ch.UsageMetadata)
	}
	ch2 := decodeChunkTyped([]byte(`{"candidates":[{"content":{"parts":[{"text":"x"}],"role":"model"}}],"usageMetadata":null}`))
	if ch2 == nil || ch2.UsageMetadata != nil {
		t.Errorf("null usageMetadata 应置 nil, ch=%+v", ch2)
	}
}

func TestDecodeChunkTyped_RoleDefaultsToModel(t *testing.T) {
	ch := decodeChunkTyped([]byte(`{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`))
	if ch == nil {
		t.Fatal("expected chunk")
	}
	if got := ch.Candidates[0].Content.Role; got != "model" {
		t.Errorf("role=%q, want model", got)
	}
}

// TestDecodeChunkTypedVsLegacy_Equivalence 验证单趟强类型解码与 legacy map 路径字节级等价。
func TestDecodeChunkTypedVsLegacy_Equivalence(t *testing.T) {
	fixtures := []string{
		`{"candidates":[{"content":{"parts":[{"text":"Hello"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED","index":0}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"A"}],"role":"model"},"index":0},{"content":{"parts":[{"text":"B"}],"role":"model"},"index":1}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"search","args":"{\"q\":\"hello\"}"}}],"role":"model"},"index":0}]}`,
		`{"candidates":[]}`,
		`{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"totalTokenCount":3}}`,
		`{"candidates":[{"content":{"parts":[{"text":[{"text":"nested"},{"text":" text"}]}],"role":"model"},"finishReason":"STOP"}]}`,
		`{"candidates":[{"finishReason":"STOP","index":0}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"x"}]}}],"usageMetadata":{},"modelVersion":"gemini-4-argon","responseId":"r-1"}`,
		`{}`,
	}

	marshalChunk := func(ch *transform.GeminiChunk) string {
		if ch == nil {
			return "<nil>"
		}
		b, err := jsonx.Marshal(ch)
		if err != nil {
			return "ERR:" + err.Error()
		}
		return string(b)
	}

	for i, raw := range fixtures {
		t.Run(fmt.Sprintf("fixture_%02d", i+1), func(t *testing.T) {
			typed := marshalChunk(decodeChunkTyped([]byte(raw)))
			legacy := marshalChunk(decodeChunkLegacy([]byte(raw)))
			if typed != legacy {
				t.Fatalf("typed 与 legacy 不一致:\n  typed:  %s\n  legacy: %s", typed, legacy)
			}
		})
	}
}

func TestDecodeChunkTyped_NullCandidateFrame(t *testing.T) {
	ch := decodeChunkTyped([]byte(`{"candidates":[null]}`))
	if ch == nil {
		t.Fatal("期望 1 个非 nil chunk")
	}
	for _, c := range ch.Candidates {
		if c == nil {
			t.Fatal("nil 候选泄漏到输出")
		}
	}
}

func TestDecodeChunkTyped_NullPlusRealCandidate(t *testing.T) {
	raw := []byte(`{"candidates":[null,{"content":{"parts":[{"text":"ok"}],"role":"model"},"finishReason":"STOP","index":0}]}`)
	ch := decodeChunkTyped(raw)
	if ch == nil || len(ch.Candidates) != 1 || chunkFinishReasonTyped(ch) != "STOP" {
		t.Fatalf("期望过滤 null 候选并保留 STOP 候选, got %+v", ch)
	}
}
