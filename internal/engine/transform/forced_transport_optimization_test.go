package transform

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func transportFrame(parts ...Part) *GeminiChunk {
	return &GeminiChunk{Candidates: []*Candidate{{Index: 0, Content: &Content{Role: "model", Parts: parts}}}}
}
func visibleText(chunk *GeminiChunk) string {
	var b strings.Builder
	for _, c := range chunk.Candidates {
		if c.Content != nil {
			for _, p := range c.Content.Parts {
				if !p.Thought {
					b.WriteString(p.Text)
				}
			}
		}
	}
	return b.String()
}

func TestForcedTransportFirstVisibleChannel(t *testing.T) {
	for _, plainFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(plainFirst), func(t *testing.T) {
			u := NewForcedToolUnwrapper(testForcedName, false)
			plain := Part{Text: "plain"}
			tool := forcedCall(testForcedName, map[string]any{"content": "tool"})
			first, second := tool, plain
			if plainFirst {
				first, second = plain, tool
			}
			frame := transportFrame(first)
			u.Rewrite(frame)
			want := "tool"
			if plainFirst {
				want = "plain"
			}
			if visibleText(frame) != want {
				t.Fatal("first text missing")
			}
			frame = transportFrame(second, forcedCall("real", map[string]any{"a": 1}), Part{Text: "thought", Thought: true})
			u.Rewrite(frame)
			if visibleText(frame) != "" {
				t.Fatal("alternate text channel duplicated the reply")
			}
			parts := frame.Candidates[0].Content.Parts
			if len(parts) != 2 || parts[0].FunctionCall == nil || parts[0].FunctionCall.Name != "real" || !parts[1].Thought {
				t.Fatal("client tool/thought lost")
			}
			if extra := u.Flush(); extra != nil {
				t.Fatal("alternate text emitted again at EOF")
			}
		})
	}
}

func TestForcedTransportSameFrameChannelOrder(t *testing.T) {
	for _, plainFirst := range []bool{false, true} {
		u := NewForcedToolUnwrapper(testForcedName, false)
		parts := []Part{forcedCall(testForcedName, map[string]any{"content": "tool"}), {Text: "plain"}}
		want := "tool"
		if plainFirst {
			parts[0], parts[1] = parts[1], parts[0]
			want = "plain"
		}
		frame := transportFrame(parts...)
		u.Rewrite(frame)
		if visibleText(frame) != want {
			t.Fatalf("plainFirst=%t got=%q", plainFirst, visibleText(frame))
		}
	}
	// An empty transport header does not claim the text channel.
	u := NewForcedToolUnwrapper(testForcedName, false)
	frame := transportFrame(forcedCall(testForcedName, nil), Part{Text: "visible"})
	u.Rewrite(frame)
	if visibleText(frame) != "visible" {
		t.Fatal("empty header suppressed ordinary text")
	}
}

func TestForcedTransportFallbackPrecedesTerminalMarker(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		for _, nilContent := range []bool{false, true} {
			u := NewForcedToolUnwrapper(testForcedName, true)
			frame := transportFrame(Part{Text: "fallback"})
			if malformed {
				frame.Candidates[0].Content.Parts = append(frame.Candidates[0].Content.Parts, forcedCall(testForcedName, `{"wrong":1}`))
			}
			u.Rewrite(frame)
			if visibleText(frame) != "" {
				t.Fatal("required fallback was not buffered")
			}
			end := transportFrame()
			end.Candidates[0].FinishReason = "STOP"
			if nilContent {
				end.Candidates[0].Content = nil
			}
			u.Rewrite(end)
			if visibleText(end) != "fallback" || end.Candidates[0].FinishReason != "STOP" {
				t.Fatal("fallback arrived after the terminal marker or was lost")
			}
			if u.Flush() != nil {
				t.Fatal("fallback was emitted twice")
			}
		}
	}
}

func TestForcedTransportFragmentSnapshotFallbackTransitions(t *testing.T) {
	u := NewForcedToolUnwrapper(testForcedName, true)
	inputs := []any{`{"content":"a`, `b`, map[string]any{"content": "abc"}, ` `}
	var output strings.Builder
	for _, args := range inputs {
		frame := transportFrame(forcedCall(testForcedName, args))
		u.Rewrite(frame)
		output.WriteString(visibleText(frame))
	}
	if output.String() != "abc" {
		t.Fatalf("snapshot duplicated prefix: %q", output.String())
	}
	// The compatibility fallback still handles fenced snapshots after fragments.
	u = NewForcedToolUnwrapper(testForcedName, true)
	frame := transportFrame(forcedCall(testForcedName, `{"content":"a`))
	u.Rewrite(frame)
	frame = transportFrame(forcedCall(testForcedName, "```json\n{\"content\":\"ab\"}\n```"))
	u.Rewrite(frame)
	if u.monotonic[0] {
		t.Fatal("invalid decoder retained append-only fast path")
	}
}

func TestForcedTransportRespectsStructuredAndNamedToolRequests(t *testing.T) {
	requests := []*GeminiRequest{
		{GenerationConfig: &GenerationConfig{ResponseMimeType: "application/json"}},
		{GenerationConfig: &GenerationConfig{ResponseSchema: map[string]any{"type": "object"}}},
		{ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"real"}}}},
	}
	for _, req := range requests {
		if ForcedModeForAntiTruncate("gemini-3.7-flash", req) != config.ForcedModeOff {
			t.Fatal("explicit client transport was overridden")
		}
	}
	if ForcedModeForAntiTruncate("gemini-3.7-flash", &GeminiRequest{GenerationConfig: &GenerationConfig{ResponseMimeType: "text/plain"}}) != config.ForcedModeRequired {
		t.Fatal("plain text transport incorrectly skipped")
	}
}

func TestForcedDecoderEscapedKeyAndAllByteSplits(t *testing.T) {
	for _, text := range []string{"中文😀\n\\\"end", "<p>plain</p>", "", strings.Repeat("中", 100)} {
		value, _ := json.Marshal(text)
		raw := `{"\u0063ontent":` + string(value) + `}`
		for cut := 0; cut <= len(raw); cut++ {
			d := &forcedContentDecoder{}
			if !d.Feed(raw[:cut]) || !d.Feed(raw[cut:]) || d.Content() != text || !d.complete {
				t.Fatalf("text=%q cut=%d complete=%t invalid=%t got=%q", text, cut, d.complete, d.invalid, d.Content())
			}
		}
	}
}

func TestForcedDecoderInvalidSuffixAndUnpairedSurrogates(t *testing.T) {
	for _, raw := range []string{`{"content":"\uD83D"}`, `{"content":"\uD83Dx"}`, `{"content":"\uD83D\n"}`, "{\"content\":\"a\nb\"}", `{"content":"ok"]`, `{"content":"ok",}`, `{"x":[1,],"content":"x"}`} {
		t.Run(fmt.Sprintf("%q", raw), func(t *testing.T) {
			for cut := 0; cut <= len(raw); cut++ {
				d := &forcedContentDecoder{}
				d.Feed(raw[:cut])
				d.Feed(raw[cut:])
				if !d.invalid {
					t.Fatalf("accepted malformed input split at %d", cut)
				}
			}
		})
	}
}

func TestStreamIntegrityKeepsProviderEndingOverBadArguments(t *testing.T) {
	for _, finish := range []string{"SAFETY", "MAX_TOKENS", "MALFORMED_FUNCTION_CALL", "new_unknown_reason"} {
		g := StreamIntegrityGuard{}
		frame := transportFrame(forcedCall("real", `{"bad`))
		frame.Candidates[0].FinishReason = finish
		g.Observe(frame)
		want := IntegrityIncomplete
		if finish == "SAFETY" {
			want = IntegrityFilter
		}
		if finish == "MAX_TOKENS" {
			want = IntegrityLength
		}
		if got := g.Finalize(); got.Outcome != want || got.FinishReason != finish {
			t.Fatalf("%s: %+v", finish, got)
		}
	}
	g := StreamIntegrityGuard{}
	g.Observe(&GeminiChunk{PromptFeedback: &PromptFeedback{BlockReason: "JAILBREAK"}})
	if got := g.Finalize(); got.Outcome != IntegrityFilter || got.FinishReason != "JAILBREAK" {
		t.Fatalf("prompt block missing: %+v", got)
	}
}

func BenchmarkForcedArgumentAccumulation(b *testing.B) {
	fragment := strings.Repeat("x", 64)
	for _, count := range []int{256, 4096} {
		for _, legacy := range []bool{true, false} {
			b.Run(fmt.Sprintf("fragments=%d/legacy=%t", count, legacy), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					var result string
					if legacy {
						raw := `{"content":"`
						for i := 0; i < count; i++ {
							raw += fragment
						}
						raw += `"}`
						result = raw
					} else {
						acc := forcedArgsAccumulator{}
						acc.Add(`{"content":"`)
						for i := 0; i < count; i++ {
							acc.Add(fragment)
						}
						result = acc.Add(`"}`)
					}
					if len(result) != count*len(fragment)+14 {
						b.Fatalf("wrong accumulated length %d", len(result))
					}
				}
			})
		}
	}
}
