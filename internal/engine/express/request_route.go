package express

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type requestRouteView struct {
	user   string
	node   Node
	active bool
	at     time.Time
}

// RequestRoute 维护单条请求独占的出口节点租约与连续 429 计数，供同一请求的多组凭据共享。
type RequestRoute struct {
	mu       sync.Mutex
	pool     *PublicPool
	id, user string
	node     Node
	leaseID  string
	streak   int
	closed   bool
	used     bool
	borrowed bool
}

func (p *PublicPool) NewRequestRoute(id, user string) *RequestRoute {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.requestViews == nil {
		p.requestViews = map[string]requestRouteView{}
	}
	if id == "" {
		p.clock++
		id = fmt.Sprintf("request-%d", p.clock)
	}
	p.requestViews[id] = requestRouteView{user: user, active: true, at: time.Now()}
	return &RequestRoute{pool: p, id: id, user: user}
}

// poll 尝试获取可用出口节点；当全部可选节点均被占用时返回等待通知通道。
func (r *RequestRoute) poll() (Node, int, <-chan struct{}) {
	node, streak, wait, _ := r.pollWithContention()
	return node, streak, wait
}

func (r *RequestRoute) pollWithContention() (Node, int, <-chan struct{}, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Node{}, 0, nil, false
	}
	p := r.pool
	if p != nil && p.opts.Direct {
		r.node = Node{URI: DirectNodeURI, Name: "直连"}
		return r.node, r.streak, nil, false
	}
	now := time.Now()
	var stale pendingLeaseRelease
	hasStale := false

	p.mu.Lock()
	p.refreshDispatchLocked(now)
	if r.node.URI != "" {
		uri := r.node.URI
		if p.dispatch.exits[uri] != nil && (p.opts.ExitAllowed == nil || p.opts.ExitAllowed(uri)) {
			node, streak := r.node, r.streak
			p.mu.Unlock()
			return node, streak, nil, false
		}
		stale, hasStale = r.releaseLocked(now)
	}
	p.mu.Unlock()

	if hasStale {
		p.completeCoordinatorRelease(stale)
	}

	node, borrowed, leaseID, wait, remoteContended := p.dispatchAcquire(now)
	r.node, r.borrowed, r.leaseID = node, borrowed, leaseID
	return r.node, r.streak, wait, remoteContended
}

func (r *RequestRoute) current() (Node, int) {
	node, streak, _ := r.poll()
	return node, streak
}

func (r *RequestRoute) acquire(ctx context.Context) (Node, int, error) {
	for {
		if err := context.Cause(ctx); err != nil {
			return Node{}, 0, err
		}
		node, streak, wait, remoteContended := r.pollWithContention()
		if node.URI != "" {
			return node, streak, nil
		}
		if wait == nil {
			return Node{}, 0, &PublicTerminalError{upstreamFailure(503, []byte(`{"error":{"code":503,"message":"没有可用的出口代理节点"}}`), "")}
		}
		interval := exitRefresh
		if remoteContended {
			interval = coordAcquirePollInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
		case <-wait:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// releaseLocked 清理请求路由绑定的节点状态（调用方须同时持有 r.mu 与 pool.mu，并在解锁后提交返回的协调器释放请求）。
func (r *RequestRoute) releaseLocked(now time.Time) (pendingLeaseRelease, bool) {
	uri := r.node.URI
	leaseID := r.leaseID
	used := r.used
	borrowed := r.borrowed
	r.node, r.leaseID, r.streak = Node{}, "", 0
	r.used, r.borrowed = false, false
	if uri == "" {
		return pendingLeaseRelease{}, false
	}
	if r.pool.opts.Coordinator == nil {
		r.pool.releaseDispatchLocked(uri, used, borrowed, now)
		return pendingLeaseRelease{}, false
	}
	cooldownUntilNs := r.pool.prepareReleaseDispatchLocked(uri, used, borrowed, now)
	return pendingLeaseRelease{
		uri:             uri,
		leaseID:         leaseID,
		cooldownUntilNs: cooldownUntilNs,
		now:             now,
	}, true
}

func (r *RequestRoute) rotate(previous string) (Node, int) {
	r.mu.Lock()
	if r.pool != nil && r.pool.opts.Direct {
		if !r.closed {
			r.node = Node{URI: DirectNodeURI, Name: "直连"}
			r.streak = 0
		}
		node, streak := r.node, r.streak
		r.mu.Unlock()
		return node, streak
	}
	var rel pendingLeaseRelease
	hasRel := false
	if !r.closed && r.node.URI == previous {
		r.pool.mu.Lock()
		rel, hasRel = r.releaseLocked(time.Now())
		r.pool.mu.Unlock()
	}
	node, streak := r.node, r.streak
	r.mu.Unlock()
	if hasRel {
		r.pool.completeCoordinatorRelease(rel)
	}
	return node, streak
}

func (r *RequestRoute) rateLimit(previous string) (Node, int) {
	r.mu.Lock()
	if r.pool != nil && r.pool.opts.Direct {
		if !r.closed && r.node.URI == previous {
			r.streak++
			if r.streak >= config.NormalizeExpressSettings(r.pool.opts.Settings()).SwitchAfter429 {
				r.streak = 0
			}
		}
		node, streak := r.node, r.streak
		r.mu.Unlock()
		return node, streak
	}
	var rel pendingLeaseRelease
	hasRel := false
	if !r.closed && r.node.URI == previous {
		r.streak++
		if r.streak >= config.NormalizeExpressSettings(r.pool.opts.Settings()).SwitchAfter429 {
			r.pool.mu.Lock()
			r.pool.completeExitLocked()
			rel, hasRel = r.releaseLocked(time.Now())
			r.pool.mu.Unlock()
		}
	}
	node, streak := r.node, r.streak
	r.mu.Unlock()
	if hasRel {
		r.pool.completeCoordinatorRelease(rel)
	}
	return node, streak
}

func (r *RequestRoute) reset429(previous string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.node.URI == previous {
		r.streak = 0
	}
}

func (r *RequestRoute) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	p := r.pool
	p.mu.Lock()
	now := time.Now()
	rel, hasRel := r.releaseLocked(now)
	view := p.requestViews[r.id]
	view.active = false
	view.at = now
	p.requestViews[r.id] = view
	p.mu.Unlock()
	r.mu.Unlock()
	if hasRel {
		p.completeCoordinatorRelease(rel)
	}
}

func (r *RequestRoute) observe(node Node) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.node.URI != node.URI {
		return
	}
	r.used = true
	p := r.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requestViews[r.id] = requestRouteView{r.user, node, true, time.Now()}
}
