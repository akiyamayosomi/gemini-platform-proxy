package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

// RequestIDKey 是 context 中存储 reqID 的键类型。
type RequestIDKey struct{}

// NodePool 是引擎对出口节点池的最小消费契约（生产实现 *exitpool.Manager）。
// 仅用于把节点 URI 映射为展示名称；未注入时归一为 nopNodePool。
type NodePool interface {
	NodeName(rawURI string) string
}

// nopNodePool 是节点池未注入时的防御性空实现。
type nopNodePool struct{}

func (nopNodePool) NodeName(string) string { return "" }

// RequestIDFromContext 取请求上下文里的 request-id（无则空串）。
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(RequestIDKey{}).(string); ok {
		return v
	}
	return ""
}

type VertexAIClient struct {
	expressAccountMu                    sync.Mutex
	expressLastAccount                  string
	expressSeqCursor                    atomic.Uint64
	expressRaceDirect, expressRaceProxy ExpressRaceOpener
	expressRaceSleep                    func(context.Context, time.Duration) error // Test clock; nil uses cancellation-aware sleep.
	net                                 *transport.NetworkClient
	cfg                                 config.ConfigProvider
	// nodes 是出口节点名称解析端口；零值时由方法内防御归一为 nopNodePool。
	nodes NodePool
}

// NewVertexAIClient 装配 Vertex Express 客户端；nodePool 为 nil 时归一为 nopNodePool。
func NewVertexAIClient(cfg config.ConfigProvider, net *transport.NetworkClient, nodePool NodePool) *VertexAIClient {
	if nodePool == nil {
		nodePool = nopNodePool{}
	}
	return &VertexAIClient{
		net:   net,
		cfg:   cfg,
		nodes: nodePool,
	}
}

func (c *VertexAIClient) Net() *transport.NetworkClient { return c.net }

// nodePool 返回节点名称解析端口；零值客户端防御归一为 nopNodePool。
func (c *VertexAIClient) nodePool() NodePool {
	if c.nodes == nil {
		return nopNodePool{}
	}
	return c.nodes
}

type ParseResultTyped struct {
	Candidates     []*transform.Candidate
	PromptFeedback *transform.PromptFeedback
	UsageMetadata  *transform.UsageMetadata
	ModelVersion   string
	ResponseID     string
	CreateTime     string
	HasError       bool
	ErrorMessage   string
}

func (c *VertexAIClient) buildCompleteResponseTyped(r *ParseResultTyped) (*transform.GeminiResponse, error) {
	if r.HasError {
		return nil, NewInternalError("upstream parse error: "+r.ErrorMessage, nil)
	}
	resp := &transform.GeminiResponse{
		Candidates:     r.Candidates,
		PromptFeedback: r.PromptFeedback,
		UsageMetadata:  r.UsageMetadata,
		ModelVersion:   r.ModelVersion,
		ResponseID:     r.ResponseID,
		CreateTime:     r.CreateTime,
	}
	if len(resp.Candidates) == 0 && resp.PromptFeedback == nil {
		return nil, NewEmptyResponseError("Upstream returned empty response (no content)", nil)
	}
	return resp, nil
}

func collectChunksToParseResultTyped(chunks []*transform.GeminiChunk) *ParseResultTyped {
	s := &ParseResultTyped{}
	candsMap := map[int]*transform.Candidate{}

	for _, chunk := range chunks {
		if chunk == nil {
			continue
		}
		for _, cand := range chunk.Candidates {
			if cand == nil {
				continue
			}
			idx := cand.Index
			existing, ok := candsMap[idx]
			if !ok {
				cCopy := *cand
				if cCopy.Content == nil {
					cCopy.Content = &transform.Content{Role: "model"}
				}
				candsMap[idx] = &cCopy
			} else {
				overlayCandidateTyped(existing, cand)
				if cand.Content != nil && len(cand.Content.Parts) > 0 {
					if existing.Content == nil {
						existing.Content = &transform.Content{Role: "model"}
					}
					existing.Content.Parts = append(existing.Content.Parts, cand.Content.Parts...)
				}
			}
		}
		if chunk.PromptFeedback != nil && s.PromptFeedback == nil {
			s.PromptFeedback = chunk.PromptFeedback
		}
		if chunk.UsageMetadata != nil {
			s.UsageMetadata = chunk.UsageMetadata
		}
		if chunk.ModelVersion != "" {
			s.ModelVersion = chunk.ModelVersion
		}
		if chunk.ResponseID != "" {
			s.ResponseID = chunk.ResponseID
		}
		if chunk.CreateTime != "" {
			s.CreateTime = chunk.CreateTime
		}
	}

	var idxs []int
	for idx := range candsMap {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)

	for _, idx := range idxs {
		c := candsMap[idx]
		if c.Content != nil && len(c.Content.Parts) > 0 {
			c.Content.Parts = mergeFunctionCallPartsTyped(mergeStreamPartsTyped(c.Content.Parts))
		}
		s.Candidates = append(s.Candidates, c)
	}
	return s
}

// fcSlot 是同一次工具调用的跨帧累积槽。
type fcSlot struct {
	name             string
	id               string
	thoughtSignature string
	buf              string // args 原文累积（快照覆盖 / 分片追加，同 forcedArgsAccumulator 判别）
	native           bool
	partialAsm       *transform.PartialArgsAssembler
	out              int // 本槽在输出切片中的落点（开槽时占位，flush 原地覆写，保住原始位置）
}

// mergeFunctionCallPartsTyped 将同一候选内分片下发的普通工具调用归并为单个 FunctionCall 分片：
// 完整 JSON 对象按快照覆盖，未闭合字符串与 partialArgs 分片按序追加，并在原位置写出归并后的新实例。
func mergeFunctionCallPartsTyped(parts []transform.Part) []transform.Part {
	var cur *fcSlot
	merged := make([]transform.Part, 0, len(parts))

	// newSlot 在 merged 中先占位再累积：同一调用的分片可与正文交错，flush 必须
	// 原地覆写占位 part，否则归并产物会被追加到末尾、打乱 part 顺序。
	newSlot := func(name, id, sig, buf string, native bool, partialAsm *transform.PartialArgsAssembler) {
		cur = &fcSlot{name: name, id: id, thoughtSignature: sig, buf: buf, native: native, partialAsm: partialAsm, out: len(merged)}
		merged = append(merged, transform.Part{})
	}
	flushWith := func(args any, native bool) {
		if cur == nil {
			return
		}
		merged[cur.out] = transform.Part{
			ThoughtSignature: cur.thoughtSignature,
			FunctionCall:     &transform.FunctionCall{Name: cur.name, ID: cur.id, Args: args, NativeTransport: native}, //nolint:exhaustruct
		}
		cur = nil
	}
	flush := func() {
		if cur == nil {
			return
		}
		if cur.partialAsm != nil && !cur.partialAsm.Ended() {
			cur.buf += cur.partialAsm.Close()
		}
		if obj, err := parseJSONObjectTyped(cur.buf); err == nil {
			flushWith(obj, cur.native)
		} else {
			flushWith(cur.buf, cur.native) // 拼接后仍非完整 JSON（上游中途截断）：保留原文，不伪造 {}
		}
	}

	for _, p := range parts {
		if p.FunctionCall == nil {
			merged = append(merged, p)
			continue
		}
		fc := p.FunctionCall

		// 处理 Vertex REST 流式工具参数（partialArgs / willContinue）及其续帧与结束空标记。
		isPartialFrame := len(fc.PartialArgs) > 0 || fc.WillContinue != nil
		isPartialContinuation := cur != nil && cur.partialAsm != nil &&
			(fc.Name == "" || fc.Name == cur.name) &&
			(fc.ID == "" || cur.id == "" || fc.ID == cur.id)
		if isPartialFrame || isPartialContinuation {
			// 纯结束空标记：闭合当前 partialArgs 槽。
			if fc.Name == "" && fc.Args == nil && len(fc.PartialArgs) == 0 {
				if cur != nil && cur.partialAsm != nil && (fc.WillContinue == nil || !*fc.WillContinue) {
					flush()
				}
				continue
			}
			if !isPartialContinuation {
				flush()
				if fc.Name == "" {
					continue
				}
				newSlot(fc.Name, fc.ID, p.ThoughtSignature, "", true, &transform.PartialArgsAssembler{})
			} else {
				if cur.id == "" && fc.ID != "" {
					cur.id = fc.ID
				}
				if cur.thoughtSignature == "" && p.ThoughtSignature != "" {
					cur.thoughtSignature = p.ThoughtSignature
				}
			}
			cur.buf += cur.partialAsm.Feed(fc.PartialArgs)
			if fc.Args != nil && !cur.partialAsm.HasEmitted() {
				switch a := fc.Args.(type) {
				case map[string]any:
					if len(a) > 0 {
						cur.partialAsm.MarkEnded()
						flushWith(a, true)
						continue
					}
				case string:
					if a != "" {
						cur.buf += a
						if isCompleteJSONObjectText(cur.buf) {
							cur.partialAsm.MarkEnded()
						}
					}
				}
			}
			if fc.WillContinue != nil && !*fc.WillContinue {
				flush()
			}
			continue
		}

		switch a := fc.Args.(type) {
		case map[string]any:
			// 已解析的完整对象：同身份快照覆盖当前槽，否则独立成 part。
			if cur != nil && fc.Name == cur.name && fc.ID == cur.id {
				if cur.thoughtSignature == "" && p.ThoughtSignature != "" {
					cur.thoughtSignature = p.ThoughtSignature
				}
				flushWith(a, cur.native || fc.NativeTransport)
				continue
			}
			flush()
			merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: a, NativeTransport: fc.NativeTransport}}) //nolint:exhaustruct
		case nil:
			// 无 args：完整空调用。
			flush()
			merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: map[string]any{}, NativeTransport: fc.NativeTransport}}) //nolint:exhaustruct
		case string:
			if fc.NativeTransport {
				if cur != nil && !isCompleteJSONObjectText(cur.buf) &&
					(fc.Name == "" || fc.Name == cur.name) && (fc.ID == "" || fc.ID == cur.id) {
					cur.native = true
					cur.buf += a
					continue
				}
				if a == "" {
					if cur != nil && cur.native && (fc.Name == "" || fc.Name == cur.name) && (fc.ID == "" || fc.ID == cur.id) {
						continue
					}
					flush()
					merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: map[string]any{}, NativeTransport: true}}) //nolint:exhaustruct
					continue
				}
				if isCompleteJSONObjectText(a) {
					flush()
					args := any(a)
					if obj, err := parseJSONObjectTyped(a); err == nil {
						args = obj
					}
					merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: args, NativeTransport: true}}) //nolint:exhaustruct
					continue
				}
				flush()
				newSlot(fc.Name, fc.ID, p.ThoughtSignature, a, true, nil)
				continue
			}
			if isCompleteJSONObjectText(a) {
				// 字符串形式的完整快照：落为解析对象（与 map 分支产物形态一致）。
				if cur != nil && fc.Name == cur.name && fc.ID == cur.id {
					obj, _ := parseJSONObjectTyped(a)
					flushWith(obj, cur.native)
					continue
				}
				// 相邻重复快照（无开槽）：同身份视为同一调用重发，覆盖之。
				if n := len(merged); n > 0 {
					if prev := merged[n-1].FunctionCall; prev != nil && prev.Name == fc.Name && prev.ID == fc.ID {
						if obj, err := parseJSONObjectTyped(a); err == nil {
							prev.Args = obj
						} else {
							prev.Args = a
						}
						continue
					}
				}
				flush()
				args := any(a)
				if obj, err := parseJSONObjectTyped(a); err == nil {
					args = obj
				}
				merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: args}}) //nolint:exhaustruct
				continue
			}
			if a == "" {
				// 空字符串按无参数空对象处理。
				flush()
				merged = append(merged, transform.Part{ThoughtSignature: p.ThoughtSignature, FunctionCall: &transform.FunctionCall{Name: fc.Name, ID: fc.ID, Args: map[string]any{}}}) //nolint:exhaustruct
				continue
			}
			// 不完整分片：判槽。
			sameSlot := cur != nil
			if sameSlot && (fc.Name != "" || fc.ID != "") {
				switch {
				case fc.Name == cur.name && fc.ID == cur.id && !isCompleteJSONObjectText(cur.buf):
					// 同身份且未凑齐：同调用续帧（上游可能逐帧重复 name）。
				default:
					// 槽已凑齐完整 JSON（前一次调用已完成）或身份不同：新调用宣告。
					sameSlot = false
				}
			}
			if !sameSlot {
				flush()
				newSlot(fc.Name, fc.ID, p.ThoughtSignature, a, false, nil)
			} else {
				// 与 forcedArgsAccumulator 同判别：分片一律追加（完整快照已在上方分流）。
				cur.buf += a
			}
		default:
			// 其他形态（数组等）原样保留。
			flush()
			merged = append(merged, p)
		}
	}
	flush()
	return merged
}

// overlayCandidateTyped 将后续流式帧中的非空候选元数据覆盖到已聚合的候选对象上。
func overlayCandidateTyped(existing *transform.Candidate, next *transform.Candidate) {
	if next.FinishReason != "" {
		existing.FinishReason = next.FinishReason
	}
	if next.FinishMessage != nil {
		existing.FinishMessage = next.FinishMessage
	}
	if len(next.SafetyRatings) > 0 {
		existing.SafetyRatings = next.SafetyRatings
	}
	if next.CitationMetadata != nil {
		existing.CitationMetadata = next.CitationMetadata
	}
	if next.GroundingMetadata != nil {
		existing.GroundingMetadata = next.GroundingMetadata
	}
	if next.LogprobsResult != nil {
		existing.LogprobsResult = next.LogprobsResult
	}
	if next.TokenCount != 0 {
		existing.TokenCount = next.TokenCount
	}
	if next.AvgLogprobs != 0 {
		existing.AvgLogprobs = next.AvgLogprobs
	}
}

// parseJSONObjectTyped 把文本解析为 JSON 对象（仅对象形态），失败返回错误。
// 与 stream_scanner.go 的 parseJSONObject（[]byte、返回 nil）职责不同：本函数
// 需要区分"解析失败保留原文"与"解析成功空对象 {}"。
func parseJSONObjectTyped(s string) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// isCompleteJSONObjectText 判定文本能否独立解析为 JSON 对象，与 transform 包
// forcedArgsAccumulator 的同名判别（isCompleteJSONObject）语义一致，保证两条路径
// 对同一 args 形态的快照/分片裁决相同。
func isCompleteJSONObjectText(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || s[0] != '{' {
		return false
	}
	var obj map[string]any
	return json.Unmarshal([]byte(s), &obj) == nil
}

func mergeStreamPartsTyped(parts []transform.Part) []transform.Part {
	if len(parts) == 0 {
		return parts
	}
	merged := make([]transform.Part, 0, len(parts))
	var current *transform.Part

	for _, p := range parts {
		if p.Text == "" {
			merged = append(merged, p)
			current = nil
			continue
		}
		if current != nil && current.Thought == p.Thought && current.Text != "" {
			current.Text += p.Text
			if p.ThoughtSignature != "" && current.ThoughtSignature == "" {
				current.ThoughtSignature = p.ThoughtSignature
			}
		} else {
			pCopy := p
			merged = append(merged, pCopy)
			current = &merged[len(merged)-1]
		}
	}
	return merged
}

func asVertexError(err error) *VertexError {
	var ve *VertexError
	if errors.As(err, &ve) {
		return ve
	}
	return nil
}

// NormalizeError 将任意 error 统一归一化为 *VertexError。
//
// 1. 若 err 已是 *VertexError，直接返回避免双重包装；
// 2. 若包含 context.Canceled / context.DeadlineExceeded，包装为保留 cause 的 ContextError；
// 3. 若为 net.Error，包装为 502 NetworkError；
// 4. 其他未知错误包装为 500 InternalError。
func NormalizeError(err error) *VertexError {
	if err == nil {
		return nil
	}
	var ve *VertexError
	if errors.As(err, &ve) {
		return ve
	}

	if errors.Is(err, errNoExpressRaceAccounts) {
		return NewUnavailableError(err.Error(), err)
	}

	if errors.Is(err, express.ErrNoNodes) {
		return NewUnavailableError("当前无可用出口线路", err)
	}

	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return NewContextError(err)
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return NewNetworkError(err)
	}

	return NewInternalError(err.Error(), err)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck
	case <-t.C:
		return nil
	}
}

func mapToGeminiChunk(m map[string]any) *transform.GeminiChunk {
	if m == nil {
		return &transform.GeminiChunk{}
	}
	b, err := jsonx.Marshal(m)
	if err != nil {
		return &transform.GeminiChunk{}
	}
	var chunk transform.GeminiChunk
	if err := json.Unmarshal(b, &chunk); err != nil {
		return &transform.GeminiChunk{}
	}
	return &chunk
}
