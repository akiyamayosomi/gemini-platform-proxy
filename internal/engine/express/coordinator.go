package express

import (
	crand "crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"sync"
	"time"
)

// ExitCoordinator 定义跨进程出口节点独占租约与冷却时间同步接口。
type ExitCoordinator interface {
	TryAcquireLease(uri, owner, leaseID string, nowMs, ttlMs int64) (bool, error)
	RenewOwnerLeases(owner string, nowMs, ttlMs int64) error
	ReleaseLease(uri, owner, leaseID string, cooldownUntilNs int64) error
	ReleaseOwnerLeases(owner string) error
	ActiveOccupiedURIs(excludeOwner string, nowMs int64) (map[string]bool, error)
	LoadActiveCooldowns(nowNs int64) (map[string]int64, error)
}

const (
	defaultExitLeaseTTL           = 60 * time.Second
	defaultExitLeaseRenewInterval = 20 * time.Second
	defaultCooldownSyncInterval   = time.Second
	activePeerCooldownSyncWindow  = 250 * time.Millisecond
	activePeerWindow              = time.Minute
	remoteObservedHintTTL         = 2 * time.Minute
	coordAcquirePollInterval      = 200 * time.Millisecond
	coordMaxAcquireAttempts       = 64
)

type coordState struct {
	owner         string
	leaseSeq      uint64
	leaseTTL      time.Duration
	renewInterval time.Duration
	syncInterval  time.Duration

	// syncMu serializes remote cooldown fetches outside p.mu so concurrent
	// requests never stampede SQLite or hold p.mu across I/O.
	syncMu     sync.Mutex
	lastSync   time.Time
	peerSeenAt time.Time

	// Guarded by p.mu.
	remoteObserved map[string]time.Time
	closed         bool

	stopCh    chan struct{}
	renewDone chan struct{}
	closeOnce sync.Once
}

type dispatchReservation struct {
	node          Node
	borrowed      bool
	usedExplore   bool
	prevUsed      uint64
	hadPrevUsed   bool
	prevClock     uint64
	leaseID       string
	hadRemoteHint bool
}

type pendingLeaseRelease struct {
	uri             string
	leaseID         string
	cooldownUntilNs int64
	now             time.Time
}

func generateCoordinatorOwner() string {
	var buf [8]byte
	if _, err := crand.Read(buf[:]); err == nil {
		return fmt.Sprintf("gpp-%d-%s", os.Getpid(), hex.EncodeToString(buf[:]))
	}
	return fmt.Sprintf("gpp-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func (p *PublicPool) initCoordinator(leaseTTL, renewInterval, syncInterval time.Duration) {
	if leaseTTL <= 0 {
		leaseTTL = defaultExitLeaseTTL
	}
	if renewInterval <= 0 {
		renewInterval = defaultExitLeaseRenewInterval
	}
	if syncInterval < 0 {
		syncInterval = defaultCooldownSyncInterval
	}
	p.coord.leaseTTL = leaseTTL
	p.coord.renewInterval = renewInterval
	p.coord.syncInterval = syncInterval
	p.coord.remoteObserved = make(map[string]time.Time)
	if p.opts.Coordinator == nil {
		return
	}
	owner := p.opts.CoordinatorOwner
	if owner == "" {
		owner = generateCoordinatorOwner()
	}
	p.coord.owner = owner
	p.startCoordinatorRenewer()
}

func (p *PublicPool) startCoordinatorRenewer() {
	if p.opts.Coordinator == nil {
		return
	}
	p.coord.stopCh = make(chan struct{})
	p.coord.renewDone = make(chan struct{})
	interval := p.coord.renewInterval
	if interval <= 0 {
		interval = defaultExitLeaseRenewInterval
	}
	ttlMs := p.coordLeaseTTLMs()
	owner := p.coord.owner
	coord := p.opts.Coordinator
	go func() {
		defer close(p.coord.renewDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.coord.stopCh:
				return
			case <-ticker.C:
				_ = coord.RenewOwnerLeases(owner, time.Now().UnixMilli(), ttlMs)
			}
		}
	}()
}

func (p *PublicPool) coordLeaseTTLMs() int64 {
	ttl := p.coord.leaseTTL
	if ttl <= 0 {
		ttl = defaultExitLeaseTTL
	}
	return ttl.Milliseconds()
}

func (p *PublicPool) nextLeaseIDLocked() string {
	p.coord.leaseSeq++
	return fmt.Sprintf("%s-%d", p.coord.owner, p.coord.leaseSeq)
}

func (p *PublicPool) noteRemotePeerSeen(now time.Time) {
	p.coord.syncMu.Lock()
	if now.After(p.coord.peerSeenAt) {
		p.coord.peerSeenAt = now
	}
	p.coord.syncMu.Unlock()
}

func (p *PublicPool) recordRemoteObserved(uris []string, now time.Time) {
	if len(uris) == 0 {
		return
	}
	p.mu.Lock()
	for _, uri := range uris {
		if uri != "" {
			p.coord.remoteObserved[uri] = now
		}
	}
	p.mu.Unlock()
}

// syncRemoteCooldowns 从协调器拉取活跃冷却记录并按较大截止时间合并到本地状态。
func (p *PublicPool) syncRemoteCooldowns(now time.Time, force bool) bool {
	if p.opts.Coordinator == nil {
		return false
	}
	p.coord.syncMu.Lock()
	defer p.coord.syncMu.Unlock()

	window := p.coord.syncInterval
	if window < 0 {
		window = 0
	}
	if !p.coord.peerSeenAt.IsZero() && now.Sub(p.coord.peerSeenAt) < activePeerWindow && window > activePeerCooldownSyncWindow {
		window = activePeerCooldownSyncWindow
	}
	if !force && !p.coord.lastSync.IsZero() && now.Sub(p.coord.lastSync) < window {
		return false
	}
	remote, err := p.opts.Coordinator.LoadActiveCooldowns(now.UnixNano())
	if err != nil {
		return false
	}
	syncNow := time.Now()
	p.mu.Lock()
	for uri, until := range remote {
		p.mergeCooldownLocked(uri, until, syncNow)
	}
	// Prune stale remote-occupancy hints while holding p.mu.
	for uri, seenAt := range p.coord.remoteObserved {
		if syncNow.Sub(seenAt) >= remoteObservedHintTTL {
			delete(p.coord.remoteObserved, uri)
		}
	}
	p.mu.Unlock()
	p.coord.lastSync = syncNow
	return true
}

// dispatchAcquire 为单次请求路由预留独占出口节点；未注入协调器时走进程内内存分配。
func (p *PublicPool) dispatchAcquire(now time.Time) (Node, bool, string, <-chan struct{}, bool) {
	if p.opts.Coordinator == nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.coord.closed {
			return Node{}, false, "", nil, false
		}
		node, borrowed := p.dispatchLocked(now)
		if node.URI != "" || len(p.dispatch.exits) == 0 {
			return node, borrowed, "", nil, false
		}
		if p.dispatch.changed == nil {
			p.dispatch.changed = make(chan struct{})
		}
		return Node{}, false, "", p.dispatch.changed, false
	}

	synced := p.syncRemoteCooldowns(now, false)
	var skipped map[string]bool
	fetchedOccupied := false
	remoteContended := false
	ttlMs := p.coordLeaseTTLMs()

	for attempt := 0; attempt < coordMaxAcquireAttempts; attempt++ {
		if attempt > 0 {
			now = time.Now()
		}
		p.mu.Lock()
		if p.coord.closed {
			p.mu.Unlock()
			return Node{}, false, "", nil, false
		}
		res, hasExits := p.reserveCandidateLocked(now, skipped, true)
		if res.node.URI == "" {
			if !hasExits {
				p.mu.Unlock()
				return Node{}, false, "", nil, false
			}
			if p.dispatch.changed == nil {
				p.dispatch.changed = make(chan struct{})
			}
			wait := p.dispatch.changed
			p.mu.Unlock()
			return Node{}, false, "", wait, remoteContended
		}
		p.mu.Unlock()

		// If this candidate was recently observed occupied by a peer and we
		// skipped remote cooldown sync due to throttling, refresh cooldowns once
		// before claiming it so a freshly cooled peer exit is not picked first.
		if res.hadRemoteHint && !synced {
			p.mu.Lock()
			p.rollbackReservationLocked(res)
			delete(p.coord.remoteObserved, res.node.URI)
			p.mu.Unlock()
			synced = p.syncRemoteCooldowns(time.Now(), true)
			continue
		}

		ok, err := p.opts.Coordinator.TryAcquireLease(res.node.URI, p.coord.owner, res.leaseID, now.UnixMilli(), ttlMs)
		if err == nil && ok {
			p.mu.Lock()
			if p.coord.closed {
				p.rollbackReservationLocked(res)
				p.mu.Unlock()
				_ = p.opts.Coordinator.ReleaseLease(res.node.URI, p.coord.owner, res.leaseID, 0)
				return Node{}, false, "", nil, false
			}
			delete(p.coord.remoteObserved, res.node.URI)
			p.scheduleDispatchSaveLocked()
			p.mu.Unlock()
			return res.node, res.borrowed, res.leaseID, nil, false
		}

		// Acquire failed (remote contention or transient coordinator error):
		// roll back the local reservation immediately.
		p.mu.Lock()
		p.rollbackReservationLocked(res)
		p.mu.Unlock()

		if err != nil {
			p.mu.Lock()
			if len(p.dispatch.exits) == 0 {
				p.mu.Unlock()
				return Node{}, false, "", nil, false
			}
			if p.dispatch.changed == nil {
				p.dispatch.changed = make(chan struct{})
			}
			wait := p.dispatch.changed
			p.mu.Unlock()
			return Node{}, false, "", wait, true
		}

		// Contended by another process: skip this URI, batch-fetch peer
		// occupancy once, and force-refresh remote cooldowns.
		remoteContended = true
		p.noteRemotePeerSeen(now)
		if skipped == nil {
			skipped = make(map[string]bool)
		}
		skipped[res.node.URI] = true
		observed := []string{res.node.URI}
		if !fetchedOccupied {
			fetchedOccupied = true
			if occ, occErr := p.opts.Coordinator.ActiveOccupiedURIs(p.coord.owner, now.UnixMilli()); occErr == nil {
				for uri := range occ {
					skipped[uri] = true
					observed = append(observed, uri)
				}
			}
		}
		p.recordRemoteObserved(observed, now)
		synced = p.syncRemoteCooldowns(time.Now(), true) || synced
	}

	p.mu.Lock()
	if len(p.dispatch.exits) == 0 {
		p.mu.Unlock()
		return Node{}, false, "", nil, false
	}
	if p.dispatch.changed == nil {
		p.dispatch.changed = make(chan struct{})
	}
	wait := p.dispatch.changed
	p.mu.Unlock()
	return Node{}, false, "", wait, true
}

// completeCoordinatorRelease 先在锁外释放协调器租约，再归还本地活跃槽位与调度堆。
func (p *PublicPool) completeCoordinatorRelease(rel pendingLeaseRelease) {
	if rel.uri == "" {
		return
	}
	if p.opts.Coordinator != nil && rel.leaseID != "" {
		_ = p.opts.Coordinator.ReleaseLease(rel.uri, p.coord.owner, rel.leaseID, rel.cooldownUntilNs)
	}
	p.mu.Lock()
	p.finishReleaseDispatchLocked(rel.uri, rel.now)
	p.mu.Unlock()
}

// Close 停止后台续期与持久化定时器，在启用持久化时刷盘，并释放本池持有的全部协调器租约。
func (p *PublicPool) Close() {
	p.coord.closeOnce.Do(func() {
		if p.coord.stopCh != nil {
			close(p.coord.stopCh)
			if p.coord.renewDone != nil {
				<-p.coord.renewDone
			}
		}
		// Flush while persistence is still in its caller-configured state:
		// active pools persist their final snapshot; standby/draining pools do not.
		p.FlushDispatch()

		p.persistMu.Lock()
		p.mu.Lock()
		p.coord.closed = true
		p.persistEnabled = false
		if p.dispatch.save != nil {
			p.dispatch.save.Stop()
			p.dispatch.save = nil
		}
		p.dispatchNotifyLocked()
		p.mu.Unlock()
		p.persistMu.Unlock()

		if p.opts.Coordinator != nil {
			_ = p.opts.Coordinator.ReleaseOwnerLeases(p.coord.owner)
		}
		if p.sharedRoutes != nil {
			p.sharedRoutes.close()
		}
		if p.directPool != nil && p.directPool != p {
			p.directPool.Close()
		}
	})
}
