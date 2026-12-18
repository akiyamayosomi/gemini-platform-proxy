package transform

import (
	"strings"
	"testing"
)

func TestNativeToolStreamClosesGracefullyOnMaxTokens(t *testing.T) {
	t.Run("open partial call closes with real MAX_TOKENS", func(t *testing.T) {
		normalizer := NewNativeToolStream("vertex_emit_native")
		unwrap := NewForcedToolUnwrapper("vertex_emit_native", true)
		frames := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"前半段","willContinue":true}],"willContinue":true}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"stringValue":"后半段","willContinue":true}],"willContinue":true}}]},"finishReason":"MAX_TOKENS"}]}`,
		}
		var text strings.Builder
		var finish string
		for i, frame := range frames {
			ch := toolStreamChunk(t, frame)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatalf("frame %d rewrite error: %v", i, err)
			}
			unwrap.Rewrite(ch)
			if ch.Candidates[0].FinishReason != "" {
				finish = ch.Candidates[0].FinishReason
			}
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatalf("MAX_TOKENS should close partial call cleanly, got: %v", err)
		}
		if text.String() != "前半段后半段" || finish != FinishReasonMaxTokens {
			t.Fatalf("got text=%q finish=%q", text.String(), finish)
		}
		audit := &ToolTransportAudit{}
		audit.Capture(unwrap)
		if !audit.Restored || audit.ArgumentsComplete == nil || !*audit.ArgumentsComplete {
			t.Fatalf("unexpected audit: %s", audit.JSON())
		}
	})

	t.Run("unopened call on MAX_TOKENS ends without error", func(t *testing.T) {
		normalizer := NewNativeToolStream("vertex_emit_native")
		frames := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","id":"call-1","willContinue":true}}]}}]}`,
			`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`,
		}
		for i, frame := range frames {
			if err := normalizer.Rewrite(toolStreamChunk(t, frame)); err != nil {
				t.Fatalf("frame %d error: %v", i, err)
			}
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatalf("unexpected Finish error: %v", err)
		}
	})
}

func TestNativeToolStreamContinuationCrossSegmentRelaxation(t *testing.T) {
	t.Run("changed call ID and independent delta snapshot after thought frame", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		var text strings.Builder

		seg1 := []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"第一段较长内容","willContinue":true}],"willContinue":true}}]}}]}`,
		}
		for _, frame := range seg1 {
			ch := toolStreamChunk(t, frame)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatal(err)
			}
			unwrap.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}

		normalizer.BeginContinuationSegment()
		unwrap.BeginContinuationSegment()

		seg2 := []string{
			// Thought frame before tool call must not consume the resumed window.
			`{"candidates":[{"content":{"parts":[{"text":"继续思考","thought":true}]}}]}`,
			// Header frame changes ID, followed by an independent shorter delta snapshot.
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-2","willContinue":true}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call-2","args":{"content":"续段"}}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call-2","partialArgs":[{"jsonPath":"$.content","stringValue":"结尾"}],"willContinue":false}}]},"finishReason":"STOP"}]}`,
		}
		var thoughts strings.Builder
		for i, frame := range seg2 {
			ch := toolStreamChunk(t, frame)
			if err := normalizer.Rewrite(ch); err != nil {
				t.Fatalf("seg2 frame %d rewrite error: %v", i, err)
			}
			unwrap.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				if p.Thought {
					thoughts.WriteString(p.Text)
				} else {
					text.WriteString(p.Text)
				}
			}
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if text.String() != "第一段较长内容续段结尾" || thoughts.String() != "继续思考" {
			t.Fatalf("text=%q thoughts=%q", text.String(), thoughts.String())
		}
		// Single-segment strictness remains active after the resumed boundary is consumed.
		if err := normalizer.Rewrite(toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-3","willContinue":false}}]}}]}`)); err == nil {
			t.Fatal("ID change after resumed frame consumed must still be rejected")
		}
	})

	t.Run("resumed cumulative snapshot deduplicates prefix without repeating", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		var text strings.Builder

		ch1 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"前半","willContinue":false}],"willContinue":false}}]}}]}`)
		if err := normalizer.Rewrite(ch1); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch1)
		for _, p := range ch1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		normalizer.BeginContinuationSegment()
		unwrap.BeginContinuationSegment()

		ch2 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-2","args":{"content":"前半后半"}}}]},"finishReason":"STOP"}]}`)
		if err := normalizer.Rewrite(ch2); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch2)
		for _, p := range ch2.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if text.String() != "前半后半" {
			t.Fatalf("expected deduplicated text %q, got %q", "前半后半", text.String())
		}
	})

	t.Run("legacy to native switch across continuation segments", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		var text strings.Builder

		ch1 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","args":{"content":"旧段"}}}]}}]}`)
		if err := normalizer.Rewrite(ch1); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch1)
		for _, p := range ch1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		normalizer.BeginContinuationSegment()
		unwrap.BeginContinuationSegment()

		ch2 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-2","partialArgs":[{"jsonPath":"$.content","stringValue":"新段"}],"willContinue":false}}]},"finishReason":"STOP"}]}`)
		if err := normalizer.Rewrite(ch2); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch2)
		for _, p := range ch2.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if text.String() != "旧段新段" {
			t.Fatalf("got %q", text.String())
		}
	})

	t.Run("closed partial call reopens cleanly on continuation segment", func(t *testing.T) {
		normalizer := NewNativeToolStream("emit")
		unwrap := NewForcedToolUnwrapper("emit", true)
		var text strings.Builder

		ch1 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"第一段","willContinue":false}],"willContinue":false}}]}}]}`)
		if err := normalizer.Rewrite(ch1); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch1)
		for _, p := range ch1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		normalizer.BeginContinuationSegment()
		unwrap.BeginContinuationSegment()

		ch2 := toolStreamChunk(t, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit","id":"call-2","partialArgs":[{"jsonPath":"$.content","stringValue":"第二段"}],"willContinue":false}}]},"finishReason":"STOP"}]}`)
		if err := normalizer.Rewrite(ch2); err != nil {
			t.Fatal(err)
		}
		unwrap.Rewrite(ch2)
		for _, p := range ch2.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if err := normalizer.Finish(); err != nil {
			t.Fatal(err)
		}
		if text.String() != "第一段第二段" {
			t.Fatalf("got %q", text.String())
		}
	})
}

func TestForcedToolUnwrapperContinuationChannelSwitches(t *testing.T) {
	t.Run("tool to plain text fallback across continuation preserves audit", func(t *testing.T) {
		u := NewForcedToolUnwrapper(testForcedName, true)
		var text strings.Builder

		f1 := &GeminiChunk{Candidates: []*Candidate{{
			Index:   0,
			Content: &Content{Role: "model", Parts: []Part{forcedCall(testForcedName, map[string]any{"content": "工具段"})}},
		}}}
		u.Rewrite(f1)
		for _, p := range f1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		u.BeginContinuationSegment()

		f2 := &GeminiChunk{Candidates: []*Candidate{{
			Index:   0,
			Content: &Content{Role: "model", Parts: []Part{{Text: "纯文1"}}},
		}}}
		f3 := &GeminiChunk{Candidates: []*Candidate{{
			Index:        0,
			Content:      &Content{Role: "model", Parts: []Part{{Text: "纯文2"}}},
			FinishReason: "STOP",
		}}}
		for _, ch := range []*GeminiChunk{f2, f3} {
			u.Rewrite(ch)
			for _, p := range ch.Candidates[0].Content.Parts {
				text.WriteString(p.Text)
			}
		}
		if text.String() != "工具段纯文1纯文2" {
			t.Fatalf("got %q", text.String())
		}
		audit := &ToolTransportAudit{}
		audit.Capture(u)
		if !audit.Restored || !audit.PlainFallback {
			t.Fatalf("expected both Restored and PlainFallback in audit, got: %s", audit.JSON())
		}
	})

	t.Run("prefer mode plain text to tool call across continuation preserves audit", func(t *testing.T) {
		u := NewForcedToolUnwrapper(testForcedName, false)
		var text strings.Builder

		f1 := &GeminiChunk{Candidates: []*Candidate{{
			Index:   0,
			Content: &Content{Role: "model", Parts: []Part{{Text: "普通首段"}}},
		}}}
		u.Rewrite(f1)
		for _, p := range f1.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}

		u.BeginContinuationSegment()

		f2 := &GeminiChunk{Candidates: []*Candidate{{
			Index:        0,
			Content:      &Content{Role: "model", Parts: []Part{forcedCall(testForcedName, map[string]any{"content": "工具续段"})}},
			FinishReason: "STOP",
		}}}
		u.Rewrite(f2)
		for _, p := range f2.Candidates[0].Content.Parts {
			text.WriteString(p.Text)
		}
		if text.String() != "普通首段工具续段" {
			t.Fatalf("got %q", text.String())
		}
		audit := &ToolTransportAudit{}
		audit.Capture(u)
		if !audit.Restored || !audit.PlainFallback {
			t.Fatalf("expected both Restored and PlainFallback in audit, got: %s", audit.JSON())
		}
	})
}
