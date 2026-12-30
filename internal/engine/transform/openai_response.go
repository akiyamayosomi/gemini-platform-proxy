package transform

import (
	"encoding/json"
	"fmt"
	"mime"
	"strings"
	"sync/atomic"
	"time"
)

// 本文件实现 Gemini 原生响应与流式分片到 OpenAI Chat Completions 协议格式的转换。

// OpenAIStreamDone 是 OpenAI SSE 流的结束帧标记。
const OpenAIStreamDone = "data: [DONE]\n\n"

// OpenAIHeartbeat 是 SSE 心跳注释帧。OpenAI 客户端忽略以 ":" 开头的行，
// 故不会被误解析为内容；其作用是穿透 Nginx/new-api 等下游的 proxy_read_timeout。
const OpenAIHeartbeat = ": ping\n\n"

// OpenAIObjectComplete / OpenAIObjectChunk 是响应 object 字段取值。
const (
	OpenAIObjectComplete = "chat.completion"
	OpenAIObjectChunk    = "chat.completion.chunk"
)

// OpenAIFinishReason 将 Gemini 的 finishReason 映射为 OpenAI 的 finish_reason；未匹配时返回空串。
func OpenAIFinishReason(fr string) string {
	switch strings.ToUpper(strings.TrimSpace(fr)) {
	case "STOP":
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "PROHIBITED_CONTENT", "RECITATION", "SPII", "BLOCKLIST", "IMAGE_SAFETY":
		return "content_filter"
	case "MALFORMED_FUNCTION_CALL":
		return "tool_calls"
	default:
		return ""
	}
}

// geminiTextAndThought 从候选内容中拆分正文与思考文本。
// 返回 (content, reasoning)；两者可能同时非空。
func geminiTextAndThought(c *Candidate) (content, reasoning string) {
	if c == nil || c.Content == nil {
		return "", ""
	}
	var cSB, rSB strings.Builder
	for _, p := range c.Content.Parts {
		if p.Text == "" {
			continue
		}
		if p.Thought {
			rSB.WriteString(p.Text)
		} else {
			cSB.WriteString(p.Text)
		}
	}
	return cSB.String(), rSB.String()
}

// OpenAIToolCallRegistry 维护一次请求内"函数名 → 稳定 ID / index"的映射，
// 并跟踪跨帧 Vertex partialArgs 流式工具调用的增量 JSON 拼装状态。
type OpenAIToolCallRegistry struct {
	ids           map[string]string
	index         map[string]int
	lastNative    map[string]string
	closedStreams map[string]int
	seq           int
	active        *openAIActiveToolStream
}

type openAIActiveToolStream struct {
	name     string
	nativeID string
	id       string
	index    int
	asm      PartialArgsAssembler
}

// NewOpenAIToolCallRegistry 构造空的映射表，供单次请求持有、跨帧复用。
func NewOpenAIToolCallRegistry() *OpenAIToolCallRegistry {
	return &OpenAIToolCallRegistry{
		ids:           map[string]string{},
		index:         map[string]int{},
		lastNative:    map[string]string{},
		closedStreams: map[string]int{},
	}
}

// Resolve 为工具调用分配并复用跨帧稳定的 ID 与 tool_calls 下标；携带原生调用 ID 时按原生 ID 区分同名并发调用。
func (r *OpenAIToolCallRegistry) Resolve(name string) (id string, index int) {
	base, encoded, native := strings.Cut(name, "\x00")
	if native {
		metadata, err := decodeNativeToolID(encoded)
		if err == nil && metadata.ID != "" {
			name = base + "\x00" + metadata.ID
			r.lastNative[base] = name
			id = encoded
		}
	} else if previous := r.lastNative[name]; previous != "" {
		name = previous
	}
	if id, ok := r.ids[name]; ok {
		return id, r.index[name]
	}
	r.seq++
	if id == "" {
		id = fmt.Sprintf("call_%08x", r.seq)
	}
	r.ids[name] = id
	r.index[name] = len(r.index)
	return id, r.index[name]
}

// geminiToolCalls 把候选中的 FunctionCall parts 转为 OpenAI tool_calls。
// resolve 提供同一逻辑调用跨帧稳定的 ID 与 index（见 OpenAIToolCallRegistry）。
func geminiToolCalls(c *Candidate, resolve func(name string) (string, int)) []OpenAIToolCall {
	if c == nil || c.Content == nil {
		return nil
	}
	var out []OpenAIToolCall
	for _, p := range c.Content.Parts {
		if p.FunctionCall == nil || p.FunctionCall.Name == "" {
			continue
		}
		args := serializeFunctionCallArgs(p.FunctionCall, true)
		id, index := resolveToolCallIdentity(p, resolve)
		idx := index
		out = append(out, OpenAIToolCall{
			ID:           id,
			Index:        &idx,
			Type:         "function",
			ExtraContent: newGoogleThoughtSignatureExtra(p.ThoughtSignature),
			Function: OpenAIFunctionCall{
				Name:      p.FunctionCall.Name,
				Arguments: args,
			},
		})
	}
	return out
}

func resolveToolCallIdentity(p Part, resolve func(name string) (string, int)) (string, int) {
	key := p.FunctionCall.Name
	if p.FunctionCall.ID != "" || p.ThoughtSignature != "" {
		nativeID := p.FunctionCall.ID
		if nativeID == "" {
			nativeID, _ = resolve(key)
		}
		key += "\x00" + encodeNativeToolID(nativeID, p.ThoughtSignature)
	}
	return resolve(key)
}

func serializeFunctionCallArgs(fc *FunctionCall, closePartial bool) string {
	if fc == nil {
		return "{}"
	}
	if fc.Args != nil {
		if fragment, ok := fc.Args.(string); ok {
			return fragment
		}
		if b, err := json.Marshal(fc.Args); err == nil {
			return string(b)
		}
	}
	if len(fc.PartialArgs) > 0 {
		closeJSON := closePartial && (fc.WillContinue == nil || !*fc.WillContinue)
		return AssemblePartialArgsJSON(fc.PartialArgs, closeJSON)
	}
	if fc.WillContinue != nil && *fc.WillContinue {
		return ""
	}
	return "{}"
}

func appendToolCallDelta(out *[]OpenAIToolCall, idx int, delta string) {
	if delta == "" {
		return
	}
	if n := len(*out); n > 0 {
		last := &(*out)[n-1]
		if last.Index != nil && *last.Index == idx {
			last.Function.Arguments += delta
			return
		}
	}
	i := idx
	*out = append(*out, OpenAIToolCall{
		Index:    &i,
		Function: OpenAIFunctionCall{Arguments: delta},
	})
}

func (r *OpenAIToolCallRegistry) closeActiveToolStream(out *[]OpenAIToolCall) {
	if r == nil || r.active == nil {
		return
	}
	act := r.active
	r.active = nil
	if act.nativeID == "" && act.name != "" {
		if r.closedStreams == nil {
			r.closedStreams = map[string]int{}
		}
		r.closedStreams[act.name]++
	}
	tail := act.asm.Close()
	appendToolCallDelta(out, act.index, tail)
}

func isContinuationOfActiveTool(active *openAIActiveToolStream, fc *FunctionCall) bool {
	if active == nil || fc == nil {
		return false
	}
	if fc.Name == "" {
		return fc.ID == "" || active.nativeID == "" || fc.ID == active.nativeID
	}
	if fc.Name != active.name {
		return false
	}
	if fc.ID != "" && active.nativeID != "" && fc.ID != active.nativeID {
		return false
	}
	return len(fc.PartialArgs) > 0 || fc.WillContinue != nil || fc.Args != nil
}

func marshalArgsSnapshot(args any) (string, bool) {
	if args == nil {
		return "", false
	}
	switch v := args.(type) {
	case string:
		return v, isCompleteJSONObject(v)
	case map[string]any:
		if len(v) == 0 {
			return "", false
		}
		b, err := json.Marshal(v)
		if err != nil {
			return "", false
		}
		return string(b), true
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", false
		}
		return string(b), true
	}
}

func (r *OpenAIToolCallRegistry) extractStreamToolCalls(c *Candidate) []OpenAIToolCall {
	if c == nil {
		return nil
	}
	var out []OpenAIToolCall
	if c.Content != nil {
		for _, p := range c.Content.Parts {
			fc := p.FunctionCall
			if fc == nil {
				continue
			}
			// 纯结束空标记（如 Vertex 尾帧 {"functionCall":{}} 或 {"functionCall":{"willContinue":false}}）。
			if fc.Name == "" && fc.Args == nil && len(fc.PartialArgs) == 0 {
				if r.active != nil && (fc.WillContinue == nil || !*fc.WillContinue) {
					r.closeActiveToolStream(&out)
				}
				continue
			}

			if isContinuationOfActiveTool(r.active, fc) {
				act := r.active
				if act.nativeID == "" && fc.ID != "" {
					act.nativeID = fc.ID
				}
				delta := act.asm.Feed(fc.PartialArgs)
				if fc.Args != nil && !act.asm.HasEmitted() {
					if snap, complete := marshalArgsSnapshot(fc.Args); snap != "" {
						delta += snap
						if complete {
							act.asm.MarkEnded()
						}
					}
				}
				idx := act.index
				if fc.WillContinue != nil && !*fc.WillContinue {
					delta += act.asm.Close()
					if act.nativeID == "" && act.name != "" {
						if r.closedStreams == nil {
							r.closedStreams = map[string]int{}
						}
						r.closedStreams[act.name]++
					}
					r.active = nil
				}
				appendToolCallDelta(&out, idx, delta)
				continue
			}

			if fc.Name == "" {
				continue
			}

			// 开启新工具调用前先闭合上一个未收尾的流式调用。
			r.closeActiveToolStream(&out)

			isStreamed := len(fc.PartialArgs) > 0 || fc.WillContinue != nil
			id, index := r.resolveNewCallIdentity(p, isStreamed)
			if isStreamed {
				st := &openAIActiveToolStream{
					name:     fc.Name,
					nativeID: fc.ID,
					id:       id,
					index:    index,
				}
				delta := st.asm.Feed(fc.PartialArgs)
				if fc.Args != nil && !st.asm.HasEmitted() {
					if snap, complete := marshalArgsSnapshot(fc.Args); snap != "" {
						delta += snap
						if complete {
							st.asm.MarkEnded()
						}
					}
				}
				if fc.WillContinue != nil && !*fc.WillContinue {
					delta += st.asm.Close()
					if st.nativeID == "" && st.name != "" {
						if r.closedStreams == nil {
							r.closedStreams = map[string]int{}
						}
						r.closedStreams[st.name]++
					}
				} else {
					r.active = st
				}
				idx := index
				out = append(out, OpenAIToolCall{
					ID:           id,
					Index:        &idx,
					Type:         "function",
					ExtraContent: newGoogleThoughtSignatureExtra(p.ThoughtSignature),
					Function: OpenAIFunctionCall{
						Name:      fc.Name,
						Arguments: delta,
					},
				})
				continue
			}

			// 传统非 partialArgs 完整或字符串分片调用，保持既有行为不变。
			args := serializeFunctionCallArgs(fc, true)
			idx := index
			out = append(out, OpenAIToolCall{
				ID:           id,
				Index:        &idx,
				Type:         "function",
				ExtraContent: newGoogleThoughtSignatureExtra(p.ThoughtSignature),
				Function: OpenAIFunctionCall{
					Name:      fc.Name,
					Arguments: args,
				},
			})
		}
	}

	// 终帧到达时自动闭合仍处于开放状态的流式参数调用。
	if isTerminalFinish(c.FinishReason) && r.active != nil {
		r.closeActiveToolStream(&out)
	}
	return out
}

func (r *OpenAIToolCallRegistry) resolveNewCallIdentity(p Part, isStreamed bool) (string, int) {
	if isStreamed && p.FunctionCall != nil && p.FunctionCall.ID == "" {
		if n := r.closedStreams[p.FunctionCall.Name]; n > 0 {
			key := fmt.Sprintf("%s\x01#%d", p.FunctionCall.Name, n)
			if p.ThoughtSignature != "" {
				nativeID, _ := r.Resolve(key)
				key += "\x00" + encodeNativeToolID(nativeID, p.ThoughtSignature)
			}
			return r.Resolve(key)
		}
	}
	return resolveToolCallIdentity(p, r.Resolve)
}

func geminiMessageThoughtSignature(c *Candidate) string {
	if c == nil || c.Content == nil {
		return ""
	}
	sig := ""
	for _, p := range c.Content.Parts {
		if p.FunctionCall != nil && (p.FunctionCall.Name != "" || len(p.FunctionCall.PartialArgs) > 0 || p.FunctionCall.WillContinue != nil) {
			return ""
		}
		if p.ThoughtSignature != "" {
			sig = p.ThoughtSignature
		}
	}
	return sig
}

// AddOpenAIChatImages 将 Gemini 响应中的内联图像转换为 Markdown data URL 追加到消息文本中。
func AddOpenAIChatImages(out *OpenAIChatResponse, resp *GeminiResponse) bool {
	if resp == nil {
		return false
	}
	found := false
	for i := range out.Choices {
		choice := &out.Choices[i]
		if choice.Message == nil || choice.Index >= len(resp.Candidates) {
			continue
		}
		candidate := resp.Candidates[choice.Index]
		if candidate == nil || candidate.Content == nil {
			continue
		}
		var content strings.Builder
		text, _ := choice.Message.Content.(string)
		content.WriteString(text)
		for _, part := range candidate.Content.Parts {
			image := part.InlineData
			if part.Thought || image == nil || image.Data == "" {
				continue
			}
			mediaType, _, err := mime.ParseMediaType(image.MimeType)
			if err != nil || !strings.HasPrefix(mediaType, "image/") {
				continue
			}
			if content.Len() > 0 {
				content.WriteString("\n\n")
			}
			content.WriteString("![生成图片](data:")
			content.WriteString(mediaType)
			content.WriteString(";base64,")
			content.WriteString(image.Data)
			content.WriteByte(')')
			found = true
		}
		choice.Message.Content = content.String()
	}
	return found
}

// OpenAICompleteResponse 把完整 Gemini 响应转为 OpenAI 非流式响应。
//
// usage 由调用方传入（prompt/completion 均为本地估算值或上游精确值），
// 因为 token 计数在 api 层统一折算，转换层不重复计算。
func OpenAICompleteResponse(resp *GeminiResponse, model, id string, created int64,
	promptTok, completionTok int) *OpenAIChatResponse {

	out := &OpenAIChatResponse{
		ID:      id,
		Object:  OpenAIObjectComplete,
		Created: created,
		Model:   model,
		Usage:   &OpenAIUsage{PromptTokens: promptTok, CompletionTokens: completionTok, TotalTokens: promptTok + completionTok},
	}
	if resp == nil || len(resp.Candidates) == 0 {
		// 空响应（典型是安全拦截）：补一个空 choice，让客户端能读到 finish_reason
		// 而不是解析失败。finish_reason 取 content_filter 以表达"被拦"。
		fr := "content_filter"
		out.Choices = []OpenAIChoice{{Index: 0, Message: &OpenAIMessage{Role: "assistant", Content: ""}, FinishReason: &fr}}
		return out
	}

	registry := NewOpenAIToolCallRegistry()

	for i, c := range resp.Candidates {
		if c == nil {
			continue
		}
		content, reasoning := geminiTextAndThought(c)
		msg := &OpenAIMessage{Role: "assistant"}
		if reasoning != "" {
			msg.ReasoningContent = reasoning
		}
		msg.Content = content
		if calls := geminiToolCalls(c, registry.Resolve); len(calls) > 0 {
			msg.ToolCalls = calls
			// 有工具调用时 OpenAI 规范 content 可为 null；此处保留空串更兼容各类客户端。
			if content == "" && reasoning == "" {
				msg.Content = ""
			}
		} else if sig := geminiMessageThoughtSignature(c); sig != "" {
			msg.ExtraContent = newGoogleThoughtSignatureExtra(sig)
		}
		// 非流式响应要求 finish_reason 非空：空 finishReason 映射为 length，其余未识别的非空终帧映射为 stop。
		fr := OpenAIFinishReason(c.FinishReason)
		if fr == "" {
			if strings.TrimSpace(c.FinishReason) == "" {
				fr = "length"
			} else {
				fr = "stop"
			}
		}
		out.Choices = append(out.Choices, OpenAIChoice{
			Index:        i,
			Message:      msg,
			FinishReason: &fr,
		})
	}
	if len(out.Choices) == 0 {
		fr := "stop"
		out.Choices = []OpenAIChoice{{Index: 0, Message: &OpenAIMessage{Role: "assistant", Content: ""}, FinishReason: &fr}}
	}
	return out
}

// StreamChunk 使用注册表维护跨帧工具 ID/index 与 Vertex partialArgs 流式参数拼装，
// 将单条 Gemini 流帧转换为 OpenAI 流式 chunk。
func (r *OpenAIToolCallRegistry) StreamChunk(chunk *GeminiChunk, model, id string, created int64, first bool) *OpenAIChatResponse {
	if r == nil {
		r = NewOpenAIToolCallRegistry()
	}
	return openAIStreamChunkWithExtractor(chunk, model, id, created, first, r.extractStreamToolCalls)
}

// OpenAIStreamChunk 把 Gemini 流帧转为 OpenAI 流式 chunk。
//
// first 标记是否为流的第一帧（首帧需携带 role: assistant，OpenAI 客户端依赖此字段
// 建立消息归属）。finish 为 nil 表示流未结束（中间帧的 finish_reason 为 null）。
// resolve 提供同一逻辑工具调用跨帧稳定的 ID 与 index（见 OpenAIToolCallRegistry）。
//
// 返回 nil 表示本帧无实质内容可交付（如纯元数据帧），调用方应跳过。
func OpenAIStreamChunk(chunk *GeminiChunk, model, id string, created int64,
	first bool, resolve func(name string) (string, int)) *OpenAIChatResponse {
	return openAIStreamChunkWithExtractor(chunk, model, id, created, first, func(c *Candidate) []OpenAIToolCall {
		return geminiToolCalls(c, resolve)
	})
}

func openAIStreamChunkWithExtractor(chunk *GeminiChunk, model, id string, created int64,
	first bool, extractCalls func(*Candidate) []OpenAIToolCall) *OpenAIChatResponse {

	if chunk == nil {
		return nil
	}

	delta := &OpenAIDelta{}
	if first {
		delta.Role = "assistant"
	}

	var finish *string
	hasContent := false

	if len(chunk.Candidates) > 0 {
		c := chunk.Candidates[0]
		if c != nil {
			content, reasoning := geminiTextAndThought(c)
			if reasoning != "" {
				delta.ReasoningContent = reasoning
				hasContent = true
			}
			if content != "" {
				delta.Content = content
				hasContent = true
			}
			if calls := extractCalls(c); len(calls) > 0 {
				delta.ToolCalls = calls
				hasContent = true
			} else if sig := geminiMessageThoughtSignature(c); sig != "" {
				delta.ExtraContent = newGoogleThoughtSignatureExtra(sig)
				hasContent = true
			}
			if fr := OpenAIFinishReason(c.FinishReason); fr != "" {
				finish = &fr
				hasContent = true
			}
		}
	}

	if !hasContent && !first {
		return nil
	}

	return &OpenAIChatResponse{
		ID:      id,
		Object:  OpenAIObjectChunk,
		Created: created,
		Model:   model,
		Choices: []OpenAIChoice{{
			Index:        0,
			Delta:        delta,
			FinishReason: finish, // 中间帧为 nil → JSON 序列化为 null
		}},
	}
}

// OpenAIUsageChunk 构造携带 usage 的收尾帧（stream_options.include_usage 场景）。
// 该帧不带 choices 内容，仅有 usage。
func OpenAIUsageChunk(model, id string, created int64, promptTok, completionTok int) *OpenAIChatResponse {
	return &OpenAIChatResponse{
		ID:      id,
		Object:  OpenAIObjectChunk,
		Created: created,
		Model:   model,
		Choices: []OpenAIChoice{},
		Usage: &OpenAIUsage{
			PromptTokens:     promptTok,
			CompletionTokens: completionTok,
			TotalTokens:      promptTok + completionTok,
		},
	}
}

// OpenAIErrorKind 是错误语义分类，供 api 层决定 HTTP 状态码与 OpenAI type。
//
// 拆分原因：错误码映射需要同时依赖 transform 与 vertex 两个包，而 vertex 已依赖
// transform（client.go），放在 transform 会成环，故在此只产出分类，由 api 层落地。
type OpenAIErrorKind string

const (
	OpenAIErrKindInvalid    OpenAIErrorKind = "invalid"
	OpenAIErrKindAuth       OpenAIErrorKind = "auth"
	OpenAIErrKindNotFound   OpenAIErrorKind = "notfound"
	OpenAIErrKindPermission OpenAIErrorKind = "permission"
	OpenAIErrKindRateLimit  OpenAIErrorKind = "ratelimit"
	OpenAIErrKindServer     OpenAIErrorKind = "server"
)

// OpenAIErrorOf 按错误语义返回 (分类, 展示文案)。
// 判定顺序与 vertex.FriendlyErrorMessage 一致，保证同一错误在两种协议下口径相同。
func OpenAIErrorOf(code int, kind, message, friendly, _ string) (OpenAIErrorKind, string) {
	msg := friendly
	if message != "" {
		msg += " | Raw: " + message
	}
	switch {
	case code == 401 || (kind == "auth" && (code == 0 || code == 401)):
		return OpenAIErrKindAuth, msg
	case kind == "invalid" || kind == "payload_too_large" || code == 400 || code == 413:
		return OpenAIErrKindInvalid, msg
	case kind == "notfound" || code == 404:
		return OpenAIErrKindNotFound, msg
	case kind == "permission" || code == 403:
		return OpenAIErrKindPermission, msg
	case kind == "ratelimit" || code == 429:
		return OpenAIErrKindRateLimit, msg
	default:
		return OpenAIErrKindServer, msg
	}
}

// openaiIDSeq 是响应 id 的原子序号后缀。
//
// 不能只用 UnixNano 做唯一源：同一纳秒内并发/连续两次生成会撞号，
// 而 OpenAI 客户端（与部分中继网关）以 id 区分请求，重复会串号。
var openaiIDSeq atomic.Uint64 //nolint:gochecknoglobals

// NewOpenAIRequestID 生成 OpenAI 风格的响应 id（chatcmpl- 前缀）。
// 复用 api 层的 reqID24 会导致 import 环（api 依赖 transform），故在此独立生成。
func NewOpenAIRequestID() string {
	return fmt.Sprintf("chatcmpl-%016x%04x", uint64(time.Now().UnixNano()), openaiIDSeq.Add(1))
}
