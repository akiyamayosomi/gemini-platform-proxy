package transform

import (
	"strings"
	"unicode/utf8"
)

// 本文件实现合成工具参数（functionCall.args）的字符级流式 JSON 解码：
// 跨帧保留 JSON 语法状态与未完整的多字节/转义序列，在根对象 content 字符串闭合前逐步产出已完整解码的文本。

// fdMode 标记解码器当前的扫描位置。
type fdMode uint8

const (
	fdModeNormal  fdMode = iota // 结构位置：期待值 / 键 / 分隔符
	fdModeString                // 字符串内部
	fdModeLiteral               // true / false / null 字面量
	fdModeNumber                // 数字
)

// fdStrKind 标记当前字符串的用途。
type fdStrKind uint8

const (
	fdStrNone    fdStrKind = iota
	fdStrKey               // 对象键：只保留短前缀用于匹配 content
	fdStrContent           // 合成正文：逐字符产出
	fdStrValue             // 其余字符串值：跳过
)

// fdState 是一层容器的结构状态。
type fdState uint8

const (
	fdKeyOrEnd        fdState = iota // 对象：期待键或 '}'
	fdColon                          // 对象：键已读，期待 ':'
	fdObjectValue                    // 对象：冒号后期待值（不允许直接 '}'）
	fdArrayValueOrEnd                // 数组：期待值或 ']'
	fdCommaOrEnd                     // 容器：值已读，期待 ',' 或收括
)

// fdFrame 是一层嵌套容器的语法状态。
type fdFrame struct {
	open       byte // '{' 或 '['
	state      fdState
	afterComma bool
	key        string // 最近闭合的对象键（截断保存，用于匹配 content）
}

const (
	// fdMaxDepth 限制嵌套容器深度上限，超出时标记为 invalid。
	fdMaxDepth = 64
	// fdKeyMax 是对象键的保留长度：只需匹配 "content"，超长键截断保存。
	fdKeyMax = 32
)

// forcedContentDecoder 是合成工具 args 的流式 JSON 扫描器。
// 零值即可用；Feed 按帧（上游 chunk 内的 args 文本）调用。
type forcedContentDecoder struct {
	stack []fdFrame

	mode    fdMode
	strKind fdStrKind

	escape bool
	inHex  bool // 正在收集 \uXXXX 的四个十六进制位
	hex    rune // 已累积的数值
	hexLen int  // 已累积的十六进制位数
	high   rune // 待配对的 UTF-16 高位代理项（0 表示无）
	lit    []byte

	key     strings.Builder // 当前对象键（截断至 fdKeyMax）
	pending []byte          // 跨帧暂存的未完整 UTF-8 序列

	// content 是已解码出的正文（跨帧累积），可随时读取。
	content strings.Builder

	found    bool // 已进入根对象 content 字符串
	closed   bool // content 字符串已闭合
	complete bool // 根对象已闭合
	invalid  bool // 输入不符合单层 JSON 对象语法，转由整段提取逻辑处理
}

// Feed 追加一段 args 文本；输入不符合预期 JSON 结构时进入 invalid 态并返回 false。
func (d *forcedContentDecoder) Feed(text string) bool {
	if d.invalid {
		return !d.invalid
	}
	for i := 0; i < len(text); i++ {
		switch d.mode {
		case fdModeString:
			d.feedString(text[i])
		case fdModeLiteral:
			d.feedLiteral(text[i])
		case fdModeNumber:
			d.feedNumber(text[i])
		default:
			d.feedNormal(text[i])
		}
		if d.invalid {
			return false
		}
	}
	return true
}

// Content 返回已解码出的正文前缀（可能尚未闭合）。
func (d *forcedContentDecoder) Content() string { return d.content.String() }

// Reset 清空解码器状态，用于收到完整 JSON 快照帧时重新解析。
func (d *forcedContentDecoder) Reset() {
	*d = forcedContentDecoder{}
}

func (d *forcedContentDecoder) fail() { d.invalid = true }

// feedNormal 处理结构位置的字符。
func (d *forcedContentDecoder) feedNormal(ch byte) {
	switch ch {
	case ' ', '\t', '\n', '\r':
		return
	}
	if len(d.stack) == 0 {
		if d.complete {
			// 根对象闭合后仍有输入：帧边界错乱（非快照语境下的多余内容）。
			d.fail()
			return
		}
		if ch != '{' {
			// 根节点非 JSON 对象时标记为 invalid。
			d.fail()
			return
		}
		d.stack = append(d.stack, fdFrame{open: '{', state: fdKeyOrEnd})
		return
	}
	fr := &d.stack[len(d.stack)-1]
	switch fr.state {
	case fdKeyOrEnd:
		switch ch {
		case '"':
			fr.afterComma = false
			d.mode, d.strKind = fdModeString, fdStrKey
			d.key.Reset()
		case '}':
			d.popFrame(ch)
		default:
			d.fail()
		}
	case fdColon:
		if ch != ':' {
			d.fail()
			return
		}
		fr.state = fdObjectValue
	case fdObjectValue:
		d.startValue(ch, fr.key == forcedContentKey && len(d.stack) == 1)
	case fdArrayValueOrEnd:
		if ch == ']' {
			d.popFrame(ch)
			return
		}
		fr.afterComma = false
		d.startValue(ch, false)
	case fdCommaOrEnd:
		switch ch {
		case ',':
			fr.afterComma = true
			if fr.open == '{' {
				fr.state = fdKeyOrEnd
			} else {
				fr.state = fdArrayValueOrEnd
			}
		case '}', ']':
			d.popFrame(ch)
		default:
			d.fail()
		}
	}
}

// startValue 在结构位置开始解析一个值。isContent 标记该值位置是根对象的 content 键。
func (d *forcedContentDecoder) startValue(ch byte, isContent bool) {
	if isContent {
		if d.found || ch != '"' {
			// content 重复出现或非字符串时标记为 invalid。
			d.fail()
			return
		}
		d.found = true
		d.mode, d.strKind = fdModeString, fdStrContent
		return
	}
	switch {
	case ch == '"':
		d.mode, d.strKind = fdModeString, fdStrValue
	case ch == '{' || ch == '[':
		if len(d.stack) >= fdMaxDepth {
			d.fail()
			return
		}
		st := fdKeyOrEnd
		if ch == '[' {
			st = fdArrayValueOrEnd
		}
		d.stack = append(d.stack, fdFrame{open: ch, state: st})
	case ch == 't' || ch == 'f' || ch == 'n':
		d.mode = fdModeLiteral
		d.lit = append(d.lit[:0], ch)
	case ch == '-' || (ch >= '0' && ch <= '9'):
		d.mode = fdModeNumber
	default:
		d.fail()
	}
}

// feedString 处理字符串内部字符（含转义序列）。
func (d *forcedContentDecoder) feedString(ch byte) {
	if d.inHex {
		v := fdHexVal(ch)
		if v < 0 {
			d.fail()
			return
		}
		d.hex = d.hex<<4 | rune(v)
		d.hexLen++
		if d.hexLen == 4 {
			d.inHex = false
			d.emitCodeUnit(d.hex)
		}
		return
	}
	if d.escape {
		d.escape = false
		switch ch {
		case 'u':
			d.inHex, d.hex, d.hexLen = true, 0, 0
		case '"':
			d.emitByte('"')
		case '\\':
			d.emitByte('\\')
		case '/':
			d.emitByte('/')
		case 'b':
			d.emitByte('\b')
		case 'f':
			d.emitByte('\f')
		case 'n':
			d.emitByte('\n')
		case 'r':
			d.emitByte('\r')
		case 't':
			d.emitByte('\t')
		default:
			d.fail()
		}
		return
	}
	if ch < 0x20 {
		d.fail()
		return
	}
	switch ch {
	case '\\':
		d.escape = true
	case '"':
		if len(d.pending) > 0 || d.high != 0 {
			d.fail()
			return
		}
		switch d.strKind {
		case fdStrKey:
			fr := &d.stack[len(d.stack)-1]
			fr.key = d.key.String()
			fr.state = fdColon
		case fdStrContent:
			// 闭合时仍有未完成的 UTF-8 序列，说明上游在字节中间切帧且收尾非法。
			if len(d.pending) > 0 {
				d.fail()
				return
			}
			d.closed = true
			d.afterValue()
		case fdStrValue:
			d.afterValue()
		}
		d.mode, d.strKind = fdModeNormal, fdStrNone
	default:
		switch d.strKind {
		case fdStrKey, fdStrContent:
			d.emitByte(ch)
		}
	}
}

// feedLiteral 处理 true / false / null，按前缀增量校验。
func (d *forcedContentDecoder) feedLiteral(ch byte) {
	d.lit = append(d.lit, ch)
	word := string(d.lit)
	if !strings.HasPrefix("true", word) && !strings.HasPrefix("false", word) && !strings.HasPrefix("null", word) {
		d.fail()
		return
	}
	if word == "true" || word == "false" || word == "null" {
		d.mode = fdModeNormal
		d.afterValue()
	}
}

// feedNumber 跳过数字字符并在遇到分隔符时切回结构扫描。
func (d *forcedContentDecoder) feedNumber(ch byte) {
	switch {
	case ch >= '0' && ch <= '9', ch == '.', ch == 'e', ch == 'E', ch == '+', ch == '-':
		return
	default:
		d.mode = fdModeNormal
		d.afterValue()
		d.feedNormal(ch) // 数字结束，当前字符交回结构层
	}
}

// afterValue 在值（字面量/数字）结束后推进容器状态。
func (d *forcedContentDecoder) afterValue() {
	if len(d.stack) == 0 {
		d.complete = true
		return
	}
	d.stack[len(d.stack)-1].state = fdCommaOrEnd
}

// popFrame 收拢一层容器，并让外层进入"值已读"状态。
func (d *forcedContentDecoder) popFrame(ch byte) {
	fr := &d.stack[len(d.stack)-1]
	if fr.afterComma || (ch == '}' && fr.open != '{') || (ch == ']' && fr.open != '[') {
		d.fail()
		return
	}

	d.stack = d.stack[:len(d.stack)-1]
	if len(d.stack) == 0 {
		d.complete = true
		return
	}
	d.stack[len(d.stack)-1].state = fdCommaOrEnd
}

// emitCodeUnit 处理 \uXXXX 解出的单个 UTF-16 码元：代理项需配对后才产出。
func (d *forcedContentDecoder) emitCodeUnit(r rune) {
	if d.strKind != fdStrContent && d.strKind != fdStrKey {
		return
	}
	if len(d.pending) > 0 {
		d.fail()
		return
	}
	switch {
	case r >= 0xD800 && r <= 0xDBFF: // 高位代理项：等低位配对
		if d.high != 0 {
			d.fail() // 连续两个高位代理项：非法序列
			return
		}
		d.high = r
	case r >= 0xDC00 && r <= 0xDFFF: // 低位代理项
		if d.high == 0 {
			d.fail() // 孤立低位代理项
			return
		}
		d.writeDecodedRune(((d.high-0xD800)<<10 | (r - 0xDC00)) + 0x10000)
		d.high = 0
	default:
		if d.high != 0 {
			d.fail() // 高位代理项未获配对
			return
		}
		d.writeDecodedRune(r)
	}
}

// emitByte 产出 content 字符串内的一个原始字节。
// 多字节 UTF-8 序列可能被上游在字节中间切帧，凑齐完整序列才写入正文。
func (d *forcedContentDecoder) emitByte(b byte) {
	if d.strKind != fdStrContent && d.strKind != fdStrKey {
		return
	}
	if d.high != 0 {
		d.fail()
		return
	}
	d.pending = append(d.pending, b)
	if !utf8.FullRune(d.pending) {
		return
	}
	r, size := utf8.DecodeRune(d.pending)
	if r == utf8.RuneError && size <= 1 {
		d.fail() // 非法 UTF-8 编码
		return
	}
	d.writeDecodedRune(r)
	d.pending = d.pending[:0]
}

func (d *forcedContentDecoder) writeDecodedRune(r rune) {
	if d.strKind == fdStrKey {
		if d.key.Len() < fdKeyMax {
			d.key.WriteRune(r)
		}
		return
	}
	d.content.WriteRune(r)
}

// fdHexVal 解析单个十六进制字符，非法返回 -1。
func fdHexVal(ch byte) int {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0')
	case ch >= 'a' && ch <= 'f':
		return int(ch-'a') + 10
	case ch >= 'A' && ch <= 'F':
		return int(ch-'A') + 10
	default:
		return -1
	}
}
