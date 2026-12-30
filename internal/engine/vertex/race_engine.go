package vertex

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// isContextClass 判定错误是否为 context 类（取消或超时）。
func isContextClass(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// nodeNameOrURI 返回节点的展示名；当名称缺失（空或 Unknown）时回退为原始 URI，
// 保证统计里"按代理节点"能区分具体代理，而不是全部聚到 Unknown。
func nodeNameOrURI(pool NodePool, uri string) string {
	if uri == expressRaceDirectURI {
		return "Vertex Express（直连）"
	}
	if uri == expressRaceProxyURI {
		return "Vertex Express（代理池）"
	}
	name := pool.NodeName(uri)
	if name == "" || name == "Unknown" {
		return uri
	}
	return name
}

// raceConfig 是 RunRace 的可配置策略。
type raceConfig[T any] struct {
	preserveRaceCtxOnWin bool // 仅控制 RunRace 返回时是否 cancel 主 ctx；流式路径胜出后保持存活继续交付
	// latencyLabel 是胜出日志中耗时指标的显示名；空值在选项装配后归一为 "首字耗时"。
	latencyLabel string
	// isWinningResult 校验成功结果是否满足胜出条件；nil 表示无错误即胜出。
	isWinningResult func(val T) bool
}

type RaceOption[T any] func(*raceConfig[T])

// WithPreserveRaceCtxOnWin 使 RaceCtx 在胜出路径上不被 cancel（默认 defer cancel() 总是执行）。
// 流式路径（StreamParallel）用此选项，使胜出后保留主 ctx 让胜出节点的流继续传完。
func WithPreserveRaceCtxOnWin[T any]() RaceOption[T] {
	return func(cfg *raceConfig[T]) {
		cfg.preserveRaceCtxOnWin = true
	}
}

// WithWinningCheck 注入胜出结果校验函数。
func WithWinningCheck[T any](fn func(T) bool) RaceOption[T] {
	return func(cfg *raceConfig[T]) {
		cfg.isWinningResult = fn
	}
}

// WithLatencyLabel 自定义胜出日志的耗时指标名。
// 默认空值使用 "首字耗时"，完整聚合响应路径显式传入 "总耗时"。
func WithLatencyLabel[T any](label string) RaceOption[T] {
	return func(cfg *raceConfig[T]) {
		cfg.latencyLabel = label
	}
}

type raceResult[T any] struct {
	val T
	err error
}

// RunRace 执行单路 Vertex Express 请求并管理全周期超时、首字节时序采集、panic 恢复与节点记录。
func RunRace[T any](ctx context.Context, pool NodePool, cfg config.ConfigProvider,
	candidateURI string,
	run func(ctx context.Context) (T, error),
	opts ...RaceOption[T],
) (T, error) {
	raceStart := time.Now()
	TimingFromContext(ctx).MarkRaceStart(raceStart)
	var rc raceConfig[T]
	for _, o := range opts {
		o(&rc)
	}
	if rc.latencyLabel == "" {
		rc.latencyLabel = "首字耗时"
	}
	if pool == nil {
		pool = nopNodePool{}
	}

	var zero T
	ctxRace, cancel := context.WithCancel(ctx)
	var returnedOnWinPath bool
	defer func() {
		// 非胜出路径返回 → 总是 cancel()；胜出路径且 preserveRaceCtxOnWin=true → 不 cancel，
		// 保留主 ctxRace 让胜出流继续传完。
		if !returnedOnWinPath || !rc.preserveRaceCtxOnWin {
			cancel()
		}
	}()

	lifetime := newCandidateLifetime(ctxRace, 0)
	candCtx, observation := withRaceObservation(lifetime.ctx)
	resCh := make(chan raceResult[T], 1)

	go func() {
		var value T
		var err error
		defer func() {
			if recovered := recover(); recovered != nil {
				err = NewInternalError(fmt.Sprintf("Express race panic: %v", recovered), nil)
			}
			if cause := context.Cause(lifetime.ctx); cause != nil {
				if ve := asVertexError(err); ve == nil || ve.RetryCount == 0 {
					err = cause
				}
			}
			resCh <- raceResult[T]{val: value, err: err}
		}()
		value, err = run(candCtx)
	}()

	select {
	case <-ctx.Done():
		lifetime.close()
		cancel()
		waitTimer := time.NewTimer(100 * time.Millisecond)
		defer waitTimer.Stop()
		select {
		case res := <-resCh:
			if ve := asVertexError(res.err); ve != nil && ve.RetryCount > 0 {
				return zero, ve
			}
		case <-waitTimer.C:
		}
		return zero, NormalizeError(ctx.Err())
	case res := <-resCh:
		reqID := RequestIDFromContext(ctx)
		winning := res.err == nil && (rc.isWinningResult == nil || rc.isWinningResult(res.val))
		if res.err == nil && !winning {
			res.err = NewEmptyResponseError("no viable candidate results", nil)
		}
		if winning {
			var winTimeout time.Duration
			if cfg != nil {
				winTimeout = config.Duration(cfg.WinnerTimeoutSeconds(), time.Second)
			}
			if !lifetime.win(winTimeout) {
				res.err = context.Cause(lifetime.ctx)
				if res.err == nil {
					res.err = errCandidateRaceTimeout
				}
			}
		}
		if res.err == nil {
			returnedOnWinPath = true
			if !rc.preserveRaceCtxOnWin {
				lifetime.close()
			}
			name, winnerURI := observation.commit(ctx, pool, candidateURI)
			logRaceWinner(ctx, name, rc.latencyLabel, raceStart)
			stats.RecordNode(reqID, name, winnerURI)
			return res.val, nil
		}

		lifetime.close()
		if isContextClass(res.err) {
			if ve := asVertexError(res.err); ve != nil && ve.RetryCount > 0 {
				return zero, ve
			}
			if ctx.Err() != nil {
				return zero, NormalizeError(ctx.Err())
			}
			return zero, NormalizeError(res.err)
		}

		failName, failURI := observation.resolveFailureNode(pool, candidateURI)
		if ve := asVertexError(res.err); ve == nil || (ve.Kind != "ratelimit" && ve.Code != 429) {
			if ctx.Err() == nil && failURI != "" {
				stats.RecordNode(reqID, failName, failURI)
			}
		}
		return zero, NormalizeError(res.err)
	}
}
