package vertex

import (
	"context"
	"errors"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ErrStreamIncomplete 是流在未收到任何真实 finishReason 前即结束的哨兵错误
// （上游干净 EOF 但未给出终帧，或仅返回元数据后直接收尾）。
// 交付层遇此错误必须向客户端透传"截断"语义，严禁补发 FinishReason=STOP 冒充完整生成。
var ErrStreamIncomplete = errors.New("stream ended without finish reason")

// StreamChunk 是真流式中 yield 的单个增量。要么是 Gemini 数据 chunk，要么是错误。
type StreamChunk struct {
	// Data 是清洗后的 Gemini 增量（candidates/usageMetadata/...），Err==nil 时有效。
	Data *transform.GeminiChunk
	// Err 非 nil 表示重试耗尽、对外报错。
	Err *VertexError
	// SegmentStart 标记长解码续传新段的首条交付帧（仅内部状态衔接，不透传给客户端）。
	SegmentStart bool
	// StripThoughts 标记本流由网关自动注入了 includeThoughts: true 保活，交付下游前需剥离思考块。
	StripThoughts bool
}

// StreamChat 真流式入口。
func (c *VertexAIClient) StreamChat(ctx context.Context, model string, req *transform.GeminiRequest, yield func(StreamChunk) bool, strategy transform.ModelStrategy) {
	if strategy == nil {
		strategy = transform.SharedModelFamilyRouter().For(config.ResolveModelName(model))
	}
	uri := c.expressRaceURI(ctx)
	if uri == "" {
		if c.cfg != nil && c.cfg.PersonalGatewayEnabled() && len(c.expressRaceAccounts()) == 0 {
			yield(StreamChunk{Err: NewUnavailableError(errNoExpressRaceAccounts.Error(), errNoExpressRaceAccounts)})
			return
		}
		yield(StreamChunk{Err: NewUnavailableError("未配置可用的项目凭据，请在管理控制台添加项目 ID 与 API Key", nil)})
		return
	}
	StreamParallel(ctx, c.nodePool(), c.cfg, model, uri, func(runCtx context.Context) <-chan StreamChunk {
		return c.expressRaceStream(runCtx, model, req, strategy)
	}, yield, strategy)
}
