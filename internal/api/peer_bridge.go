package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// PeerRole 表示当前进程在蓝绿架构中的运行角色。
type PeerRole string

const (
	RoleActive   PeerRole = "active"
	RoleStandby  PeerRole = "standby"
	RoleDraining PeerRole = "draining"
)

const (
	internalPeerTokenHeader       = "X-Vertex-Internal-Token"
	internalPeerTokenFile         = ".internal_peer_token"
	internalPeerHealthPath        = "/api/internal/peer/health"
	internalPeerStatePath         = "/api/internal/peer/state"
	internalPeerStopPath          = "/api/internal/peer/stop"
	internalPeerAbsorbWinnersPath = "/api/internal/peer/absorb-winners"
	internalPeerPromotePath       = "/api/internal/peer/promote"
	internalPeerHandoverPath      = "/api/internal/peer/handover"

	defaultMaxDrainSeconds = 1800
	peerStateHTTPTimeout   = 300 * time.Millisecond
	peerStopHTTPTimeout    = 1500 * time.Millisecond
	peerTransferTimeout    = 3 * time.Second
	peerStateCacheTTL      = 500 * time.Millisecond
	peerUnreachableLimit   = 3
	maxPeerResponseBytes   = 8 << 20
)

// PeerOptions 配置蓝绿槽位身份、初始角色与生命周期切换回调。
type PeerOptions struct {
	Slot       string
	Role       PeerRole
	Version    string
	OnPromote  func(drainingPeer string) error
	OnHandover func(peerURL string, maxDrainSeconds int)

	// 以下可选字段主要用于单进程双实例端到端测试注入隔离的本地状态与 HTTP 客户端；
	// 生产环境保持 nil，默认直连 stats 包全局接口与内置 HTTP 连接池。
	HTTPClient         *http.Client
	LocalActive        func() []stats.ActiveRequest
	LocalPublic        func() []stats.ActiveRequest
	LocalWinners       func() []stats.RecentWinner
	LocalActiveCount   func() int
	LocalCancelReq     func(reqID string) bool
	LocalAbsorbWinners func(items []stats.RecentWinner)
}

type peerStateSnapshot struct {
	OK           bool                  `json:"ok"`
	Slot         string                `json:"slot"`
	Role         PeerRole              `json:"role"`
	Draining     bool                  `json:"draining"`
	Active       []stats.ActiveRequest `json:"active"`
	PublicActive []stats.ActiveRequest `json:"public_active"`
	Winners      []stats.RecentWinner  `json:"winners"`
	ActiveCount  int                   `json:"active_count"`
	OutputCount  int                   `json:"output_count"`
}

// PeerBridge 负责蓝绿双槽位之间的角色状态机、内部安全控制面、
// 跨进程在途/胜者状态汇总、停止指令转发与退出前胜者移交。
type PeerBridge struct {
	adminBase string
	cfg       config.ConfigProvider
	update    *updateDrain

	transitionMu sync.Mutex

	mu              sync.RWMutex
	slot            string
	role            PeerRole
	version         string
	peerURL         string
	drainingPeer    string
	maxDrainSeconds int
	handoverStarted bool
	onPromote       func(drainingPeer string) error
	onHandover      func(peerURL string, maxDrainSeconds int)
	onStateChange   func()

	httpClient         *http.Client
	localActiveFn      func() []stats.ActiveRequest
	localPublicFn      func() []stats.ActiveRequest
	localWinnersFn     func() []stats.RecentWinner
	localActiveCountFn func() int
	localCancelReqFn   func(reqID string) bool
	localAbsorbWinFn   func(items []stats.RecentWinner)

	tokenMu    sync.Mutex
	tokenPath  string
	tokenMtime time.Time
	tokenValue string

	fetchMu          sync.Mutex
	cacheMu          sync.Mutex
	cachedPeerURL    string
	cachedState      *peerStateSnapshot
	cachedAt         time.Time
	unreachableCount int
}

func newPeerBridge(adminBase string, cfg config.ConfigProvider, update *updateDrain) *PeerBridge {
	return &PeerBridge{
		adminBase: adminBase,
		cfg:       cfg,
		update:    update,
		role:      RoleActive,
		httpClient: &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     30 * time.Second,
			},
		},
	}
}

// Configure 更新槽位身份、角色与回调钩子（应在服务对外接流前调用）。
func (pb *PeerBridge) Configure(opts PeerOptions) {
	pb.transitionMu.Lock()
	defer pb.transitionMu.Unlock()

	pb.mu.Lock()
	defer pb.mu.Unlock()
	pb.slot = strings.TrimSpace(opts.Slot)
	switch opts.Role {
	case RoleActive, RoleStandby, RoleDraining:
		pb.role = opts.Role
	default:
		pb.role = RoleActive
	}
	if opts.Version != "" {
		pb.version = opts.Version
	}
	pb.onPromote = opts.OnPromote
	pb.onHandover = opts.OnHandover
	if opts.HTTPClient != nil {
		pb.httpClient = opts.HTTPClient
	}
	pb.localActiveFn = opts.LocalActive
	pb.localPublicFn = opts.LocalPublic
	pb.localWinnersFn = opts.LocalWinners
	pb.localActiveCountFn = opts.LocalActiveCount
	pb.localCancelReqFn = opts.LocalCancelReq
	pb.localAbsorbWinFn = opts.LocalAbsorbWinners
}

// Role 返回当前实例的蓝绿角色。
func (pb *PeerBridge) Role() PeerRole {
	if pb == nil {
		return RoleActive
	}
	pb.mu.RLock()
	defer pb.mu.RUnlock()
	return pb.role
}

// Slot 返回当前实例的槽位标识。
func (pb *PeerBridge) Slot() string {
	if pb == nil {
		return ""
	}
	pb.mu.RLock()
	defer pb.mu.RUnlock()
	return pb.slot
}

// Version 返回当前实例的构建版本。
func (pb *PeerBridge) Version() string {
	if pb == nil {
		return ""
	}
	pb.mu.RLock()
	defer pb.mu.RUnlock()
	return pb.version
}

// DrainingPeer 返回当前关联的旧排干槽位地址（未关联时为空）。
func (pb *PeerBridge) DrainingPeer() string {
	if pb == nil {
		return ""
	}
	pb.mu.RLock()
	defer pb.mu.RUnlock()
	return pb.drainingPeer
}

// PeerURL 返回 handover 时记录的新槽位目标地址（可能后于 SIGUSR2 由 HTTP handover 补传）。
func (pb *PeerBridge) PeerURL() string {
	if pb == nil {
		return ""
	}
	pb.mu.RLock()
	defer pb.mu.RUnlock()
	return pb.peerURL
}

// HasDrainingPeer 报告当前是否关联了正在排干的旧槽位。
func (pb *PeerBridge) HasDrainingPeer() bool {
	return pb.DrainingPeer() != ""
}

// EnsureToken 原子读取或生成 <configDir>/state/.internal_peer_token。
func (pb *PeerBridge) EnsureToken() (string, error) {
	return pb.internalToken()
}

func (pb *PeerBridge) configDir() string {
	if pb != nil && pb.cfg != nil {
		if dir := strings.TrimSpace(pb.cfg.ConfigDir()); dir != "" {
			return dir
		}
	}
	return config.ConfigDir()
}

func (pb *PeerBridge) internalToken() (string, error) {
	cfgDir := pb.configDir()
	path := filepath.Join(cfgDir, "state", internalPeerTokenFile)

	pb.tokenMu.Lock()
	defer pb.tokenMu.Unlock()

	if pb.tokenPath == path && pb.tokenValue != "" {
		if info, err := os.Stat(path); err == nil && info.ModTime().Equal(pb.tokenMtime) {
			return pb.tokenValue, nil
		}
	}

	tok, err := ensureStateSecret(cfgDir, internalPeerTokenFile)
	if err != nil {
		return "", err
	}
	var mtime time.Time
	if info, serr := os.Stat(path); serr == nil {
		mtime = info.ModTime()
	}
	pb.tokenPath = path
	pb.tokenMtime = mtime
	pb.tokenValue = tok
	return tok, nil
}

func (pb *PeerBridge) localActiveRequests() []stats.ActiveRequest {
	pb.mu.RLock()
	fn := pb.localActiveFn
	pb.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return stats.ActiveRequests()
}

func (pb *PeerBridge) localPublicRequests() []stats.ActiveRequest {
	pb.mu.RLock()
	fn := pb.localPublicFn
	pb.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return stats.PublicRequests()
}

func (pb *PeerBridge) localRecentWinners() []stats.RecentWinner {
	pb.mu.RLock()
	fn := pb.localWinnersFn
	pb.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return stats.RecentWinners()
}

func (pb *PeerBridge) localActiveCount() int {
	pb.mu.RLock()
	fn := pb.localActiveCountFn
	pb.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return stats.ActiveCount()
}

func (pb *PeerBridge) localCancelReq(reqID string) bool {
	pb.mu.RLock()
	fn := pb.localCancelReqFn
	pb.mu.RUnlock()
	if fn != nil {
		return fn(reqID)
	}
	return stats.CancelReq(reqID)
}

func (pb *PeerBridge) localAbsorbWinners(items []stats.RecentWinner) {
	pb.mu.RLock()
	fn := pb.localAbsorbWinFn
	pb.mu.RUnlock()
	if fn != nil {
		fn(items)
		return
	}
	stats.AbsorbWinners(items)
}

// InflightCounts 返回当前进程的实时在途请求数与已开始输出请求数，
// 同时覆盖 updateDrain 入口登记与 stats 活跃请求表，避免边界窗口漏计。
func (pb *PeerBridge) InflightCounts() (active, output int) {
	if pb == nil {
		return stats.ActiveCount(), 0
	}
	if pb.update != nil {
		st := pb.update.status()
		active = st.Active
		output = st.Output
	}
	sActive := pb.localActiveCount()
	if sActive > active {
		active = sActive
	}
	sOutput := 0
	for _, a := range pb.localActiveRequests() {
		if a.FinishedAt == 0 && (a.OutputStarted || a.TTFBMs > 0) {
			sOutput++
		}
	}
	if sOutput > output {
		output = sOutput
	}
	return active, output
}

// InflightCount 返回本实例当前尚未结束的在途业务请求数。
func (pb *PeerBridge) InflightCount() int {
	active, _ := pb.InflightCounts()
	return active
}

func (pb *PeerBridge) peerEndpointURL(baseURL, suffix string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	adminBase := pb.adminBase
	if pb.cfg != nil {
		if name := config.AdminPath(pb.cfg); config.ValidAdminPath(name) {
			adminBase = "/" + name
		}
	}
	if adminBase == "" {
		return base + suffix
	}
	return base + adminBase + suffix
}

func isDirectLoopback(r *http.Request) bool {
	if r == nil {
		return false
	}
	// 拒绝经反向代理转发的请求，确保内部对等接口仅接受本机直连。
	if strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" ||
		strings.TrimSpace(r.Header.Get("Forwarded")) != "" {
		return false
	}
	remote := strings.TrimSpace(r.RemoteAddr)
	if remote == "" {
		return false
	}
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func validateLoopbackURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("无效的 peer URL: %w", err)
	}
	if u.Scheme != "http" || u.Host == "" || u.User != nil {
		return "", errors.New("peer URL 仅支持无认证信息的 http loopback 地址")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("peer URL 不允许携带查询参数或锚点")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil || !addr.Unmap().IsLoopback() {
		return "", errors.New("peer URL 主机必须是回环 IP 地址（127.0.0.1 或 ::1）")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func (pb *PeerBridge) authorizeInternal(r *http.Request, allowAdminCookie bool) bool {
	if !isDirectLoopback(r) {
		return false
	}
	got := strings.TrimSpace(r.Header.Get(internalPeerTokenHeader))
	if got != "" {
		expected, err := pb.internalToken()
		if err == nil && expected != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1 {
			return true
		}
	}
	if allowAdminCookie && requireAdmin(r) {
		return true
	}
	return false
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// Promote 将当前实例从 standby 提升为 active，并可选记录 draining_peer。
func (pb *PeerBridge) Promote(drainingPeer string) (string, error) {
	normalized, err := validateLoopbackURL(drainingPeer)
	if err != nil {
		return "", err
	}

	pb.transitionMu.Lock()
	defer pb.transitionMu.Unlock()

	pb.mu.Lock()
	if pb.role == RoleDraining {
		pb.mu.Unlock()
		return "", errCannotPromoteDraining
	}
	prevRole := pb.role
	cb := pb.onPromote
	if normalized != "" || prevRole == RoleStandby {
		pb.drainingPeer = normalized
	}
	currentDrainingPeer := pb.drainingPeer
	pb.mu.Unlock()

	pb.resetPeerCache()
	config.InvalidateModelsCache()

	if prevRole == RoleStandby && cb != nil {
		if err := cb(currentDrainingPeer); err != nil {
			return "", err
		}
	}

	pb.mu.Lock()
	if pb.role != RoleDraining {
		pb.role = RoleActive
	}
	pb.mu.Unlock()
	pb.notifyStateChange()
	log.Printf("[PeerBridge] 实例已提升为 active（slot=%q, draining_peer=%q）", pb.Slot(), currentDrainingPeer)
	return currentDrainingPeer, nil
}

var errCannotPromoteDraining = errors.New("当前实例已进入 draining 排干状态，无法再 promote 为 active")

// TriggerHandover 触发蓝绿无损交接排干：立刻拒绝新业务请求但绝不取消已有在途请求。
func (pb *PeerBridge) TriggerHandover(peerURL string, maxDrainSeconds int) (peerHandoverResult, error) {
	normalized, err := validateLoopbackURL(peerURL)
	if err != nil {
		return peerHandoverResult{}, err
	}
	if maxDrainSeconds <= 0 {
		maxDrainSeconds = defaultMaxDrainSeconds
	}

	pb.transitionMu.Lock()
	defer pb.transitionMu.Unlock()

	if pb.update != nil {
		pb.update.enterHandover()
	}

	pb.mu.Lock()
	pb.role = RoleDraining
	if normalized != "" {
		pb.peerURL = normalized
	}
	effectivePeer := pb.peerURL
	firstTrigger := !pb.handoverStarted
	if firstTrigger {
		pb.handoverStarted = true
		pb.maxDrainSeconds = maxDrainSeconds
	}
	effectiveMax := pb.maxDrainSeconds
	if effectiveMax <= 0 {
		effectiveMax = maxDrainSeconds
	}
	slot := pb.slot
	cb := pb.onHandover
	pb.mu.Unlock()

	active, output := pb.InflightCounts()
	if firstTrigger {
		log.Printf("[PeerBridge] 进入蓝绿排干模式（slot=%q, peer_url=%q, active=%d, output=%d, max_drain_seconds=%d）",
			slot, effectivePeer, active, output, effectiveMax)
		if cb != nil {
			cb(effectivePeer, effectiveMax)
		}
	}

	return peerHandoverResult{
		OK:              true,
		Slot:            slot,
		Role:            RoleDraining,
		Draining:        true,
		Active:          active,
		Output:          output,
		PeerURL:         effectivePeer,
		MaxDrainSeconds: effectiveMax,
	}, nil
}

type peerHandoverResult struct {
	OK              bool     `json:"ok"`
	Slot            string   `json:"slot"`
	Role            PeerRole `json:"role"`
	Draining        bool     `json:"draining"`
	Active          int      `json:"active"`
	Output          int      `json:"output"`
	PeerURL         string   `json:"peer_url"`
	MaxDrainSeconds int      `json:"max_drain_seconds"`
}

func (pb *PeerBridge) notifyStateChange() {
	if pb == nil {
		return
	}
	pb.mu.RLock()
	fn := pb.onStateChange
	pb.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (pb *PeerBridge) resetPeerCache() {
	pb.cacheMu.Lock()
	pb.cachedPeerURL = ""
	pb.cachedState = nil
	pb.cachedAt = time.Time{}
	pb.unreachableCount = 0
	pb.cacheMu.Unlock()
}

func (pb *PeerBridge) clearDrainingPeer(targetURL, reason string) {
	pb.mu.Lock()
	cleared := false
	if pb.drainingPeer != "" && (targetURL == "" || pb.drainingPeer == targetURL) {
		pb.drainingPeer = ""
		cleared = true
	}
	pb.mu.Unlock()
	if cleared {
		pb.resetPeerCache()
		pb.notifyStateChange()
		log.Printf("[PeerBridge] 已自动清理 draining_peer (%s): %s", targetURL, reason)
	}
}

// CachedPeerState 拉取并缓存（500ms TTL，300ms HTTP 超时）draining_peer 的实时快照。
// 若 peer 连续不可达或已排干归零且无待展示项，自动清理 draining_peer 防止持续报错。
func (pb *PeerBridge) CachedPeerState() *peerStateSnapshot {
	if pb == nil {
		return nil
	}
	peerURL := pb.DrainingPeer()
	if peerURL == "" {
		return nil
	}

	now := time.Now()
	pb.cacheMu.Lock()
	if pb.cachedPeerURL == peerURL && pb.cachedState != nil && now.Sub(pb.cachedAt) < peerStateCacheTTL {
		snap := pb.cachedState
		pb.cacheMu.Unlock()
		return snap
	}
	pb.cacheMu.Unlock()

	pb.fetchMu.Lock()
	defer pb.fetchMu.Unlock()

	// 二次检查：其他并发请求可能刚刚刷新了缓存。
	peerURL = pb.DrainingPeer()
	if peerURL == "" {
		return nil
	}
	now = time.Now()
	pb.cacheMu.Lock()
	if pb.cachedPeerURL == peerURL && pb.cachedState != nil && now.Sub(pb.cachedAt) < peerStateCacheTTL {
		snap := pb.cachedState
		pb.cacheMu.Unlock()
		return snap
	}
	pb.cacheMu.Unlock()

	snap, err := pb.fetchPeerStateOnce(peerURL)
	if err != nil {
		pb.cacheMu.Lock()
		pb.unreachableCount++
		count := pb.unreachableCount
		pb.cacheMu.Unlock()
		if count >= peerUnreachableLimit {
			pb.clearDrainingPeer(peerURL, fmt.Sprintf("连续 %d 次不可达 (%v)", count, err))
		}
		return nil
	}

	pb.cacheMu.Lock()
	pb.unreachableCount = 0
	pb.cachedPeerURL = peerURL
	pb.cachedState = snap
	pb.cachedAt = time.Now()
	pb.cacheMu.Unlock()

	if snap.Draining && snap.ActiveCount == 0 && len(snap.Active) == 0 && len(snap.PublicActive) == 0 && len(snap.Winners) == 0 {
		pb.clearDrainingPeer(peerURL, "peer 排干已完全归零且无留榜记录")
	}
	return snap
}

func (pb *PeerBridge) fetchPeerStateOnce(peerURL string) (*peerStateSnapshot, error) {
	tok, err := pb.internalToken()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), peerStateHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pb.peerEndpointURL(peerURL, internalPeerStatePath), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(internalPeerTokenHeader, tok)

	resp, err := pb.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("peer state returned HTTP %d", resp.StatusCode)
	}
	var snap peerStateSnapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPeerResponseBytes)).Decode(&snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// MergedActiveRequests 合并本地与 draining_peer 的在途请求（按 req_id 去重，本地优先）。
func (pb *PeerBridge) MergedActiveRequests() []stats.ActiveRequest {
	local := pb.localActiveRequests()
	if pb == nil || !pb.HasDrainingPeer() {
		if local == nil {
			return []stats.ActiveRequest{}
		}
		return local
	}
	peerSnap := pb.CachedPeerState()
	if peerSnap == nil || len(peerSnap.Active) == 0 {
		if local == nil {
			return []stats.ActiveRequest{}
		}
		return local
	}
	return mergeActiveRequestSlices(local, peerSnap.Active)
}

func mergeActiveRequestSlices(local, remote []stats.ActiveRequest) []stats.ActiveRequest {
	out := make([]stats.ActiveRequest, 0, len(local)+len(remote))
	seen := make(map[string]struct{}, len(local)+len(remote))
	for _, item := range local {
		if item.ReqID != "" {
			seen[item.ReqID] = struct{}{}
		}
		out = append(out, item)
	}
	for _, item := range remote {
		if item.ReqID != "" {
			if _, exists := seen[item.ReqID]; exists {
				continue
			}
			seen[item.ReqID] = struct{}{}
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b stats.ActiveRequest) int {
		if c := cmp.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c
		}
		if c := cmp.Compare(b.ID, a.ID); c != 0 {
			return c
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

// MergePublicWithPeer 将本地公开在途/完成行与胜者榜和预先拉取的 peer 快照合并去重。
// 调用方应在锁外先取 peerSnap（pb.CachedPeerState()），再调用本函数执行纯内存合并。
func (pb *PeerBridge) MergePublicWithPeer(peerSnap *peerStateSnapshot) ([]stats.ActiveRequest, []stats.RecentWinner) {
	localPublic := pb.localPublicRequests()
	localWinners := pb.localRecentWinners()
	if peerSnap == nil {
		return mergePublicRequestSlices(localPublic, nil), localWinners
	}
	mergedPublic := mergePublicRequestSlices(localPublic, peerSnap.PublicActive)
	mergedWinners := mergeRecentWinnerSlices(localWinners, peerSnap.Winners, time.Now().UnixMilli())
	return mergedPublic, mergedWinners
}

func mergePublicRequestSlices(local, remote []stats.ActiveRequest) []stats.ActiveRequest {
	if len(remote) == 0 {
		hasPersonal := false
		for _, item := range local {
			if item.PersonalDirect {
				hasPersonal = true
				break
			}
		}
		if !hasPersonal {
			return local
		}
		filtered := make([]stats.ActiveRequest, 0, len(local))
		for _, item := range local {
			if !item.PersonalDirect {
				filtered = append(filtered, item)
			}
		}
		return filtered
	}
	out := make([]stats.ActiveRequest, 0, len(local)+len(remote))
	seenReq := make(map[string]struct{}, len(local)+len(remote))
	latestUserStart := make(map[string]int64, len(local))
	for _, item := range local {
		if item.PersonalDirect {
			continue
		}
		if item.ReqID != "" {
			seenReq[item.ReqID] = struct{}{}
		}
		if item.UseID != "" && item.StartedAt > latestUserStart[item.UseID] {
			latestUserStart[item.UseID] = item.StartedAt
		}
		out = append(out, item)
	}
	for _, item := range remote {
		if item.PersonalDirect {
			continue
		}
		if item.ReqID != "" {
			if _, exists := seenReq[item.ReqID]; exists {
				continue
			}
			seenReq[item.ReqID] = struct{}{}
		}
		// 若本机同一用户已有更新的请求，忽略对端已结束的滞留记录；仍在途的请求始终保留。
		if item.FinishedAt > 0 && item.UseID != "" {
			if localStart, ok := latestUserStart[item.UseID]; ok && localStart >= item.StartedAt {
				continue
			}
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b stats.ActiveRequest) int {
		if c := cmp.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c
		}
		if c := cmp.Compare(b.ID, a.ID); c != 0 {
			return c
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

func mergeRecentWinnerSlices(local, remote []stats.RecentWinner, nowMs int64) []stats.RecentWinner {
	if len(remote) == 0 {
		return local
	}
	byID := make(map[string]stats.RecentWinner, len(local)+len(remote))
	add := func(w stats.RecentWinner, preferExisting bool) {
		if w.ReqID == "" {
			return
		}
		if w.FinishedAt > 0 && nowMs-w.FinishedAt >= 60000 {
			return
		}
		prev, exists := byID[w.ReqID]
		if !exists {
			byID[w.ReqID] = w
			return
		}
		if preferExisting {
			if prev.FinishedAt == 0 && w.FinishedAt > 0 {
				prev.FinishedAt = w.FinishedAt
				byID[w.ReqID] = prev
			}
			return
		}
		byID[w.ReqID] = w
	}
	for _, w := range local {
		add(w, false)
	}
	for _, w := range remote {
		add(w, true)
	}
	out := make([]stats.RecentWinner, 0, len(byID))
	for _, w := range byID {
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b stats.RecentWinner) int {
		if c := cmp.Compare(b.WonAt, a.WonAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

// StopRequest 先尝试取消本地在途请求；未命中且存在 draining_peer 时转发给旧槽位执行取消。
func (pb *PeerBridge) StopRequest(reqID string) bool {
	if reqID == "" {
		return false
	}
	if pb == nil {
		return stats.CancelReq(reqID)
	}
	if pb.localCancelReq(reqID) {
		return true
	}
	peerURL := pb.DrainingPeer()
	if peerURL == "" {
		return false
	}
	stopped, err := pb.forwardStopToPeer(peerURL, reqID)
	if err != nil {
		log.Printf("[PeerBridge] 转发停止请求 req_id=%s 到 %s 失败: %v", reqID, peerURL, err)
		return false
	}
	if stopped {
		pb.resetPeerCache()
		pb.notifyStateChange()
	}
	return stopped
}

// StopRequestsByDiscordUser 中止指定 Discord 用户在本地及排干旧槽位中的全部在途请求。
func (pb *PeerBridge) StopRequestsByDiscordUser(discordUserID string) int {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return 0
	}
	stopped := stats.CancelReqsByDiscordUser(uid)
	stopped += pb.stopPeerMatchingRequests(func(a stats.ActiveRequest) bool {
		return a.FinishedAt == 0 && a.DiscordUserID == uid
	})
	return stopped
}

// StopAllDiscordRequests 中止本地及排干旧槽位中所有带 Discord 用户归属的在途请求。
func (pb *PeerBridge) StopAllDiscordRequests() int {
	stopped := stats.CancelAllDiscordReqs()
	stopped += pb.stopPeerMatchingRequests(func(a stats.ActiveRequest) bool {
		return a.FinishedAt == 0 && a.DiscordUserID != ""
	})
	return stopped
}

// StopRequestsByIPMatcher 中止本地及排干旧槽位中所有来源 IP 命中 match 的在途请求。
func (pb *PeerBridge) StopRequestsByIPMatcher(match func(ip string) bool) int {
	if match == nil {
		return 0
	}
	stopped := stats.CancelReqsByIPMatcher(match)
	stopped += pb.stopPeerMatchingRequests(func(a stats.ActiveRequest) bool {
		return a.FinishedAt == 0 && a.ClientIP != "" && match(a.ClientIP)
	})
	return stopped
}

func (pb *PeerBridge) stopPeerMatchingRequests(match func(stats.ActiveRequest) bool) int {
	if pb == nil {
		return 0
	}
	peerURL := pb.DrainingPeer()
	if peerURL == "" {
		return 0
	}
	snap, err := pb.fetchPeerStateOnce(peerURL)
	if err != nil || snap == nil {
		return 0
	}
	stopped := 0
	for _, a := range snap.Active {
		if a.ReqID == "" || !match(a) {
			continue
		}
		if ok, fErr := pb.forwardStopToPeer(peerURL, a.ReqID); fErr == nil && ok {
			stopped++
		}
	}
	if stopped > 0 {
		pb.resetPeerCache()
		pb.notifyStateChange()
	}
	return stopped
}

func (pb *PeerBridge) forwardStopToPeer(peerURL, reqID string) (bool, error) {
	tok, err := pb.internalToken()
	if err != nil {
		return false, err
	}
	payload, err := json.Marshal(map[string]string{"req_id": reqID})
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), peerStopHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pb.peerEndpointURL(peerURL, internalPeerStopPath), bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(internalPeerTokenHeader, tok)

	resp, err := pb.httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("peer stop returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK      bool `json:"ok"`
		Stopped bool `json:"stopped"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return false, err
	}
	return out.Stopped, nil
}

// TransferWinnersToPeer 在排干归零退出前，将本机尚未过期的胜者移交新槽位无缝续展留榜。
func (pb *PeerBridge) TransferWinnersToPeer(ctx context.Context, peerURL string) error {
	if pb == nil {
		return nil
	}
	normalized, err := validateLoopbackURL(peerURL)
	if err != nil || normalized == "" {
		return err
	}
	winners := pb.localRecentWinners()
	if len(winners) == 0 {
		return nil
	}
	// 排干槽位退出前，为尚未结束的胜者记录补填结束时间（保留原 WonAt），避免移交后长期滞留榜单。
	nowMs := time.Now().UnixMilli()
	transfer := make([]stats.RecentWinner, len(winners))
	for i, w := range winners {
		if w.FinishedAt == 0 {
			w.FinishedAt = nowMs
		}
		transfer[i] = w
	}
	tok, err := pb.internalToken()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"winners": transfer})
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, peerTransferTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, pb.peerEndpointURL(normalized, internalPeerAbsorbWinnersPath), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(internalPeerTokenHeader, tok)

	resp, err := pb.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer absorb-winners returned HTTP %d", resp.StatusCode)
	}
	log.Printf("[PeerBridge] 已移交 %d 条未过期胜者至新槽位 %s", len(winners), normalized)
	return nil
}

// rejectNonActiveTask 保护后台写任务（批量测速/探测/手动订阅/汇率刷新）仅在 active 槽位启动。
func (adm *AdminHandler) rejectNonActiveTask(w http.ResponseWriter, taskName string) bool {
	if adm == nil || adm.peer == nil {
		return false
	}
	switch adm.peer.Role() {
	case RoleDraining:
		writeJSON(w, http.StatusConflict, adminErr("当前实例正在排干退出，无法启动新的"+taskName))
		return true
	case RoleStandby:
		writeJSON(w, http.StatusConflict, adminErr("当前实例处于备用待命状态，无法启动新的"+taskName))
		return true
	default:
		return false
	}
}

func (adm *AdminHandler) handleInternalPeer(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	if adm.peer == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("实例协同组件未初始化"))
		return
	}

	apiPath := "/api" + path
	var allowCookie bool
	switch apiPath {
	case internalPeerHealthPath, internalPeerPromotePath, internalPeerHandoverPath:
		allowCookie = true
	case internalPeerStatePath, internalPeerStopPath, internalPeerAbsorbWinnersPath:
		allowCookie = false
	default:
		writeJSON(w, http.StatusNotFound, adminErr("未知内部对等接口"))
		return
	}

	if !adm.peer.authorizeInternal(r, allowCookie) {
		writeJSON(w, http.StatusForbidden, adminErr("禁止访问内部对等接口"))
		return
	}

	switch apiPath {
	case internalPeerHealthPath:
		if r.Method != http.MethodGet {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerHealth(w)
	case internalPeerStatePath:
		if r.Method != http.MethodGet {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerState(w)
	case internalPeerStopPath:
		if r.Method != http.MethodPost {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerStop(w, r)
	case internalPeerAbsorbWinnersPath:
		if r.Method != http.MethodPost {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerAbsorbWinners(w, r)
	case internalPeerPromotePath:
		if r.Method != http.MethodPost {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerPromote(w, r)
	case internalPeerHandoverPath:
		if r.Method != http.MethodPost {
			adm.adminMethodNotAllowed(w)
			return
		}
		adm.handleInternalPeerHandover(w, r)
	}
}

func (adm *AdminHandler) handleInternalPeerHealth(w http.ResponseWriter) {
	pb := adm.peer
	pb.mu.RLock()
	slot := pb.slot
	role := pb.role
	peerURL := pb.peerURL
	drainingPeer := pb.drainingPeer
	version := pb.version
	pb.mu.RUnlock()

	active, output := pb.InflightCounts()
	draining := role == RoleDraining || (pb.update != nil && pb.update.status().Draining)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"slot":          slot,
		"role":          role,
		"draining":      draining,
		"active":        active,
		"output":        output,
		"peer_url":      peerURL,
		"draining_peer": drainingPeer,
		"version":       version,
	})
}

func (adm *AdminHandler) handleInternalPeerState(w http.ResponseWriter) {
	pb := adm.peer
	pb.mu.RLock()
	slot := pb.slot
	role := pb.role
	pb.mu.RUnlock()

	activeList := pb.localActiveRequests()
	if activeList == nil {
		activeList = []stats.ActiveRequest{}
	}
	publicList := pb.localPublicRequests()
	if publicList == nil {
		publicList = []stats.ActiveRequest{}
	}
	winners := pb.localRecentWinners()
	if winners == nil {
		winners = []stats.RecentWinner{}
	}
	activeCount, outputCount := pb.InflightCounts()
	draining := role == RoleDraining || (pb.update != nil && pb.update.status().Draining)

	writeJSON(w, http.StatusOK, peerStateSnapshot{
		OK:           true,
		Slot:         slot,
		Role:         role,
		Draining:     draining,
		Active:       activeList,
		PublicActive: publicList,
		Winners:      winners,
		ActiveCount:  activeCount,
		OutputCount:  outputCount,
	})
}

func (adm *AdminHandler) handleInternalPeerStop(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReqID string `json:"req_id"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.ReqID) == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 req_id"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"stopped": adm.peer.localCancelReq(body.ReqID),
	})
}

func (adm *AdminHandler) handleInternalPeerAbsorbWinners(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Winners []stats.RecentWinner `json:"winners"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
		return
	}
	adm.peer.localAbsorbWinners(body.Winners)
	adm.peer.notifyStateChange()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"absorbed": len(body.Winners),
	})
}

func (adm *AdminHandler) handleInternalPeerPromote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DrainingPeer string `json:"draining_peer"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
		return
	}
	drainingPeer, err := adm.peer.Promote(body.DrainingPeer)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errCannotPromoteDraining) {
			status = http.StatusConflict
		}
		writeJSON(w, status, adminErr(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"slot":          adm.peer.Slot(),
		"role":          adm.peer.Role(),
		"draining_peer": drainingPeer,
	})
}

func (adm *AdminHandler) handleInternalPeerHandover(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PeerURL         string `json:"peer_url"`
		MaxDrainSeconds int    `json:"max_drain_seconds"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
		return
	}
	res, err := adm.peer.TriggerHandover(body.PeerURL, body.MaxDrainSeconds)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, res)
}
