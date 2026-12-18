package transform

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"strings"
)

type nativeTextCall struct {
	name, id, lastName, lastID  string
	native, open, closed, ended bool
	resumed                     bool
	visible, more               bool
	lastArgPath                 string
	legacyData                  bool
	size                        int
	digest                      hash.Hash
	decoder                     forcedContentDecoder
}

// NativeToolStream 按候选下标跟踪单次上游流中的原生工具参数分片并重组为 JSON 字符串。
type NativeToolStream struct {
	owned string
	calls map[int]*nativeTextCall
}

func NewNativeToolStream(owned string) *NativeToolStream {
	if owned == "" {
		return nil
	}
	return &NativeToolStream{owned: owned, calls: make(map[int]*nativeTextCall)}
}

func (s *NativeToolStream) BeginContinuationSegment() {
	if s == nil {
		return
	}
	for _, call := range s.calls {
		if call != nil {
			call.resumed = true
		}
	}
}

func classifyContentPath(path string) (content, nested bool) {
	for _, field := range [...]string{"$.content", ".content", "content", "$['content']", `$["content"]`} {
		if rest, ok := strings.CutPrefix(path, field); ok {
			if rest == "" {
				return true, false
			}
			if rest[0] == '.' || rest[0] == '[' {
				return false, true
			}
		}
	}
	return false, false
}

func (st *nativeTextCall) appendText(out *strings.Builder, text string) error {
	if st.ended || st.closed {
		return fmt.Errorf("tool argument stream: data after content end")
	}
	if !st.open {
		out.WriteString(`{"content":"`)
		st.open = true
	}
	encoded, _ := json.Marshal(text)
	out.Write(encoded[1 : len(encoded)-1])
	if st.digest == nil {
		st.digest = sha256.New()
	}
	_, _ = st.digest.Write([]byte(text))
	st.size += len(text)
	if text != "" {
		st.visible = true
	}
	return nil
}

func (st *nativeTextCall) prepareResumedWrite(resetDigest bool) {
	if st.ended {
		st.open, st.closed, st.ended, st.more = false, false, false, false
		st.size, st.digest = 0, nil
		return
	}
	if st.closed {
		st.closed, st.more = false, false
	}
	if resetDigest {
		st.size, st.digest = 0, nil
	}
}

func (st *nativeTextCall) snapshot(out *strings.Builder, args any) error {
	var obj map[string]any
	switch v := args.(type) {
	case map[string]any:
		obj = v
	case string:
		if err := json.Unmarshal([]byte(v), &obj); err != nil {
			return fmt.Errorf("tool argument stream: invalid args snapshot")
		}
	default:
		return fmt.Errorf("tool argument stream: expected args object")
	}
	value, present := obj[forcedContentKey]
	if !present {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("tool argument stream: expected content string in args snapshot")
	}
	if len(text) < st.size {
		if !st.resumed {
			return fmt.Errorf("tool argument stream: conflicting args snapshot")
		}
		st.prepareResumedWrite(true)
		return st.appendText(out, text)
	}
	prefix := sha256.Sum256([]byte(text[:st.size]))
	if st.digest != nil && !bytes.Equal(prefix[:], st.digest.Sum(nil)) {
		if !st.resumed {
			return fmt.Errorf("tool argument stream: conflicting args snapshot")
		}
		st.prepareResumedWrite(true)
		return st.appendText(out, text)
	}
	if len(text) == st.size && st.open {
		return nil
	}
	delta := text[st.size:]
	if st.resumed && (st.ended || st.closed) {
		st.prepareResumedWrite(false)
	}
	return st.appendText(out, delta)
}

func (st *nativeTextCall) end(out *strings.Builder) error {
	if st.ended {
		return nil
	}
	if !st.open {
		return fmt.Errorf("tool argument stream: incomplete content")
	}
	out.WriteString(`"}`)
	st.more = false
	st.closed, st.ended = true, true
	return nil
}

func (st *nativeTextCall) endPartial(out *strings.Builder) {
	if st.ended {
		return
	}
	if st.open {
		out.WriteString(`"}`)
	}
	st.closed, st.ended = true, true
}

func (s *NativeToolStream) Rewrite(chunk *GeminiChunk) error {
	if s == nil || chunk == nil {
		return nil
	}
	for _, cand := range chunk.Candidates {
		if cand == nil {
			continue
		}
		st := s.calls[cand.Index]
		if st == nil {
			st = &nativeTextCall{}
			s.calls[cand.Index] = st
		}
		if cand.Content != nil {
			for i := range cand.Content.Parts {
				p := &cand.Content.Parts[i]
				if p.FunctionCall == nil {
					continue
				}
				fc := *p.FunctionCall
				p.FunctionCall = &fc
				if fc.Name != "" {
					st.lastName, st.lastID = fc.Name, fc.ID
				} else if fc.ID != "" && st.id != "" && fc.ID == st.id {
					fc.Name = s.owned
				} else if st.lastName != "" && (fc.ID == "" || fc.ID == st.lastID) {
					fc.Name = st.lastName
				} else if st.resumed && st.lastName == s.owned {
					fc.Name = s.owned
				}
				if fc.Name != s.owned {
					continue
				}
				if st.id != "" && fc.ID != "" && st.id != fc.ID {
					if !st.resumed {
						return fmt.Errorf("tool argument stream: synthetic call ID changed")
					}
					st.id, st.lastID = fc.ID, fc.ID
				}
				if fc.ID != "" {
					st.id = fc.ID
				}
				st.name = s.owned
				if fc.ID == "" {
					fc.ID = st.id
				}
				if empty, ok := fc.Args.(map[string]any); ok && len(empty) == 0 {
					fc.Args = nil
				}
				hasPayload := len(fc.PartialArgs) > 0 || fc.Args != nil
				if st.resumed && st.native && fc.PartialArgs == nil && fc.WillContinue == nil && fc.Args != nil {
					if sArg, ok := fc.Args.(string); ok && !isCompleteJSONObject(sArg) {
						st.native = false
						st.legacyData = true
						st.open, st.closed, st.ended, st.more = false, false, false, false
						st.size, st.digest = 0, nil
					}
				}
				if fc.PartialArgs != nil || fc.WillContinue != nil || st.native {
					if st.legacyData {
						if !st.resumed {
							return fmt.Errorf("tool argument stream: native arguments after legacy args")
						}
						st.legacyData = false
						st.open, st.closed, st.ended, st.more = false, false, false, false
						st.size, st.digest = 0, nil
					}
					st.native = true
					var out strings.Builder
					for _, arg := range fc.PartialArgs {
						if path := strings.TrimSpace(arg.JSONPath); path != "" {
							st.lastArgPath = path
						}
						content, nested := classifyContentPath(st.lastArgPath)
						if nested || st.lastArgPath == "" {
							return fmt.Errorf("tool argument stream: expected string at $.content")
						}
						if !content {
							continue
						}
						if arg.NumberValue != nil || arg.BoolValue != nil || arg.NullValue != nil || arg.nullValueSet {
							return fmt.Errorf("tool argument stream: expected string at $.content")
						}
						if arg.StringValue == nil {
							// Field-close marker emitted on $.content without repeating stringValue.
							if st.open && (!arg.willContinueSet || !arg.WillContinue) {
								st.more = false
								st.closed = true
								continue
							}
							return fmt.Errorf("tool argument stream: expected string at $.content")
						}
						if st.resumed && (st.ended || st.closed) {
							st.prepareResumedWrite(false)
						}
						if err := st.appendText(&out, *arg.StringValue); err != nil {
							return err
						}
						st.more = arg.WillContinue
						if arg.willContinueSet && !arg.WillContinue {
							st.closed = true
						}
					}
					if fc.Args != nil {
						if err := st.snapshot(&out, fc.Args); err != nil {
							return err
						}
					}
					if fc.WillContinue != nil && !*fc.WillContinue {
						if err := st.end(&out); err != nil {
							return err
						}
					}
					// Missing markers do not end a call: await explicit end or a valid STOP.
					fc.Args = out.String()
					fc.PartialArgs = nil
					fc.WillContinue = nil
					fc.NativeTransport = true
				} else if fc.Args != nil {
					st.legacyData = true
				}
				if st.resumed && (hasPayload || st.ended) {
					st.resumed = false
				}
				if !st.visible {
					if args, ok := fc.Args.(map[string]any); ok {
						if text, ok := args[forcedContentKey].(string); ok && text != "" {
							st.visible = true
						}
					} else {
						text := forcedArgsText(fc.Args)
						if isCompleteJSONObject(text) && !fc.NativeTransport {
							st.decoder.Reset()
						}
						if text != "" {
							st.decoder.Feed(text)
						}
					}
					if st.decoder.Content() != "" {
						st.visible = true
						st.decoder.Reset()
					}
				}
				fc.TransportPending = !st.visible
			}
		}
		if cand.FinishReason == "STOP" && st.native && !st.ended {
			var out strings.Builder
			if err := st.end(&out); err != nil {
				return err
			}
			if cand.Content == nil {
				cand.Content = &Content{Role: "model"}
			}
			cand.Content.Parts = append(cand.Content.Parts, Part{FunctionCall: &FunctionCall{Name: s.owned, ID: st.id, Args: out.String(), NativeTransport: true, TransportPending: !st.visible}})
		} else if isTerminalFinish(cand.FinishReason) && cand.FinishReason != "CONTINUATION" && st.native && !st.ended {
			if cand.FinishReason == FinishReasonMaxTokens || st.open {
				var out strings.Builder
				st.endPartial(&out)
				if out.Len() > 0 {
					if cand.Content == nil {
						cand.Content = &Content{Role: "model"}
					}
					cand.Content.Parts = append(cand.Content.Parts, Part{FunctionCall: &FunctionCall{Name: s.owned, ID: st.id, Args: out.String(), NativeTransport: true, TransportPending: !st.visible}})
				}
			}
		}
	}
	return nil
}

func (s *NativeToolStream) Finish() error {
	if s == nil {
		return nil
	}
	for _, call := range s.calls {
		if call.native && !call.ended {
			return fmt.Errorf("tool argument stream: incomplete call at EOF")
		}
	}
	return nil
}
