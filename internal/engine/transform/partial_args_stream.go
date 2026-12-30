package transform

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// 本文件实现 Google Vertex REST 原生流式工具参数（partialArgs）的通用增量 JSON 组装器，
// 供 OpenAI 流式转换器与上游流式聚合（StreamChatCollect）复用。

type partialPathSeg struct {
	isIndex bool
	key     string
	index   int
}

type partialJSONContainer struct {
	isArray   bool
	key       string
	index     int
	hasItem   bool
	nextIndex int
}

// PartialArgsAssembler 将单次函数调用跨帧下发的 Vertex partialArgs 增量重组为严格合法的 JSON 字符串片段。
// 每调用一次 Feed 返回本帧新增的 JSON 文本；调用 Close 补齐未闭合字符串与容器括号（无参数时返回 "{}"）。
type PartialArgsAssembler struct {
	lastPath   string
	started    bool
	ended      bool
	inString   bool
	stringPath []partialPathSeg
	stack      []partialJSONContainer
	emitted    bool
}

// HasEmitted 返回是否已经通过 partialArgs 发射过任何 JSON 参数片段。
func (a *PartialArgsAssembler) HasEmitted() bool {
	return a != nil && a.emitted
}

// Ended 返回该调用是否已经完成 JSON 闭合。
func (a *PartialArgsAssembler) Ended() bool {
	return a != nil && a.ended
}

// MarkEnded 将该调用标记为已结束（例如已通过完整 args 快照一次性输出完毕）。
func (a *PartialArgsAssembler) MarkEnded() {
	if a == nil {
		return
	}
	a.ended = true
	a.inString = false
	a.stack = nil
}

// Feed 消费一帧内的 partialArgs 列表，返回本帧新生成的 JSON 增量片段。
func (a *PartialArgsAssembler) Feed(args []PartialArg) string {
	if a == nil || a.ended || len(args) == 0 {
		return ""
	}
	var out strings.Builder
	for _, arg := range args {
		rawPath := strings.TrimSpace(arg.JSONPath)
		if rawPath != "" {
			a.lastPath = rawPath
		}
		path := a.lastPath
		segs, ok := parsePartialArgPath(path)
		if !ok || len(segs) == 0 {
			continue
		}

		hasVal := arg.StringValue != nil || arg.NumberValue != nil || arg.BoolValue != nil || arg.NullValue != nil || arg.nullValueSet

		// 延续当前开放中的字符串分片：直接追加转义内容，实现逐帧零延迟输出。
		if a.inString && partialPathEqual(segs, a.stringPath) {
			if arg.StringValue != nil {
				writeJSONStringInner(&out, *arg.StringValue)
				a.emitted = true
				if arg.willContinueSet && !arg.WillContinue {
					out.WriteByte('"')
					a.inString = false
					a.stringPath = nil
				}
				continue
			}
			if !hasVal {
				// 空值字段闭合标记：关闭当前开放字符串。
				out.WriteByte('"')
				a.inString = false
				a.stringPath = nil
				a.emitted = true
				continue
			}
		}

		if !hasVal {
			// 未命中当前开放字符串的空闭合标记，无需输出脏键。
			continue
		}

		// 切换到新字段前先关闭前一个开放字符串。
		if a.inString {
			out.WriteByte('"')
			a.inString = false
			a.stringPath = nil
		}

		if !a.started {
			out.WriteByte('{')
			a.started = true
			a.stack = append(a.stack, partialJSONContainer{isArray: false})
		}

		parentSegs := segs[:len(segs)-1]
		leaf := segs[len(segs)-1]

		// 查找容器栈与目标父路径的最长公共前缀。
		common := 0
		for common < len(parentSegs) && common+1 < len(a.stack) {
			seg := parentSegs[common]
			wantArray := segs[common+1].isIndex
			cur := a.stack[common+1]
			if cur.isArray != wantArray {
				break
			}
			if seg.isIndex {
				if cur.index != seg.index {
					break
				}
			} else {
				if cur.key != seg.key {
					break
				}
			}
			common++
		}

		// 倒序闭合不再属于目标前缀的子容器。
		for len(a.stack) > common+1 {
			top := a.stack[len(a.stack)-1]
			a.stack = a.stack[:len(a.stack)-1]
			if top.isArray {
				out.WriteByte(']')
			} else {
				out.WriteByte('}')
			}
		}

		// 逐层打开缺失的嵌套对象/数组容器。
		for k := common; k < len(parentSegs); k++ {
			seg := parentSegs[k]
			childIsArray := segs[k+1].isIndex
			parent := &a.stack[len(a.stack)-1]
			if parent.hasItem {
				out.WriteByte(',')
			}
			if parent.isArray {
				for parent.nextIndex < seg.index {
					out.WriteString("null,")
					parent.nextIndex++
				}
				parent.nextIndex = seg.index + 1
			} else {
				writeJSONKey(&out, seg.key)
				out.WriteByte(':')
			}
			parent.hasItem = true
			if childIsArray {
				out.WriteByte('[')
			} else {
				out.WriteByte('{')
			}
			a.stack = append(a.stack, partialJSONContainer{
				isArray: childIsArray,
				key:     seg.key,
				index:   seg.index,
			})
		}

		// 写出当前叶子字段或数组元素。
		parent := &a.stack[len(a.stack)-1]
		if parent.hasItem {
			out.WriteByte(',')
		}
		if parent.isArray {
			for parent.nextIndex < leaf.index {
				out.WriteString("null,")
				parent.nextIndex++
			}
			parent.nextIndex = leaf.index + 1
		} else {
			writeJSONKey(&out, leaf.key)
			out.WriteByte(':')
		}
		parent.hasItem = true
		a.emitted = true

		switch {
		case arg.StringValue != nil:
			out.WriteByte('"')
			writeJSONStringInner(&out, *arg.StringValue)
			if arg.willContinueSet && !arg.WillContinue {
				out.WriteByte('"')
			} else {
				a.inString = true
				a.stringPath = append([]partialPathSeg(nil), segs...)
			}
		case arg.NumberValue != nil:
			v := *arg.NumberValue
			if math.IsNaN(v) || math.IsInf(v, 0) {
				out.WriteString("null")
			} else if b, err := json.Marshal(v); err == nil {
				out.Write(b)
			} else {
				out.WriteString(strconv.FormatFloat(v, 'f', -1, 64))
			}
		case arg.BoolValue != nil:
			if *arg.BoolValue {
				out.WriteString("true")
			} else {
				out.WriteString("false")
			}
		default:
			out.WriteString("null")
		}
	}
	return out.String()
}

// Close 结束当前函数调用的参数拼装，补全开放字符串引号与容器括号。
// 若此前未收到任何参数（无参调用），返回 "{}" 以确保最终 arguments 为合法 JSON 对象。
func (a *PartialArgsAssembler) Close() string {
	if a == nil || a.ended {
		return ""
	}
	a.ended = true
	if !a.started {
		return "{}"
	}
	var out strings.Builder
	if a.inString {
		out.WriteByte('"')
		a.inString = false
		a.stringPath = nil
	}
	for i := len(a.stack) - 1; i >= 0; i-- {
		if a.stack[i].isArray {
			out.WriteByte(']')
		} else {
			out.WriteByte('}')
		}
	}
	a.stack = nil
	return out.String()
}

// AssemblePartialArgsJSON 将单帧 partialArgs 拼装为 JSON 文本；closeJSON 为 true 时立即闭合根对象。
func AssemblePartialArgsJSON(args []PartialArg, closeJSON bool) string {
	var asm PartialArgsAssembler
	s := asm.Feed(args)
	if closeJSON {
		s += asm.Close()
	}
	return s
}

func partialPathEqual(a, b []partialPathSeg) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeJSONKey(out *strings.Builder, key string) {
	b, _ := json.Marshal(key)
	out.Write(b)
}

func writeJSONStringInner(out *strings.Builder, text string) {
	b, _ := json.Marshal(text)
	if len(b) >= 2 {
		out.Write(b[1 : len(b)-1])
	}
}

// parsePartialArgPath 解析 Vertex partialArgs 使用的 JSONPath（支持 $.a.b、$.arr[0].k、$['a.b'] 等形式）。
func parsePartialArgPath(raw string) ([]partialPathSeg, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	i := 0
	if s[i] == '$' {
		i++
	}
	var segs []partialPathSeg
	for i < len(s) {
		switch s[i] {
		case '.':
			i++
			start := i
			for i < len(s) && s[i] != '.' && s[i] != '[' {
				i++
			}
			if i == start {
				return nil, false
			}
			segs = append(segs, partialPathSeg{key: s[start:i]})
		case '[':
			i++
			if i >= len(s) {
				return nil, false
			}
			if s[i] == '\'' || s[i] == '"' {
				quote := s[i]
				i++
				var keyBuf strings.Builder
				closed := false
				for i < len(s) {
					ch := s[i]
					if ch == '\\' && i+1 < len(s) {
						i++
						switch s[i] {
						case 'n':
							keyBuf.WriteByte('\n')
						case 'r':
							keyBuf.WriteByte('\r')
						case 't':
							keyBuf.WriteByte('\t')
						default:
							keyBuf.WriteByte(s[i])
						}
						i++
						continue
					}
					if ch == quote {
						i++
						closed = true
						break
					}
					keyBuf.WriteByte(ch)
					i++
				}
				if !closed || i >= len(s) || s[i] != ']' {
					return nil, false
				}
				i++
				segs = append(segs, partialPathSeg{key: keyBuf.String()})
			} else {
				start := i
				for i < len(s) && s[i] != ']' {
					i++
				}
				if i >= len(s) || i == start {
					return nil, false
				}
				idx, err := strconv.Atoi(strings.TrimSpace(s[start:i]))
				if err != nil || idx < 0 {
					return nil, false
				}
				i++
				segs = append(segs, partialPathSeg{isIndex: true, index: idx})
			}
		default:
			// 兼容省略前缀 "$." 的裸顶层字段名（例如 "content"）。
			if len(segs) > 0 {
				return nil, false
			}
			start := i
			for i < len(s) && s[i] != '.' && s[i] != '[' {
				i++
			}
			segs = append(segs, partialPathSeg{key: s[start:i]})
		}
	}
	return segs, len(segs) > 0
}
