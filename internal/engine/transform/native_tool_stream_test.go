package transform

import (
	"encoding/json"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"strings"
	"testing"
)

func toolStreamChunk(t *testing.T, raw string) *GeminiChunk {
	t.Helper()
	var chunk GeminiChunk
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
		t.Fatal(err)
	}
	return &chunk
}

func TestToolStreamLegacyNamelessFragments(t *testing.T) {
	normalizer := NewNativeToolStream(testForcedName)
	unwrap := NewForcedToolUnwrapper(testForcedName, true)
	fragments := []FunctionCall{{Name: testForcedName}, {Args: `{"content":"上半`}, {Args: `，下半"}`}}
	var text strings.Builder
	for i, fc := range fragments {
		ch := &GeminiChunk{Candidates: []*Candidate{{Content: &Content{Parts: []Part{{FunctionCall: &fc}}}}}}
		if err := normalizer.Rewrite(ch); err != nil {
			t.Fatal(err)
		}
		if i == 0 && SharedModelFamilyRouter().For("gemini-4-argon").IsValidChunk(ch) {
			t.Fatal("tool name alone must not win")
		}
		unwrap.Rewrite(ch)
		for _, p := range ch.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if i == 1 && text.String() != "上半" {
			t.Fatalf("first fragment must be delivered before closing JSON: %q", text.String())
		}
	}
	if text.String() != "上半，下半" {
		t.Fatal(text.String())
	}
	audit := &ToolTransportAudit{}
	audit.Capture(unwrap)
	if !audit.Restored || audit.ArgumentsComplete == nil || !*audit.ArgumentsComplete {
		t.Fatal(audit.JSON())
	}
}

func TestToolStreamNativeIncrementalAndEmptyEndMarker(t *testing.T) {
	normalizer := NewNativeToolStream("vertex_emit_native")
	unwrap := NewForcedToolUnwrapper("vertex_emit_native", true)
	frames := []string{
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.content","stringValue":"中文\n😀\"","willContinue":true}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partial_args":[{"json_path":"$.content","string_value":"结尾"}],"will_continue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{}}]},"finishReason":"STOP"}]}`,
	}
	var text strings.Builder
	for i, frame := range frames {
		ch := toolStreamChunk(t, frame)
		if err := normalizer.Rewrite(ch); err != nil {
			t.Fatal(i, err)
		}
		unwrap.Rewrite(ch)
		for _, p := range ch.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if i == 1 && text.String() != "中文\n😀\"" {
			t.Fatalf("native text was buffered until EOF: %q", text.String())
		}
	}
	if err := normalizer.Finish(); err != nil {
		t.Fatal(err)
	}
	if text.String() != "中文\n😀\"结尾" {
		t.Fatal(text.String())
	}
	audit := &ToolTransportAudit{}
	audit.Capture(unwrap)
	if !audit.NativeArguments || !audit.Restored || audit.ArgumentsComplete == nil || !*audit.ArgumentsComplete {
		t.Fatal(audit.JSON())
	}
}

func TestToolStreamRejectsMalformedNativeAndTruncatedCalls(t *testing.T) {
	for _, raw := range []string{
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","partialArgs":[{"jsonPath":"$.content[0]","stringValue":"x"}]}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","partialArgs":[{"jsonPath":"$.content","numberValue":5}]}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","partialArgs":[{"jsonPath":"$.extra","stringValue":"x"}],"willContinue":false}}]}}]}`,
	} {
		n := NewNativeToolStream("vertex_emit_native")
		if n.Rewrite(toolStreamChunk(t, raw)) == nil {
			t.Fatal("accepted malformed native stream")
		}
	}
	n := NewNativeToolStream("vertex_emit_native")
	_ = n.Rewrite(toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","willContinue":true}}]}}]}`))
	if n.Finish() == nil {
		t.Fatal("incomplete native call accepted")
	}
}

func TestToolStreamIgnoresExtraArgumentFragmentsAndSnapshots(t *testing.T) {
	normalizer := NewNativeToolStream("vertex_emit_native")
	unwrap := NewForcedToolUnwrapper("vertex_emit_native", true)
	frames := []string{
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","partialArgs":[{"jsonPath":"$.content","stringValue":"hello ","willContinue":true}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"args":{"ignored":{"nested":true}},"partialArgs":[{"jsonPath":"$.note[0]","stringValue":"ignore","willContinue":true},{"stringValue":" this too"},{"jsonPath":"$.note[1]","numberValue":123}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.content","stringValue":"world","willContinue":true},{"stringValue":"!","willContinue":false},{"jsonPath":"$.isDone","boolValue":true,"willContinue":true}],"willContinue":false}}]},"finishReason":"STOP"}]}`,
	}
	var text strings.Builder
	for _, frame := range frames {
		chunk := toolStreamChunk(t, frame)
		if err := normalizer.Rewrite(chunk); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(chunk)
		for _, part := range chunk.Candidates[0].Content.Parts {
			text.WriteString(part.Text)
		}
	}
	if err := normalizer.Finish(); err != nil || text.String() != "hello world!" {
		t.Fatalf("unexpected result %q: %v", text.String(), err)
	}
}

func TestToolStreamRESTCapabilityAndImmutableRequests(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	req := &GeminiRequest{Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}}, ForcedToolName: testForcedName, ForcedToolMode: config.ForcedModeRequired}
	for _, model := range []string{"gemini-4-argon", "gemini-4-carbon", "gemini-5-future-preview", "gemini-3.7-flash", "gemini-2.5-flash", "gemini-3.1-flash-lite"} {
		strategy := SharedModelFamilyRouter().For(model)
		rest := strategy.BuildRESTRequest(model, req, cfg)
		want := model != "gemini-2.5-flash" && model != "gemini-3.1-flash-lite"
		if rest.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments != want {
			t.Fatal(model, "REST stream capability")
		}
	}
	if req.ToolConfig != nil || len(req.Contents) != 1 {
		t.Fatal("mutated shared input")
	}
}

func TestNativeToolStreamBracesFragmentAndTrailingMarkers(t *testing.T) {
	t.Run("literal braces fragment in native stream never resets decoder or buffer", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		frames := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"c1","partialArgs":[{"jsonPath":"$.content","stringValue":"prefix ","willContinue":true}]}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","partialArgs":[{"jsonPath":"$.content","stringValue":"{}"}]}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","partialArgs":[{"jsonPath":"$.content","stringValue":" { }"}]}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","partialArgs":[{"jsonPath":"$.content","stringValue":" suffix","willContinue":false}]}}]},"finishReason":"STOP"}]}`,
		}
		var text strings.Builder
		for i, raw := range frames {
			ch := toolStreamChunk(t, raw)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatalf("frame %d err: %v", i, err)
			}
			unwrap.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if got := text.String(); got != "prefix {} { } suffix" {
			t.Fatalf("got %q, want %q", got, "prefix {} { } suffix")
		}
		audit := &ToolTransportAudit{}
		audit.Capture(unwrap)
		if !audit.Restored || audit.ArgumentsComplete == nil || !*audit.ArgumentsComplete {
			t.Fatalf("unexpected audit: %s", audit.JSON())
		}
	})

	t.Run("field-close marker without stringValue closes cleanly", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		frames := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"hello world","willContinue":true}]}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.content"}]}}]},"finishReason":"STOP"}]}`,
		}
		var text strings.Builder
		for _, raw := range frames {
			ch := toolStreamChunk(t, raw)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatal(err)
			}
			unwrap.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}
		if err := normalizer.Finish(); err != nil || text.String() != "hello world" {
			t.Fatalf("text=%q err=%v", text.String(), err)
		}
	})

	for _, fr := range []string{"MALFORMED_FUNCTION_CALL", "OTHER"} {
		t.Run("terminal finish "+fr+" closes open native call without EOF error", func(t *testing.T) {
			normalizer := NewNativeToolStream("emit")
			unwrap := NewForcedToolUnwrapper("emit", true)
			frames := []string{
				`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","partialArgs":[{"jsonPath":"$.content","stringValue":"partial tail","willContinue":true}]}}]}}]}`,
				`{"candidates":[{"finishReason":"` + fr + `"}]}`,
			}
			var text strings.Builder
			for _, raw := range frames {
				ch := toolStreamChunk(t, raw)
				if err := normalizer.Rewrite(ch); err != nil {
					t.Fatal(err)
				}
				unwrap.Rewrite(ch)
				if ch.Candidates[0].Content != nil {
					for _, p := range ch.Candidates[0].Content.Parts {
						text.WriteString(p.Text)
					}
				}
			}
			if err := normalizer.Finish(); err != nil {
				t.Fatalf("unexpected Finish err on %s: %v", fr, err)
			}
			if text.String() != "partial tail" {
				t.Fatalf("got %q", text.String())
			}
		})
	}

	t.Run("resumed unclosed call resets digest across multiple continuation snapshots", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		var text strings.Builder

		ch1 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"c1","partialArgs":[{"jsonPath":"$.content","stringValue":"seg1 very long content","willContinue":true}]}}]}}]}`)
		if err := normalizer.Rewrite(ch1); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch1)
		for _, p := range ch1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		normalizer.BeginContinuationSegment()
		unwrap.BeginContinuationSegment()

		seg2 := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"c2","args":{"content":"seg2"}}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"c2","args":{"content":"seg2+tail"}}}]},"finishReason":"STOP"}]}`,
		}
		for i, raw := range seg2 {
			ch := toolStreamChunk(t, raw)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatalf("seg2 frame %d err: %v", i, err)
			}
			unwrap.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if text.String() != "seg1 very long contentseg2+tail" {
			t.Fatalf("got %q", text.String())
		}
	})
}
