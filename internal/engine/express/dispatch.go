package express

import (
	"container/heap"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const (
	ExitSuccessWindow       = 7 * 24 * time.Hour
	exitExplorationInterval = 5
	exitRefresh             = 5 * time.Second
)

type dispatchExit struct {
	node         Node
	generation   uint64
	rank         int
	slot, expiry dispatchItem
}

type dispatchItem struct {
	exit  *dispatchExit
	index int
	order int64
}

type dispatchHeap []*dispatchItem

func (h dispatchHeap) Len() int { return len(h) }
func (h dispatchHeap) Less(i, j int) bool {
	if h[i].order == h[j].order {
		return h[i].exit.node.URI < h[j].exit.node.URI
	}
	return h[i].order < h[j].order
}
func (h dispatchHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *dispatchHeap) Push(value any) {
	item := value.(*dispatchItem)
	item.index = len(*h)
	*h = append(*h, item)
}
func (h *dispatchHeap) Pop() any {
	items := *h
	n := len(items) - 1
	item := items[n]
	items[n] = nil
	*h = items[:n]
	item.index = -1
	return item
}

type exitDispatchPolicy struct {
	initialized         bool
	explorationInterval int
	successWindow       time.Duration
	rank2Threshold      int
	rank3Threshold      int
	allowBorrowCooling  bool
}

type exitDispatch struct {
	exits              map[string]*dispatchExit
	ready              [4]dispatchHeap
	cooling, expiries  dispatchHeap
	cooldowns          map[string]int64
	completions        uint64
	explored           uint64
	generation         uint64
	policy             exitDispatchPolicy
	refreshAt, pruneAt time.Time
	changed            chan struct{}
	dirty              bool
	save               *time.Timer
}

func (p *PublicPool) currentDispatchPolicy() exitDispatchPolicy {
	s := config.DefaultExpressSettings()
	if p != nil && p.opts.Settings != nil {
		s = config.NormalizeExpressSettings(p.opts.Settings())
	}
	rank2, rank3 := s.ExitRankThresholds()
	return exitDispatchPolicy{
		initialized:         true,
		explorationInterval: s.ExitExplorationIntervalVal(),
		successWindow:       s.ExitSuccessWindowDuration(),
		rank2Threshold:      rank2,
		rank3Threshold:      rank3,
		allowBorrowCooling:  s.ExitAllowBorrowCoolingVal(),
	}
}

// applyDispatchPolicyLocked 检测 ExpressSettings 调度参数热更新并在 p.mu 锁内平滑应用：
// - 探索间隔变更时立刻重基 d.explored，杜绝探索风暴与探索假死；
// - 成功窗口或晋升门槛变更时遍历 d.exits 原地重排 ready[0..3] 与 expiries 堆；
// - 借用冷却开关从关切开且存在冷却节点时立刻唤醒等待队列。
func (p *PublicPool) applyDispatchPolicyLocked(now time.Time) exitDispatchPolicy {
	pol := p.currentDispatchPolicy()
	d := &p.dispatch
	if !d.policy.initialized {
		d.policy = pol
		return pol
	}
	prev := d.policy
	if prev == pol {
		return pol
	}
	d.policy = pol

	if prev.explorationInterval != pol.explorationInterval {
		if pol.explorationInterval > 0 {
			d.explored = d.completions / uint64(pol.explorationInterval)
		} else {
			d.explored = 0
		}
		p.scheduleDispatchSaveLocked()
	}
	if prev.successWindow != pol.successWindow ||
		prev.rank2Threshold != pol.rank2Threshold ||
		prev.rank3Threshold != pol.rank3Threshold {
		for _, e := range d.exits {
			p.updateExitRankWithPolicyLocked(e, now, pol)
		}
	}
	if !prev.allowBorrowCooling && pol.allowBorrowCooling && d.cooling.Len() > 0 {
		p.dispatchNotifyLocked()
	}
	return pol
}

// nextDispatchWaitInterval 计算无就绪节点等待时的重试定时时长：
// 禁止借用冷却节点且存在冷却中节点时，按最近冷却到期时间与默认刷新周期取较小值唤醒重试。
func (p *PublicPool) nextDispatchWaitInterval(now time.Time, remoteContended bool) time.Duration {
	interval := exitRefresh
	if remoteContended {
		interval = coordAcquirePollInterval
	}
	if p == nil {
		return interval
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pol := p.applyDispatchPolicyLocked(now)
	if !pol.allowBorrowCooling && p.dispatch.cooling.Len() > 0 {
		rem := time.Duration(p.dispatch.cooling[0].order - now.UnixNano())
		if rem <= 0 {
			rem = time.Millisecond
		}
		rem += time.Millisecond
		if rem < interval {
			interval = rem
		}
	}
	return interval
}

func (p *PublicPool) SeedExitSuccesses(history map[string][]int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mergeSuccessHistoryLocked(history)
}

func (p *PublicPool) mergeSuccessHistoryLocked(history map[string][]int64) {
	for uri, timestamps := range history {
		// The database and the last scheduler snapshot overlap. Pair identical
		// timestamps while merging so multiple successes in a second still count.
		saved := p.successes[uri]
		merged := make([]int64, 0, max(len(saved), len(timestamps)))
		for len(saved) != 0 && len(timestamps) != 0 {
			at := max(saved[0], timestamps[0])
			merged = append(merged, at)
			if saved[0] == at {
				saved = saved[1:]
			}
			if timestamps[0] == at {
				timestamps = timestamps[1:]
			}
		}
		p.successes[uri] = append(append(merged, saved...), timestamps...)
	}
}

func (p *PublicPool) mergeCooldownLocked(uri string, until int64, now time.Time) {
	if uri == "" || until <= now.UnixNano() {
		return
	}
	d := &p.dispatch
	if until <= d.cooldowns[uri] {
		return
	}
	if e := d.exits[uri]; e != nil && e.slot.index >= 0 {
		// Remove from the current heap before changing cooldowns[uri], because
		// removeExitSlotLocked decides which heap owns e based on cooldowns[uri].
		p.removeExitSlotLocked(e)
		d.cooldowns[uri] = until
		p.addExitSlotLocked(e)
		return
	}
	d.cooldowns[uri] = until
}

func (p *PublicPool) RecordExitSuccess(uri string, at int64) {
	if p == nil || p.opts.Direct || uri == "" || uri == DirectNodeURI {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	recent := p.successes[uri]
	i, _ := slices.BinarySearchFunc(recent, at, func(a, b int64) int {
		if a > b {
			return -1
		}
		if a < b {
			return 1
		}
		return 0
	})
	p.successes[uri] = slices.Insert(recent, i, at)
	p.completeExitLocked()
	if e := p.dispatch.exits[uri]; e != nil {
		p.updateExitRankLocked(e, time.Now())
	}
}

func (p *PublicPool) completeExitLocked() {
	p.dispatch.completions++
	p.scheduleDispatchSaveLocked()
}

func (p *PublicPool) dispatchNotifyLocked() {
	if p.dispatch.changed != nil {
		close(p.dispatch.changed)
		p.dispatch.changed = nil
	}
}

func (p *PublicPool) removeExitSlotLocked(e *dispatchExit) {
	if e.slot.index < 0 {
		return
	}
	if p.dispatch.cooldowns[e.node.URI] != 0 {
		heap.Remove(&p.dispatch.cooling, e.slot.index)
	} else {
		heap.Remove(&p.dispatch.ready[e.rank], e.slot.index)
	}
}

func (p *PublicPool) addExitSlotLocked(e *dispatchExit) {
	if p.active[e.node.URI] > 0 {
		return
	}
	if until := p.dispatch.cooldowns[e.node.URI]; until != 0 {
		e.slot.order = until
		heap.Push(&p.dispatch.cooling, &e.slot)
	} else {
		e.slot.order = int64(p.used[e.node.URI])
		heap.Push(&p.dispatch.ready[e.rank], &e.slot)
	}
}

func (p *PublicPool) updateExitRankLocked(e *dispatchExit, now time.Time) {
	pol := p.applyDispatchPolicyLocked(now)
	p.updateExitRankWithPolicyLocked(e, now, pol)
}

func (p *PublicPool) updateExitRankWithPolicyLocked(e *dispatchExit, now time.Time, pol exitDispatchPolicy) {
	uri := e.node.URI
	window := pol.successWindow
	if window <= 0 {
		window = ExitSuccessWindow
	}
	recent := p.pruneExitSuccessesLocked(uri, now.Add(-window).Unix())
	rank := 0
	switch {
	case len(recent) >= pol.rank3Threshold:
		rank = 3
	case len(recent) >= pol.rank2Threshold:
		rank = 2
	case len(recent) > 0:
		rank = 1
	}
	if e.rank != rank {
		allocated := e.slot.index >= 0
		p.removeExitSlotLocked(e)
		e.rank = rank
		if allocated {
			p.addExitSlotLocked(e)
		}
	}
	if e.expiry.index >= 0 {
		heap.Remove(&p.dispatch.expiries, e.expiry.index)
	}
	if len(recent) != 0 {
		e.expiry.order = recent[len(recent)-1] + int64(window/time.Second) + 1
		heap.Push(&p.dispatch.expiries, &e.expiry)
	}
}

func (p *PublicPool) pruneExitSuccessesLocked(uri string, cutoff int64) []int64 {
	recent := p.successes[uri]
	n := len(recent)
	for n > 0 && recent[n-1] < cutoff {
		n--
	}
	if n == 0 {
		delete(p.successes, uri)
		return nil
	}
	recent = recent[:n]
	p.successes[uri] = recent
	return recent
}

func (p *PublicPool) refreshDispatchLocked(now time.Time) {
	pol := p.applyDispatchPolicyLocked(now)
	d := &p.dispatch
	if now.Before(d.refreshAt) {
		return
	}
	d.refreshAt = now.Add(exitRefresh)
	d.generation++
	if p.opts.Nodes != nil {
		for _, node := range p.opts.Nodes() {
			if node.URI == "" {
				continue
			}
			e := d.exits[node.URI]
			if e == nil {
				e = &dispatchExit{node: node}
				e.slot = dispatchItem{exit: e, index: -1}
				e.expiry = dispatchItem{exit: e, index: -1}
				d.exits[node.URI] = e
				p.updateExitRankWithPolicyLocked(e, now, pol)
				p.addExitSlotLocked(e)
			}
			e.node = node
			e.generation = d.generation
		}
	}
	for _, e := range d.exits {
		if e.generation != d.generation {
			p.removeDispatchExitLocked(e)
		}
	}
	if !now.Before(d.pruneAt) {
		d.pruneAt = now.Add(time.Minute)
		cutoff := now.Add(-pol.successWindow).Unix()
		for uri := range p.successes {
			if d.exits[uri] == nil {
				p.pruneExitSuccessesLocked(uri, cutoff)
			}
		}
		for uri, until := range d.cooldowns {
			if d.exits[uri] == nil && until <= now.UnixNano() {
				delete(d.cooldowns, uri)
			}
		}
	}
}

func (p *PublicPool) removeDispatchExitLocked(e *dispatchExit) {
	p.removeExitSlotLocked(e)
	if e.expiry.index >= 0 {
		heap.Remove(&p.dispatch.expiries, e.expiry.index)
	}
	delete(p.dispatch.exits, e.node.URI)
}

func (p *PublicPool) advanceDispatchLocked(now time.Time) {
	pol := p.applyDispatchPolicyLocked(now)
	d := &p.dispatch
	for d.expiries.Len() > 0 && d.expiries[0].order <= now.Unix() {
		p.updateExitRankWithPolicyLocked(d.expiries[0].exit, now, pol)
	}
	for d.cooling.Len() > 0 && d.cooling[0].order <= now.UnixNano() {
		e := heap.Pop(&d.cooling).(*dispatchItem).exit
		delete(d.cooldowns, e.node.URI)
		p.addExitSlotLocked(e)
	}
}

// dispatchLocked 从就绪队列或空闲冷却队列中预留一个未被占用的出口节点。
func (p *PublicPool) dispatchLocked(now time.Time) (Node, bool) {
	res, _ := p.reserveCandidateLocked(now, nil, false)
	if res.node.URI != "" {
		p.scheduleDispatchSaveLocked()
	}
	return res.node, res.borrowed
}

func (p *PublicPool) reserveCandidateLocked(now time.Time, skipped map[string]bool, allocateLease bool) (dispatchReservation, bool) {
	p.refreshDispatchLocked(now)
	p.advanceDispatchLocked(now)
	pol := p.applyDispatchPolicyLocked(now)
	d := &p.dispatch
	explore := pol.explorationInterval > 0 && d.completions/uint64(pol.explorationInterval) > d.explored
	var popped []*dispatchExit
	restorePopped := func() {
		for _, item := range popped {
			p.addExitSlotLocked(item)
		}
	}
	for {
		var e *dispatchExit
		if explore {
			for _, ready := range d.ready {
				if len(ready) > 0 {
					e = ready[rand.IntN(len(ready))].exit
					break
				}
			}
		} else {
			for rank := len(d.ready) - 1; rank > 0; rank-- {
				if ready := d.ready[rank]; len(ready) > 0 {
					e = ready[0].exit
					break
				}
			}
			if ready := d.ready[0]; e == nil && len(ready) > 0 {
				e = ready[rand.IntN(len(ready))].exit
			}
		}
		borrowed := false
		if e == nil && pol.allowBorrowCooling && d.cooling.Len() > 0 {
			e = d.cooling[rand.IntN(d.cooling.Len())].exit
			borrowed = true
		}
		if e == nil {
			restorePopped()
			return dispatchReservation{}, len(d.exits) > 0
		}
		uri := e.node.URI
		if p.opts.ExitAllowed != nil && !p.opts.ExitAllowed(uri) {
			p.removeDispatchExitLocked(e)
			continue
		}
		if len(skipped) > 0 && skipped[uri] {
			p.removeExitSlotLocked(e)
			popped = append(popped, e)
			continue
		}
		prevUsed, hadPrevUsed := p.used[uri]
		prevClock := p.clock
		seenAt, hasHint := p.coord.remoteObserved[uri]
		hadRemoteHint := hasHint && now.Sub(seenAt) < remoteObservedHintTTL
		if explore {
			d.explored++
		}
		p.reserveDispatchNoSaveLocked(e)
		leaseID := ""
		if allocateLease {
			leaseID = p.nextLeaseIDLocked()
		}
		restorePopped()
		return dispatchReservation{
			node:          e.node,
			borrowed:      borrowed,
			usedExplore:   explore,
			prevUsed:      prevUsed,
			hadPrevUsed:   hadPrevUsed,
			prevClock:     prevClock,
			leaseID:       leaseID,
			hadRemoteHint: hadRemoteHint,
		}, len(d.exits) > 0
	}
}

func (p *PublicPool) reserveDispatchNoSaveLocked(e *dispatchExit) {
	p.removeExitSlotLocked(e)
	p.clock++
	uri := e.node.URI
	p.used[uri] = p.clock
	p.active[uri] = 1
}

func (p *PublicPool) reserveDispatchLocked(e *dispatchExit) {
	p.reserveDispatchNoSaveLocked(e)
	p.scheduleDispatchSaveLocked()
}

func (p *PublicPool) rollbackReservationLocked(res dispatchReservation) {
	uri := res.node.URI
	if uri == "" {
		return
	}
	delete(p.active, uri)
	if res.hadPrevUsed {
		p.used[uri] = res.prevUsed
	} else {
		delete(p.used, uri)
	}
	if p.clock == res.prevClock+1 {
		p.clock = res.prevClock
	}
	if res.usedExplore && p.dispatch.explored > 0 {
		p.dispatch.explored--
	}
	if e := p.dispatch.exits[uri]; e != nil {
		p.addExitSlotLocked(e)
	}
	p.dispatchNotifyLocked()
}

func (p *PublicPool) exitCooldownDuration() time.Duration {
	if p != nil && p.opts.Settings != nil {
		return config.NormalizeExpressSettings(p.opts.Settings()).ExitCooldownDuration()
	}
	return time.Duration(config.DefaultExpressExitCooldownSeconds) * time.Second
}

func (p *PublicPool) prepareReleaseDispatchLocked(uri string, used, borrowed bool, now time.Time) int64 {
	d := &p.dispatch
	nowNs := now.UnixNano()
	if used && !borrowed {
		if cooldown := p.exitCooldownDuration(); cooldown > 0 {
			until := now.Add(cooldown).UnixNano()
			if until > d.cooldowns[uri] {
				d.cooldowns[uri] = until
			}
		} else if d.cooldowns[uri] <= nowNs {
			delete(d.cooldowns, uri)
		}
	} else if d.cooldowns[uri] <= nowNs {
		delete(d.cooldowns, uri)
	}
	if until := d.cooldowns[uri]; until > nowNs {
		return until
	}
	return 0
}

func (p *PublicPool) finishReleaseDispatchLocked(uri string, now time.Time) {
	delete(p.active, uri)
	d := &p.dispatch
	if d.cooldowns[uri] <= now.UnixNano() {
		delete(d.cooldowns, uri)
	}
	if e := d.exits[uri]; e != nil {
		p.addExitSlotLocked(e)
	}
	p.dispatchNotifyLocked()
	p.scheduleDispatchSaveLocked()
}

func (p *PublicPool) releaseDispatchLocked(uri string, used, borrowed bool, now time.Time) {
	p.prepareReleaseDispatchLocked(uri, used, borrowed, now)
	p.finishReleaseDispatchLocked(uri, now)
}

func (p *PublicPool) scheduleDispatchSaveLocked() {
	if p.file == "" || !p.persistEnabled || p.coord.closed {
		return
	}
	d := &p.dispatch
	d.dirty = true
	if d.save == nil {
		d.save = time.AfterFunc(exitRefresh, p.FlushDispatch)
	}
}

func (p *PublicPool) FlushDispatch() {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	d := &p.dispatch
	if d.save != nil {
		d.save.Stop()
		d.save = nil
	}
	if !p.persistEnabled || !d.dirty || p.file == "" {
		p.mu.Unlock()
		return
	}
	now := time.Now()
	pol := p.applyDispatchPolicyLocked(now)
	state := p.stateLocked()
	state.Used = maps.Clone(state.Used)
	state.Bindings = maps.Clone(state.Bindings)
	state.Activity = maps.Clone(state.Activity)
	state.Names = maps.Clone(state.Names)
	state.Cooldowns = maps.Clone(state.Cooldowns)
	state.Successes = make(map[string][]int64, len(p.successes))
	cutoff := now.Add(-pol.successWindow).Unix()
	for uri, recent := range p.successes {
		n := len(recent)
		for n > 0 && recent[n-1] < cutoff {
			n--
		}
		if n > 0 {
			state.Successes[uri] = slices.Clone(recent[:n])
		}
	}
	d.dirty = false
	p.mu.Unlock()
	if !p.writeState(state) {
		p.mu.Lock()
		p.scheduleDispatchSaveLocked()
		p.mu.Unlock()
	}
}
