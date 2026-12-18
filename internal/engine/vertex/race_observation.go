package vertex

import (
	"context"
	"log"
	"sync"
	"time"
)

// raceObservation 记录单次尝试命中的出口节点与上游首字节时序，确认有效响应后提交到请求上下文。
type raceObservation struct {
	mu                sync.Mutex
	timing            *UpstreamTiming
	nodeName, nodeURI string
}

type raceObservationKey struct{}

func withRaceObservation(ctx context.Context) (context.Context, *raceObservation) {
	o := &raceObservation{}
	return context.WithValue(ctx, raceObservationKey{}, o), o
}

func observeCandidate(ctx context.Context, timing *UpstreamTiming, name, uri string) {
	if o, _ := ctx.Value(raceObservationKey{}).(*raceObservation); o != nil {
		o.mu.Lock()
		o.timing = timing
		if uri != "" {
			o.nodeName, o.nodeURI = name, uri
		}
		o.mu.Unlock()
		return
	}
	// Direct unit callers without a race scheduler still receive their timings.
	TimingFromContext(ctx).MarkWinner(timing)
}

func (o *raceObservation) commit(ctx context.Context, pool NodePool, candidateURI string) (string, string) {
	if o != nil {
		o.mu.Lock()
		timing := o.timing
		o.mu.Unlock()
		TimingFromContext(ctx).MarkWinner(timing)
	}
	return o.resolveFailureNode(pool, candidateURI)
}

func (o *raceObservation) resolveFailureNode(pool NodePool, candidateURI string) (string, string) {
	name, uri := "", candidateURI
	if o != nil {
		o.mu.Lock()
		if o.nodeURI != "" {
			name, uri = o.nodeName, o.nodeURI
		}
		o.mu.Unlock()
	}
	if name == "" || name == "Unknown" {
		name = nodeNameOrURI(pool, uri)
	}
	if candidateURI == expressRaceDirectURI || candidateURI == expressRaceProxyURI {
		if uri == expressRaceDirectURI {
			name = "直连"
		} else if uri == expressRaceProxyURI {
			name = "未知节点"
		}
		name = "[Express] " + name
	}
	return name, uri
}

func logRaceWinner(ctx context.Context, name, latencyLabel string, start time.Time) {
	timing := TimingFromContext(ctx)
	if timing != nil && timing.winnerNano() > 0 {
		log.Printf("[Express] 响应节点: %s (总首字: %.2fs, 首字: %.2fs, 总耗时: %.2fs)", name, timing.UpstreamTTFB(start).Seconds(), timing.AttemptTTFB().Seconds(), time.Since(start).Seconds())
		return
	}
	log.Printf("[Express] 响应节点: %s (%s: %.2fs)", name, latencyLabel, time.Since(start).Seconds())
}
