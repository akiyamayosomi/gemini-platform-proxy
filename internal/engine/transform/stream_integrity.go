package transform

import (
	"encoding/json"
	"strings"
)

// 本文件根据流式或非流式响应的结束原因与内容形态生成响应完整性分类标注，不改写响应内容。

// StreamIntegrity 是一次生成的完整性状态快照。字段只含固定枚举与布尔，
// 不含任何回复正文，可安全写入日志与统计。
type StreamIntegrity struct {
	// Outcome 是根因分类：complete / length / content_filter / tool_calls /
	// empty / incomplete。空串表示未跟踪（请求未产出任何响应）。
	Outcome string
	// FinishReason 是观察到的上游终止原因原样值（可能为空）。
	FinishReason string
	// StreamDone 表示是否出现过真实终帧（非空且非 UNSPECIFIED 的 finishReason）。
	StreamDone bool
	// HasContent / HasToolCalls 标记是否出现过可见正文 / 真实工具调用
	// （思维链不算正文）。
	HasContent   bool
	HasToolCalls bool
}

// 完整性枚举值（对应 Outcome）。
const (
	IntegrityComplete   = "complete"
	IntegrityLength     = "length"
	IntegrityFilter     = "content_filter"
	IntegrityToolCalls  = "tool_calls"
	IntegrityEmpty      = "empty"
	IntegrityIncomplete = "incomplete"
)

// StreamIntegrityGuard 在单次请求的响应分片处理过程中累积完整性状态。
type StreamIntegrityGuard struct {
	finish      string
	hasFinish   bool
	hasContent  bool
	hasToolCall bool
	badToolArgs bool
	blocked     bool
}

// Observe 观察一帧（解包后的最终形态，即即将交付客户端的内容）。
func (g *StreamIntegrityGuard) Observe(chunk *GeminiChunk) {
	if chunk == nil {
		return
	}
	if chunk.PromptFeedback != nil && IsBlockReason(chunk.PromptFeedback.BlockReason) {
		g.blocked = true
		g.hasFinish = true
		g.finish = chunk.PromptFeedback.BlockReason
	}
	for _, cand := range chunk.Candidates {
		if cand == nil {
			continue
		}
		if isTerminalFinish(cand.FinishReason) {
			g.hasFinish = true
			g.finish = cand.FinishReason
		}
		if cand.Content == nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			switch {
			case p.Text != "" && !p.Thought:
				g.hasContent = true
			case p.FunctionCall != nil && p.FunctionCall.Name != "":
				g.hasToolCall = true
				if !toolArgsJSONValid(p.FunctionCall.Args) {
					g.badToolArgs = true
				}
			}
		}
	}
}

// ObserveResponse 观察一份完整响应（非流式 / 聚合路径）。
func (g *StreamIntegrityGuard) ObserveResponse(resp *GeminiResponse) {
	if resp == nil {
		return
	}
	g.Observe(&GeminiChunk{Candidates: resp.Candidates})
}

// MarkSafety 标记一次安全拦截交付。拦截帧由 api 层直接构造（不经解包链路），
// 无法走 Observe，故单独登记；finishReason 须为安全类枚举或 SAFETY。
func (g *StreamIntegrityGuard) MarkSafety(finishReason string) {
	g.hasFinish = true
	g.finish = finishReason
}

// Finalize 根据累积的结束原因与内容标记计算最终的 StreamIntegrity。
func (g *StreamIntegrityGuard) Finalize() StreamIntegrity {
	out := StreamIntegrity{
		FinishReason: g.finish,
		StreamDone:   g.hasFinish,
		HasContent:   g.hasContent,
		HasToolCalls: g.hasToolCall,
	}
	finish := strings.ToUpper(strings.TrimSpace(g.finish))
	switch {
	case !g.hasFinish:
		out.Outcome = IntegrityIncomplete
	case g.blocked || IsSafetyFinishReason(finish):
		out.Outcome = IntegrityFilter
	case finish == FinishReasonMaxTokens:
		out.Outcome = IntegrityLength
	case g.badToolArgs || (finish != "STOP" && finish != "OTHER"):
		out.Outcome = IntegrityIncomplete
	case g.hasToolCall:
		out.Outcome = IntegrityToolCalls
	case !g.hasContent:
		out.Outcome = IntegrityEmpty
	default:
		out.Outcome = IntegrityComplete
	}

	return out
}

// toolArgsJSONValid 校验工具调用参数是否为合法 JSON 对象标量形态。
// args 已是 map（上游结构化下发）视为合法；字符串形态必须能独立解析为 JSON。
func toolArgsJSONValid(args any) bool {
	switch a := args.(type) {
	case nil:
		return true
	case map[string]any:
		return true
	case string:
		var v any
		return json.Unmarshal([]byte(a), &v) == nil
	default:
		return true
	}
}
