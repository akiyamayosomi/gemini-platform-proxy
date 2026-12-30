package vertex

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// StreamParallel 管理流式请求的建立与交付：收到首个有效内容分片后启用流式传输超时并逐帧向调用方输出。
func StreamParallel(ctx context.Context, pool NodePool, cfg config.ConfigProvider, model, candidateURI string,
	op func(context.Context) <-chan StreamChunk,
	yield func(StreamChunk) bool,
	strategy transform.ModelStrategy,
) {
	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()

	if pool == nil {
		pool = nopNodePool{}
	}
	if strategy == nil {
		strategy = transform.SharedModelFamilyRouter().For(model)
	}

	type candidateStream struct {
		chunks <-chan StreamChunk
		ctx    context.Context
	}
	wrappedOp := func(candCtx context.Context) (candidateStream, error) {
		ch := op(candCtx)

		// 必须读到至少一个包含真正有效 Content/ToolCall 的 Chunk，或者包含错误的 Chunk，
		// 才能判定本链路已进入有效交付阶段。如果读到的全是元数据包且通道随即关闭，
		// 视作 EmptyResponseError。
		var buffered []StreamChunk
		var hasValidContent bool
		var firstErr error

		for !hasValidContent && firstErr == nil {
			var chunk StreamChunk
			var ok bool
			select {
			case <-candCtx.Done():
				drainTimer := time.NewTimer(50 * time.Millisecond)
				for {
					select {
					case chunk, ok = <-ch:
						if !ok {
							drainTimer.Stop()
							return candidateStream{}, context.Cause(candCtx)
						}
						if chunk.Err != nil {
							drainTimer.Stop()
							return candidateStream{}, chunk.Err
						}
					case <-drainTimer.C:
						return candidateStream{}, context.Cause(candCtx)
					}
				}
			case chunk, ok = <-ch:
			}
			if !ok {
				break
			}
			buffered = append(buffered, chunk)
			if chunk.Err != nil {
				firstErr = chunk.Err
				break
			}
			if chunk.Data != nil && strategy.IsValidChunk(chunk.Data) {
				hasValidContent = true
				break
			}
		}

		if firstErr != nil {
			return candidateStream{}, firstErr
		}
		if !hasValidContent || len(buffered) == 0 {
			return candidateStream{}, NewEmptyResponseError(fmt.Sprintf("stream: %s closed with no valid content", nodeNameOrURI(pool, candidateURI)), nil)
		}

		rest := make(chan StreamChunk, len(buffered)+64)
		for _, b := range buffered {
			select {
			case rest <- b:
			case <-candCtx.Done():
				close(rest)
				return candidateStream{}, context.Cause(candCtx)
			}
		}
		go func() {
			defer close(rest)
			for {
				var chunk StreamChunk
				var ok bool
				select {
				case <-candCtx.Done():
					return
				case chunk, ok = <-ch:
				}
				if !ok {
					return
				}
				select {
				case rest <- chunk:
				// 监听候选级 candCtx：胜出后受 WinnerTimeout 控制，超时或取消时立即退出。
				case <-candCtx.Done():
					return
				}
			}
		}()
		return candidateStream{chunks: rest, ctx: candCtx}, nil
	}

	log.Printf("[Vertex] [Dispatch] 发起 Vertex Express 流式请求, 模型=%s, 请求ID=%s", model, RequestIDFromContext(ctx))
	winner, err := RunRace(streamCtx, pool, cfg, candidateURI, wrappedOp, WithPreserveRaceCtxOnWin[candidateStream]())
	if err != nil {
		ve := NormalizeError(err)
		// 客户端主动取消静默早退，不产错误帧；持续重试撞超时则交付携带重试记录的超时错误帧。
		if streamCtx.Err() != nil {
			if ve.RetryCount > 0 && errors.Is(ve, context.DeadlineExceeded) {
				yield(StreamChunk{Err: ve})
				log.Printf("[Vertex] [Dispatch] Vertex Express 流式请求重试超时, 模型=%s, 请求ID=%s, 重试次数=%d", model, RequestIDFromContext(ctx), ve.RetryCount)
			}
			return
		}
		yield(StreamChunk{Err: ve})
		log.Printf("[Vertex] [Dispatch] Vertex Express 流式请求失败, 模型=%s, 请求ID=%s", model, RequestIDFromContext(ctx))
		return
	}
	hasError := false
	for chunk := range winner.chunks {
		if chunk.Err != nil {
			hasError = true
		}
		if !yield(chunk) {
			streamCancel()
			return
		}
	}
	// Upstream cancellation may close its channel without an error frame.
	// Report the winner's timeout explicitly, without replaying partial text.
	if !hasError && streamCtx.Err() == nil {
		if cause := context.Cause(winner.ctx); cause != nil {
			yield(StreamChunk{Err: NormalizeError(cause).WithTruncated()})
		}
	}
}
