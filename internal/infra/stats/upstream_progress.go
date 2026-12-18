package stats

import (
	"sync"
	"time"
)

type UpstreamChannel uint8

const (
	UpstreamExpress UpstreamChannel = iota
)

// UpstreamProgress 记录单条在途请求的上游尝试进度与限流计数。
type UpstreamProgress struct {
	RateLimits       int    `json:"rate_limits"`
	Attempts         int    `json:"attempts"`
	TriedNodes       int    `json:"tried_nodes"`
	CurrentWaitMs    *int64 `json:"current_wait_ms"`
	Tracking         bool   `json:"tracking"`
	Active           int    `json:"active"`
	FirstData        int    `json:"first_data"`
	Waiting          int    `json:"waiting"`
	ExpressActive    int    `json:"express_active"`
	ExpressFirstData int    `json:"express_first_data"`
}

type requestUpstreams struct {
	mu         sync.Mutex
	tracking   bool
	active     int
	first      int
	attempts   int
	rateLimits int
	nodeVisits int
	lastNode   string
	live       map[*UpstreamAttempt]time.Time
}

type UpstreamAttempt struct {
	owner         *requestUpstreams
	first, closed bool
}

func requestUpstreamsFor(reqID string) *requestUpstreams {
	if !started.Load() || reqID == "" {
		return nil
	}
	activeMu.RLock()
	defer activeMu.RUnlock()
	if a := activeReqs[reqID]; a != nil {
		return a.upstreams
	}
	return nil
}

func BeginUpstreamAttempt(reqID string, channel UpstreamChannel, nodeURIs ...string) *UpstreamAttempt {
	if channel != UpstreamExpress {
		return nil
	}
	p := requestUpstreamsFor(reqID)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.tracking = true
	p.active++
	p.attempts++
	node := "direct"
	if len(nodeURIs) > 0 && nodeURIs[0] != "" {
		node = nodeURIs[0]
	}
	if p.nodeVisits == 0 || node != p.lastNode {
		p.nodeVisits++
		p.lastNode = node
	}

	a := &UpstreamAttempt{owner: p}
	if p.live == nil {
		p.live = map[*UpstreamAttempt]time.Time{}
	}
	p.live[a] = time.Now()
	p.mu.Unlock()
	return a
}

func (a *UpstreamAttempt) MarkFirstData() {
	if a == nil {
		return
	}
	a.owner.mu.Lock()
	defer a.owner.mu.Unlock()
	if !a.closed && !a.first {
		a.first = true
		a.owner.first++
	}
}

func (a *UpstreamAttempt) Close() {
	if a == nil {
		return
	}
	a.owner.mu.Lock()
	defer a.owner.mu.Unlock()
	if a.closed {
		return
	}
	a.closed = true
	delete(a.owner.live, a)
	a.owner.active--
	if a.first {
		a.owner.first--
	}
}

func (p *requestUpstreams) snapshot() UpstreamProgress {
	if p == nil {
		return UpstreamProgress{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	a, f := p.active, p.first
	var current *int64
	var chosen *UpstreamAttempt
	var latest time.Time
	for attempt, at := range p.live {
		if chosen == nil || at.After(latest) {
			chosen = attempt
			latest = at
		}
	}
	if chosen != nil && !chosen.first {
		ms := time.Since(latest).Milliseconds()
		current = &ms
	}

	return UpstreamProgress{
		RateLimits:       p.rateLimits,
		Attempts:         p.attempts,
		TriedNodes:       p.nodeVisits,
		CurrentWaitMs:    current,
		Tracking:         p.tracking,
		Active:           a,
		FirstData:        f,
		Waiting:          a - f,
		ExpressActive:    a,
		ExpressFirstData: f,
	}
}

func UpstreamProgressFor(reqID string) UpstreamProgress {
	return requestUpstreamsFor(reqID).snapshot()
}

func RecordRequest429(reqID string) {
	p := requestUpstreamsFor(reqID)
	if p == nil {
		return
	}
	p.mu.Lock()
	p.rateLimits++
	total := p.rateLimits
	p.mu.Unlock()
	UpdateReq(reqID, func(a *ActiveRequest) {
		if total > a.Express429 {
			a.Express429 = total
		}
	})
}
