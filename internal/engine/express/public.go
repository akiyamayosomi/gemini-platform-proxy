package express

import (
	"cmp"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// PublicPool 管理公开与共享请求的出口节点调度、租约与状态持久化。
type PublicPool struct {
	mu             sync.Mutex
	persistMu      sync.Mutex
	opts           Options
	file           string
	persistEnabled bool
	bindings       map[string]string
	names          map[string]string
	used           map[string]uint64
	active         map[string]int
	activity       map[string]uint64
	requestViews   map[string]requestRouteView
	clock          uint64
	dispatch       exitDispatch
	successes      map[string][]int64
	coord          coordState
	sharedRoutes   *routePool
	directOnce     sync.Once
	directPool     *PublicPool
}

type publicPoolState struct {
	ExplorationInterval int                `json:"exploration_interval"`
	Bindings            map[string]string  `json:"bindings"`
	Used                map[string]uint64  `json:"used"`
	Activity            map[string]uint64  `json:"activity"`
	Clock               uint64             `json:"clock"`
	Names               map[string]string  `json:"names"`
	Cooldowns           map[string]int64   `json:"cooldowns"`
	Completions         uint64             `json:"completions"`
	Explored            uint64             `json:"explored"`
	Successes           map[string][]int64 `json:"successes,omitempty"`
}

func readPersistedState(file string) (publicPoolState, map[string]string, bool, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return publicPoolState{}, nil, false, err
	}
	saved := publicPoolState{
		Bindings:  nil,
		Names:     map[string]string{},
		Used:      map[string]uint64{},
		Activity:  map[string]uint64{},
		Cooldowns: map[string]int64{},
		Successes: map[string][]int64{},
	}
	if err := json.Unmarshal(b, &saved); err == nil && saved.Bindings != nil {
		if saved.Names == nil {
			saved.Names = map[string]string{}
		}
		if saved.Used == nil {
			saved.Used = map[string]uint64{}
		}
		if saved.Activity == nil {
			saved.Activity = map[string]uint64{}
		}
		if saved.Cooldowns == nil {
			saved.Cooldowns = map[string]int64{}
		}
		if saved.Successes == nil {
			saved.Successes = map[string][]int64{}
		}
		return saved, nil, true, nil
	}
	var legacy map[string]string
	if err := json.Unmarshal(b, &legacy); err == nil {
		return publicPoolState{}, legacy, false, nil
	} else {
		return publicPoolState{}, nil, false, err
	}
}

func NewPublicPool(opts Options, file string) *PublicPool {
	return newPublicPoolWithCoordTiming(opts, file, defaultExitLeaseTTL, defaultExitLeaseRenewInterval, defaultCooldownSyncInterval)
}

func newPublicPoolWithCoordTiming(opts Options, file string, leaseTTL, renewInterval, syncInterval time.Duration) *PublicPool {
	sharedRoutes := newRoutePool(defaultMaxRoutePoolSize)
	origBlock := opts.BlockExit
	opts.BlockExit = func(uri string) {
		sharedRoutes.evictNode(uri)
		if origBlock != nil {
			origBlock(uri)
		}
	}
	origDisable := opts.DisableExit
	opts.DisableExit = func(uri string) {
		sharedRoutes.evictNode(uri)
		if origDisable != nil {
			origDisable(uri)
		}
	}
	if origRecordTLS := opts.RecordTLSHandshake; origRecordTLS != nil {
		opts.RecordTLSHandshake = func(uri string, success bool) {
			origRecordTLS(uri, success)
			if !success && opts.ExitAllowed != nil && !opts.ExitAllowed(uri) {
				sharedRoutes.evictNode(uri)
			}
		}
	}
	p := &PublicPool{
		opts:           opts,
		file:           file,
		persistEnabled: true,
		bindings:       map[string]string{},
		names:          map[string]string{},
		used:           map[string]uint64{},
		active:         map[string]int{},
		activity:       map[string]uint64{},
		successes:      map[string][]int64{},
		sharedRoutes:   sharedRoutes,
	}
	p.dispatch.exits = make(map[string]*dispatchExit)
	p.dispatch.cooldowns = make(map[string]int64)
	pol := p.currentDispatchPolicy()
	p.dispatch.policy = pol
	if file != "" {
		if saved, legacy, isFull, err := readPersistedState(file); err == nil {
			if isFull {
				p.bindings = saved.Bindings
				p.names = saved.Names
				p.clock = saved.Clock
				p.used = saved.Used
				p.activity = saved.Activity
				p.dispatch.cooldowns = saved.Cooldowns
				p.dispatch.completions = saved.Completions
				p.dispatch.explored = saved.Explored
				if pol.explorationInterval <= 0 {
					p.dispatch.explored = 0
				} else if saved.ExplorationInterval != pol.explorationInterval {
					p.dispatch.explored = p.dispatch.completions / uint64(pol.explorationInterval)
				}
				p.successes = saved.Successes
			} else if legacy != nil {
				p.bindings = legacy
			}
		}
	}
	p.initCoordinator(leaseTTL, renewInterval, syncInterval)
	return p
}

// IsDirect 返回当前连接池是否为直连模式。
func (p *PublicPool) IsDirect() bool {
	return p != nil && p.opts.Direct
}

// DirectPool 返回共享同一上游配置但使用直连模式的伴生 PublicPool。
func (p *PublicPool) DirectPool() *PublicPool {
	if p == nil {
		return nil
	}
	if p.opts.Direct {
		return p
	}
	p.directOnce.Do(func() {
		directOpts := p.opts
		directOpts.Direct = true
		directOpts.Dialer = nil
		directOpts.Nodes = nil
		directOpts.ExitAllowed = nil
		directOpts.BlockExit = nil
		directOpts.DisableExit = nil
		directOpts.RecordTLSHandshake = nil
		directOpts.Coordinator = nil
		directOpts.CoordinatorOwner = ""
		dp := NewPublicPool(directOpts, "")
		dp.SetPersistenceEnabled(false)
		p.directPool = dp
	})
	return p.directPool
}

// SetPersistenceEnabled 控制是否将路由调度状态写入磁盘快照文件。
func (p *PublicPool) SetPersistenceEnabled(enabled bool) {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.coord.closed {
		p.persistEnabled = false
		if p.dispatch.save != nil {
			p.dispatch.save.Stop()
			p.dispatch.save = nil
		}
		return
	}
	p.persistEnabled = enabled
	if !enabled && p.dispatch.save != nil {
		p.dispatch.save.Stop()
		p.dispatch.save = nil
	}
}

// ReloadPersistedState 重新读取磁盘路由快照并同步协调器冷却记录，合并至当前内存状态。
func (p *PublicPool) ReloadPersistedState() error {
	if p.opts.Coordinator != nil {
		p.syncRemoteCooldowns(time.Now(), true)
	}
	if p.file == "" {
		return nil
	}
	p.persistMu.Lock()
	defer p.persistMu.Unlock()

	saved, legacy, isFull, err := readPersistedState(p.file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	pol := p.applyDispatchPolicyLocked(now)
	if !isFull {
		maps.Copy(p.bindings, legacy)
		return nil
	}
	maps.Copy(p.bindings, saved.Bindings)
	maps.Copy(p.names, saved.Names)
	for uri, u := range saved.Used {
		if u > p.used[uri] {
			p.used[uri] = u
			if e := p.dispatch.exits[uri]; e != nil && e.slot.index >= 0 && p.dispatch.cooldowns[uri] == 0 {
				e.slot.order = int64(u)
				heap.Fix(&p.dispatch.ready[e.rank], e.slot.index)
			}
		}
	}
	for proj, a := range saved.Activity {
		if a > p.activity[proj] {
			p.activity[proj] = a
		}
	}
	if saved.Clock > p.clock {
		p.clock = saved.Clock
	}
	if saved.Completions > p.dispatch.completions {
		p.dispatch.completions = saved.Completions
	}
	if pol.explorationInterval <= 0 {
		p.dispatch.explored = 0
	} else {
		interval := uint64(pol.explorationInterval)
		savedExplored := saved.Explored
		if saved.ExplorationInterval != pol.explorationInterval {
			savedExplored = saved.Completions / interval
		}
		if savedExplored > p.dispatch.explored {
			p.dispatch.explored = savedExplored
		}
		if saved.ExplorationInterval != pol.explorationInterval {
			if minExplored := p.dispatch.completions / interval; p.dispatch.explored < minExplored {
				p.dispatch.explored = minExplored
			}
		}
	}
	if len(saved.Successes) > 0 {
		p.mergeSuccessHistoryLocked(saved.Successes)
		for uri := range saved.Successes {
			if e := p.dispatch.exits[uri]; e != nil {
				p.updateExitRankWithPolicyLocked(e, now, pol)
			}
		}
	}
	for uri, until := range saved.Cooldowns {
		p.mergeCooldownLocked(uri, until, now)
	}
	p.advanceDispatchLocked(now)
	return nil
}

func (p *PublicPool) AvailableCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshDispatchLocked(time.Now())
	return len(p.dispatch.exits)
}

func (p *PublicPool) stateLocked() publicPoolState {
	interval := p.currentDispatchPolicy().explorationInterval
	return publicPoolState{ExplorationInterval: interval, Bindings: p.bindings, Names: p.names, Used: p.used, Activity: p.activity,
		Clock: p.clock, Cooldowns: p.dispatch.cooldowns, Completions: p.dispatch.completions, Explored: p.dispatch.explored, Successes: p.successes}
}

func (p *PublicPool) writeState(state publicPoolState) bool {
	if p.file == "" {
		return false
	}
	b, err := json.Marshal(state)
	if err != nil {
		return false
	}
	dir := filepath.Dir(p.file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".public-project-routes-*.tmp")
	if err != nil {
		return false
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return false
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return false
	}
	if err := f.Close(); err != nil {
		return false
	}
	if err := os.Rename(tmp, p.file); err != nil {
		return false
	}
	ok = true
	return true
}

type ProjectDiscovery struct {
	Supplied   string `json:"supplied_project"`
	Discovered string `json:"discovered_project"`
	Effective  string `json:"effective_project"`
	Status     int    `json:"status"`
	Corrected  bool   `json:"corrected"`
}

func (p *PublicPool) Projects() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []map[string]any{}
	now := time.Now()
	for id, v := range p.requestViews {
		if !v.active && now.Sub(v.at) >= time.Hour {
			delete(p.requestViews, id)
			continue
		}
		active := 0
		if v.active {
			active = 1
		}
		out = append(out, map[string]any{"request_id": id, "project_id": v.user, "node_name": v.node.Name, "active": active, "at": v.at.UnixNano()})
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return cmp.Compare(b["at"].(int64), a["at"].(int64))
	})
	return out
}

type PublicSession struct {
	mu                   sync.Mutex
	pool                 *PublicPool
	service              *Service
	project              string
	node                 Node
	streak               int
	fallback             bool
	discoveries          []ProjectDiscovery
	supplied             string
	closed               bool
	attempts, rateLimits int
	requestRoute         *RequestRoute
}

func (p *PublicPool) NewRequestSession(project string, route *RequestRoute) *PublicSession {
	s := &PublicSession{pool: p, project: project, supplied: project, requestRoute: route}
	opts := p.opts
	opts.Coordinator = nil
	opts.CoordinatorOwner = ""
	baseSettings := opts.Settings
	opts.Settings = func() config.ExpressSettings { c := baseSettings(); c.Enabled = true; return c }
	if opts.Direct {
		opts.Nodes = nil
		s.node = Node{URI: DirectNodeURI, Name: "直连"}
	} else {
		opts.Nodes = func() []Node {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.node.URI == "" || (opts.ExitAllowed != nil && !opts.ExitAllowed(s.node.URI)) {
				return nil
			}
			return []Node{s.node}
		}
	}
	s.service = newServiceWithPool(opts, p.sharedRoutes, false)
	return s
}

type PublicImmediateRetry struct{ error }

func (e *PublicImmediateRetry) Unwrap() error { return e.error }
func IsPublicImmediateRetry(err error) bool {
	var value *PublicImmediateRetry
	return errors.As(err, &value)
}
func RedactPublicFailure(err error, redact func(string) string) error {
	var upstream *UpstreamError
	if !errors.As(err, &upstream) {
		return err
	}
	copy := *upstream
	copy.Body = []byte(redact(string(copy.Body)))
	if IsPublicImmediateRetry(err) {
		return &PublicImmediateRetry{&copy}
	}
	if IsPublicTerminal(err) {
		return &PublicTerminalError{&copy}
	}
	return &copy
}
func (s *PublicSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.service.Close()
}
func (s *PublicSession) Discoveries() []ProjectDiscovery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ProjectDiscovery(nil), s.discoveries...)
}
func (s *PublicSession) EffectiveProject() string { s.mu.Lock(); defer s.mu.Unlock(); return s.project }
func (s *PublicSession) rotate() {
	if s.closed {
		return
	}
	if s.requestRoute != nil {
		s.node, s.streak = s.requestRoute.rotate(s.node.URI)
	}
}
func (s *PublicSession) SwitchIfCurrent(_ string, previous string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node.URI == previous {
		s.rotate()
	} else if s.requestRoute != nil {
		s.requestRoute.rotate(previous)
	}
	return nil
}

type PublicTerminalError struct{ error }

func (e *PublicTerminalError) Unwrap() error { return e.error }
func IsPublicTerminal(err error) bool {
	var terminal *PublicTerminalError
	return errors.As(err, &terminal)
}
func (s *PublicSession) Open(ctx context.Context, req Request) (*http.Response, Node, error) {
	resuming := req.ResumeOn.URI != "" || req.ContinuationSegment > 0
	// Only the private request goroutine calls Open; administration reads copies.
	original, err := ResolveTarget(req.Path, "")
	if err != nil {
		return nil, Node{}, err
	}
	parentID := req.ProgressRequestID
	if parentID == "" {
		parentID = req.RequestID
	}
	start := req.OnStart
	req.OnStart = func(node Node) {
		s.mu.Lock()
		s.attempts++
		streak, effective := s.streak, s.project
		s.mu.Unlock()
		if s.requestRoute != nil {
			s.requestRoute.observe(node)
		}
		proto := transport.SafeProtocolOf(node.URI, nil)
		stats.UpdateReq(parentID, func(a *stats.ActiveRequest) {
			a.ExpressNode429 = streak
			a.ExpressProject = effective
			a.NodeName = "[Express] " + node.Name
			if proto != "" {
				a.NodeProtocol = proto
			}
			a.Status = "Express 等待上游响应"
			if req.ContinuationSegment > 0 {
				a.ContinuationTriggered = true
				if req.ContinuationSegment > a.ContinuationSegments {
					a.ContinuationSegments = req.ContinuationSegment
				}
			}
		})
		if start != nil {
			start(node)
		}
	}
	preferOriginal := req.ResumeOn.URI != ""
	for {
		var project string
		if s.pool.opts.Direct {
			s.mu.Lock()
			s.node = Node{URI: DirectNodeURI, Name: "直连"}
			project = s.project
			s.mu.Unlock()
		} else if !preferOriginal {
			var selected Node
			var streakBefore int
			if s.requestRoute != nil {
				var err error
				selected, streakBefore, err = s.requestRoute.acquire(ctx)
				if err != nil {
					return nil, Node{}, err
				}
			}
			s.mu.Lock()
			if s.requestRoute != nil {
				s.node, s.streak = selected, streakBefore
			}
			project = s.project
			missing := s.node.URI == ""
			if !missing && s.pool.opts.ExitAllowed != nil && !s.pool.opts.ExitAllowed(s.node.URI) {
				s.rotate()
				if s.requestRoute != nil {
					s.mu.Unlock()
					continue
				}
				missing = s.node.URI == ""
			}
			s.mu.Unlock()
			if missing {
				return nil, Node{}, &PublicTerminalError{upstreamFailure(503, []byte(`{"error":{"code":503,"message":"没有可用的出口代理节点"}}`), "")}
			}
		} else {
			s.mu.Lock()
			project = s.project
			s.mu.Unlock()
		}
		attemptReq := req
		effectiveLocation := original.Location
		if !resuming || original.ProjectID == "" {
			location := req.UpstreamLocation
			if location == "" {
				location = config.NormalizeExpressSettings(s.pool.opts.Settings()).Location
			}
			if spec, _ := config.ResolveModelSpec(original.Model); spec.GlobalEndpointOnly {
				location = "global"
			}
			effectiveLocation = location
			attemptReq.Path = fmt.Sprintf("%s/projects/%s/locations/%s/publishers/google/models/%s:%s", original.Version, project, location, original.Model, original.Action)
		} else if spec, _ := config.ResolveModelSpec(original.Model); spec.GlobalEndpointOnly && original.Location != "" && original.Location != "global" {
			effectiveLocation = "global"
			attemptReq.Path = fmt.Sprintf("%s/projects/%s/locations/global/publishers/google/models/%s:%s", original.Version, original.ProjectID, original.Model, original.Action)
		}
		if effectiveLocation != "" {
			stats.UpdateReq(parentID, func(a *stats.ActiveRequest) {
				a.ExpressLocation = effectiveLocation
			})
		}
		resp, node, err := s.service.Open(ctx, attemptReq)
		if err == nil {
			stats.UpdateReq(parentID, func(a *stats.ActiveRequest) {
				a.ExpressHTTPStatus = resp.StatusCode
				a.Status = "Express 接收上游输出"
			})
			return resp, node, nil
		}
		var up *UpstreamError
		if !errors.As(err, &up) {
			// 客户端主动取消时不轮换节点；超时等其他传输错误正常触发节点切换。
			if !errors.Is(context.Cause(ctx), context.Canceled) {
				_ = s.SwitchIfCurrent(project, node.URI)
			}
			return nil, node, err
		}
		failure := s.responseFailure(req, node, up, !resuming)
		return nil, node, failure
	}
}

// responseFailure 统一处理 HTTP 错误响应与流内错误帧的项目号修正、429 计数与出口轮换。
func (s *PublicSession) responseFailure(req Request, node Node, up *UpstreamError, allowCorrection bool) error {
	parentID := req.ProgressRequestID
	if parentID == "" {
		parentID = req.RequestID
	}
	resuming := !allowCorrection || req.ResumeOn.URI != "" || req.ContinuationSegment > 0
	preferOriginal := req.ResumeOn.URI != ""
	s.mu.Lock()
	discovered := ""
	if !resuming {
		discovered = ExtractProjectID(up.Body)
	}
	correction := !resuming && up.Status == 404 && discovered != "" && discovered != s.project && !s.fallback
	if discovered != "" {
		if correction {
			s.project = discovered
			s.fallback = true
		}
		item := ProjectDiscovery{Supplied: s.supplied, Discovered: discovered, Effective: s.project, Status: up.Status, Corrected: correction}
		exists := false
		for _, old := range s.discoveries {
			if old == item {
				exists = true
				break
			}
		}
		if !exists && len(s.discoveries) < 16 {
			s.discoveries = append(s.discoveries, item)
		}
	}
	if up.Status == 429 {
		s.rateLimits++
		if s.requestRoute != nil {
			rotated, nextStreak := s.requestRoute.rateLimit(node.URI)
			if !preferOriginal || s.node.URI == node.URI {
				s.node, s.streak = rotated, nextStreak
			}
		}
	} else if !preferOriginal || s.node.URI == node.URI {
		s.rotate()
	} else if s.requestRoute != nil {
		s.requestRoute.rotate(node.URI)
	}
	streak := s.streak
	s.mu.Unlock()
	stats.UpdateReq(parentID, func(a *stats.ActiveRequest) {
		a.ExpressNode429 = streak
		a.ExpressHTTPStatus = up.Status
		a.Status = fmt.Sprintf("Express HTTP %d，等待重试", up.Status)
	})
	if correction {
		return &PublicImmediateRetry{up}
	}
	if classifyFailure(up.Status, up.Body) == returnFailure || up.Status == 404 {
		return &PublicTerminalError{up}
	}
	return up
}

// ObserveResponseFailure 处理从 HTTP 2xx 响应流中解析出的上游错误信封。
func (s *PublicSession) ObserveResponseFailure(req Request, node Node, response *http.Response, failure error, elapsed time.Duration, allowCorrection bool) error {
	var up *UpstreamError
	if !errors.As(failure, &up) {
		return failure
	}
	logicalResponse := &http.Response{}
	if response != nil {
		*logicalResponse = *response
	}
	logicalResponse.StatusCode = up.Status
	s.service.observeExitFailure(node, logicalResponse, up.Body, nil, elapsed)
	err := s.responseFailure(req, node, up, allowCorrection)
	if req.OnAttempt != nil {
		s.mu.Lock()
		streak := s.streak
		s.mu.Unlock()
		req.OnAttempt(node, up.Status, streak)
	}
	return err
}

func (s *PublicSession) ObserveBody429(previous string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.node.URI != previous {
		return s.streak
	}
	if s.requestRoute != nil {
		s.node, s.streak = s.requestRoute.rateLimit(previous)
	}
	return s.streak
}
func (s *PublicSession) QuarantineExit(node Node) {
	s.service.QuarantineExit(node)
}

func (s *PublicSession) ObserveUpstreamStatus(node Node, status int, elapsed time.Duration) {
	s.service.ObserveUpstreamStatus(node, status, elapsed)
}

func (s *PublicSession) ConfirmSuccess(previous string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node.URI == previous {
		s.streak = 0
		if s.requestRoute != nil {
			s.requestRoute.reset429(previous)
		}
	}
}
