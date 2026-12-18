package vertex

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

// UpstreamTiming 采集请求发起时间、单次尝试发送时间与收到上游首字节时间，并保存最终采纳尝试的用量与续传段数。
type UpstreamTiming struct {
	// firstByteUnixNano 是候选级用法下的首字节时刻（UnixNano），0 表示未采集到。
	firstByteUnixNano atomic.Int64
	// 请求起点、尝试起点和最终胜出样本互相独立。
	attemptStartUnixNano atomic.Int64
	raceStartUnixNano    atomic.Int64
	winner               atomic.Pointer[winningTiming]
	expressUsage         atomic.Bool
	usage                atomic.Pointer[transform.UsageMetadata]
	continuationSegments atomic.Int32
	// onWinner 是请求级胜出值首次落定后的即时通知回调（可为 nil）。
	// 由 api 层在开跑前注册，用于"上游首字节一到就推首字"，而不必等到整包收完
	// （非流式/聚合流下收尾推送会让首字拖到数据传输结束才出现）。
	//
	// 只在开跑前写入一次、之后仅被读，故无需额外同步。
	onWinner func()
}

type winningTiming struct {
	firstByte, attemptStart int64
	candidate               *UpstreamTiming
}

// NewUpstreamTiming 构造一个空时序采集器。
func NewUpstreamTiming() *UpstreamTiming {
	t := &UpstreamTiming{}
	t.StartAttempt(time.Now())
	return t
}

// StartAttempt 在每次上游尝试发送前记录尝试起点并重置当前尝试的首字节时间戳。
func (t *UpstreamTiming) StartAttempt(start time.Time) {
	if t != nil {
		t.attemptStartUnixNano.Store(start.UnixNano())
		t.firstByteUnixNano.Store(0)
	}
}

func (t *UpstreamTiming) MarkRaceStart(start time.Time) {
	if t != nil {
		t.raceStartUnixNano.CompareAndSwap(0, start.UnixNano())
	}
}

type upstreamTimingKey struct{}

// WithUpstreamTiming 把时序采集器挂进 context。
// 同一 key 可被候选级覆盖：竞速闭包用它把候选级采集器替换为自己的实例。
func WithUpstreamTiming(ctx context.Context, t *UpstreamTiming) context.Context {
	if ctx == nil || t == nil {
		return ctx
	}
	return context.WithValue(ctx, upstreamTimingKey{}, t)
}

// TimingFromContext 取出当前层级的时序采集器；未挂载返回 nil（各标记方法对 nil 安全）。
func TimingFromContext(ctx context.Context) *UpstreamTiming {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(upstreamTimingKey{}).(*UpstreamTiming)
	return t
}

// MarkFirstByte 记录候选级首字节时刻。仅首次生效（竞速下并发调用安全）。
func (t *UpstreamTiming) MarkFirstByte(nano int64) {
	if t == nil || nano <= 0 {
		return
	}
	t.firstByteUnixNano.CompareAndSwap(0, nano)
}

// MarkWinner 把调度器选定候选的首字节时刻记为请求级胜出值。仅首次生效。
// 胜出值首次落定时回调 onWinner（若已注册），供调用方即时获知"首字已就绪"。
func (t *UpstreamTiming) MarkWinner(candidate *UpstreamTiming) {
	if t == nil || candidate == nil {
		return
	}
	nano := candidate.firstByteUnixNano.Load()
	if nano <= 0 {
		return
	}
	sample := &winningTiming{firstByte: nano, attemptStart: candidate.attemptStartUnixNano.Load(), candidate: candidate}
	if t.winner.CompareAndSwap(nil, sample) && t.onWinner != nil {
		t.onWinner()
	}
}

// ObserveExpressUsage 合并更新当前尝试收到的上游 UsageMetadata。
func (t *UpstreamTiming) ObserveExpressUsage(usage *transform.UsageMetadata) {
	if t != nil {
		t.expressUsage.Store(true)
		if usage != nil {
			t.usage.Store(transform.MergeUsageMetadata(t.usage.Load(), usage))
		}
	}
}

func (t *UpstreamTiming) SetExpressUsage(usage *transform.UsageMetadata) {
	if t != nil {
		t.expressUsage.Store(true)
		if usage != nil {
			t.usage.Store(usage)
		}
	}
}

func (t *UpstreamTiming) ObserveContinuation(segments int) {
	if t != nil && segments > 0 {
		t.continuationSegments.Store(int32(segments))
	}
}

func (t *UpstreamTiming) WinnerContinuation() (triggered bool, segments int) {
	if t != nil {
		if sample := t.winner.Load(); sample != nil && sample.candidate != nil {
			n := int(sample.candidate.continuationSegments.Load())
			return n > 0, n
		}
	}
	return false, 0
}

func (t *UpstreamTiming) WinnerUsage() (*transform.UsageMetadata, bool) {
	if t != nil {
		if sample := t.winner.Load(); sample != nil && sample.candidate != nil && sample.candidate.expressUsage.Load() {
			return sample.candidate.usage.Load(), true
		}
	}
	return nil, false
}

// SetOnWinner 注册"上游首字节就绪"回调。必须在竞速开跑前调用（只写不读竞争）。
func (t *UpstreamTiming) SetOnWinner(fn func()) {
	if t == nil {
		return
	}
	t.onWinner = fn
}

// FirstByteNano 返回采集到的首字节时刻（UnixNano）；0 表示未采集到。
func (t *UpstreamTiming) FirstByteNano() int64 {
	if t == nil {
		return 0
	}
	return t.firstByteUnixNano.Load()
}

// UpstreamTTFB 计算自 start 起至上游首字节的耗时；未采集到返回 0。
func (t *UpstreamTiming) UpstreamTTFB(start time.Time) time.Duration {
	nano := t.winnerNano()
	if nano <= 0 {
		return 0
	}
	if raceStart := t.raceStartUnixNano.Load(); raceStart > 0 {
		start = time.Unix(0, raceStart)
	}
	at := time.Unix(0, nano)
	d := at.Sub(start)
	if d < 0 {
		return 0
	}
	return d
}

// winnerNano 返回请求级胜出值（候选级实例上该值恒为 0）。
func (t *UpstreamTiming) winnerNano() int64 {
	if t == nil {
		return 0
	}
	if sample := t.winner.Load(); sample != nil {
		return sample.firstByte
	}
	return 0
}

// AttemptTTFB 返回最终成功尝试从发送请求到收到上游首字节的耗时。
func (t *UpstreamTiming) AttemptTTFB() time.Duration {
	if t != nil {
		if sample := t.winner.Load(); sample != nil && sample.attemptStart > 0 && sample.firstByte > sample.attemptStart {
			return time.Duration(sample.firstByte - sample.attemptStart)
		}
	}
	return 0
}
