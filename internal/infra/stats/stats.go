// Package stats 维护进程内的在途请求状态、实时计数器，并将完成的统计记录异步批量写入 db.UsageStore。
package stats

import (
	"cmp"
	"context"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const (
	recordBuffer   = 8192
	flushBatchSize = 200
	flushInterval  = 3 * time.Second
	// retentionInterval 是保留窗口清理的触发周期（清理强度低，故与落库节奏解耦）。
	retentionInterval = time.Hour
)

var (
	mu         sync.RWMutex
	usage      *db.UsageStore
	recCh      chan db.UsageRecord
	flushReqCh chan chan error
	stop       chan struct{}
	stopped    chan struct{}
	started    atomic.Bool
	// closeOnce 保证单次 Init 周期内的 Close 幂等；每次 Init 重新分配。
	closeOnce *sync.Once

	// retentionDays 是请求历史保留天数（默认 90，可由配置覆盖）。
	retentionDays atomic.Int64
	// retentionDisabled 控制是否暂停定时保留期清理（零值 false 表示默认启用；
	// Standby 与 Draining 角色设为 true，避免双进程同时执行清理）。
	retentionDisabled atomic.Bool

	// 实时计数器（Snapshot 即时返回，不触库）
	rtCounters struct {
		requests         atomic.Int64
		success          atomic.Int64
		errors           atomic.Int64
		intercepted      atomic.Int64
		promptTokens     atomic.Int64
		candidatesTokens atomic.Int64
		totalTokens      atomic.Int64
		dropped          atomic.Int64
		// 节点尝试计数
		raceAttempts atomic.Int64
		raceWins     atomic.Int64
		raceTimeouts atomic.Int64
		raceErrors   atomic.Int64
		// raceRateLimits 记录 HTTP 429 限流次数，独立于 raceErrors。
		raceRateLimits atomic.Int64
	}
	rtStarted time.Time

	// 在途请求注册表：实时监控"当前连接中的每条请求"。
	activeMu    sync.RWMutex
	activeReqs  map[string]*ActiveRequest
	activeIDSeq int64
	// orphanNodes 暂存先于 StartReq 调用 RecordNode 写入的节点信息，受 activeMu 保护。
	orphanNodes map[string][2]string
	// reqControls 是 reqID -> 取消控制块：管理页"强制停止"用。与 activeReqs 同生命周期，
	// 在 StopReq 里一并删除，避免两份状态不同步。
	reqControls map[string]*reqControl
)

// reqControl 是一条在途请求的取消控制块。
type reqControl struct {
	ctx    context.Context
	cancel context.CancelFunc
	// stopped 标记"已被管理员强制停止"：仅内存，用于把管理员停止与客户端断开区分开
	// （前者要给客户端一个明确错误，后者按既有语义静默结束）。
	stopped bool
}

// ActiveRequest 是实时监控中一条在途请求的状态快照。
type ActiveRequest struct {
	db.UsageAccounting
	UpstreamProgress   UpstreamProgress `json:"upstream_progress"`
	upstreams          *requestUpstreams
	RecordID           int64  `json:"record_id"`
	OutputStarted      bool   `json:"output_started"`
	ModelOutputWritten bool   `json:"-"`
	RequestAdjusted    *bool  `json:"request_adjusted"`
	ThinkingStrength   string `json:"thinking_strength,omitempty"`
	Family             string `json:"family,omitempty"`
	APIProtocol        string `json:"api_protocol,omitempty"`
	PriorityHeaders    *bool  `json:"priority_headers,omitempty"`
	SearchGrounding    bool   `json:"search_grounding"`
	ThoughtKeepalive   bool   `json:"thought_keepalive"`
	SignatureFallback  bool   `json:"signature_fallback"`
	QueueTimeoutSec    int    `json:"queue_timeout_sec"`
	QueueTimeoutSet    bool   `json:"queue_timeout_set,omitempty"`
	ExpressLocation    string `json:"express_location,omitempty"`
	CredentialCount    int    `json:"credential_count,omitempty"`
	OutboundMode       string `json:"outbound_mode,omitempty"`
	NodeProtocol       string `json:"node_protocol,omitempty"`
	FinishedAt         int64  `json:"finished_at,omitempty"`
	FinalStatus        int    `json:"final_status,omitempty"`
	ErrorReason        string `json:"error_reason,omitempty"`
	FinishReason       string `json:"finish_reason,omitempty"`
	ReviewTruncated    bool   `json:"-"`
	ID                 int64  `json:"id"`
	ReqID              string `json:"req_id"`
	Model              string `json:"model"`
	// RawModel 是客户端传入的原始模型名（可能带有 -假流式 / -抗截断 等变体后缀）。
	RawModel          string `json:"raw_model"`
	UseID             string `json:"useid"`
	DiscordUserID     string `json:"discord_user_id,omitempty"`
	ClientIP          string `json:"client_ip,omitempty"`
	APIKeyName        string `json:"api_key_name"`
	NodeName          string `json:"node_name"`
	Status            string `json:"status"`
	ExpressAttempts   int    `json:"express_attempts,omitempty"`
	Express429        int    `json:"express_429,omitempty"`
	ExpressNode429    int    `json:"express_node_429,omitempty"`
	ExpressHTTPStatus int    `json:"express_http_status,omitempty"`
	ExpressProject    string `json:"express_project,omitempty"`
	ExpressGroup      string `json:"express_group,omitempty"`
	Streaming         bool   `json:"streaming"`
	// ResponseMode 是客户端实际接收形态：增量 / 聚合 / 单次。
	ResponseMode string `json:"response_mode"`
	// AntiTruncate 标记是否启用抗截断模式。
	AntiTruncate          bool `json:"anti_truncate"`
	TakeoverMode          bool `json:"takeover_mode"`
	ContinuationTriggered bool `json:"continuation_triggered"`
	ContinuationSegments  int  `json:"continuation_segments"`
	PersonalDirect        bool `json:"personal_direct,omitempty"`
	winnerNodeName        string
	winnerNodeURI         string
	StartedAt             int64    `json:"started_at"` // Unix 秒
	ElapsedMs             int64    `json:"elapsed_ms"`
	TPS                   *float64 `json:"tps,omitempty"`
	TTFBMs                int64    `json:"ttfb_ms"`
	// UpstreamTTFBMs 为请求发起到收到上游首字节的耗时；AttemptTTFBMs 为最终成功尝试的首字节耗时。
	UpstreamTTFBMs int64 `json:"upstream_ttfb_ms"`
	AttemptTTFBMs  int64 `json:"attempt_ttfb_ms"`
	PromptTok      int   `json:"prompt_tokens"`
	CandTok        int   `json:"candidates_tokens"`
	TotalTok       int   `json:"total_tokens"`
	// success 用 *bool 表达"尚未结束"（null）。
	Success *bool `json:"success"`
}

func init() {
	activeReqs = make(map[string]*ActiveRequest)
	orphanNodes = make(map[string][2]string)
	reqControls = make(map[string]*reqControl)
}

// Init 绑定持久化仓储并启动后台批量写入协程；重新绑定新仓储前须先调用 Close。
func Init(s *db.UsageStore) error {
	mu.Lock()
	defer mu.Unlock()
	if started.Load() {
		return nil
	}
	if err := currentRun.initialize(s); err != nil {
		return err
	}
	usage = s
	recCh = make(chan db.UsageRecord, recordBuffer)
	flushReqCh = make(chan chan error)
	stop = make(chan struct{})
	stopped = make(chan struct{})
	closeOnce = &sync.Once{}
	rtStarted = time.Now()
	for _, value := range []*atomic.Int64{&rtCounters.requests, &rtCounters.success, &rtCounters.errors, &rtCounters.intercepted, &rtCounters.promptTokens, &rtCounters.candidatesTokens, &rtCounters.totalTokens, &rtCounters.dropped, &rtCounters.raceAttempts, &rtCounters.raceWins, &rtCounters.raceTimeouts, &rtCounters.raceErrors, &rtCounters.raceRateLimits} {
		value.Store(0)
	}
	activeMu.Lock()
	recentWinners = map[string]winnerEvent{}
	publicCompleted = map[string]ActiveRequest{}
	publicLatest = map[string]publicSequence{}
	publicPruned = time.Time{}
	orphanNodes = make(map[string][2]string)
	activeMu.Unlock()
	retentionDays.Store(90)
	started.Store(true)
	go flushLoop()
	return nil
}

// SetRetentionDays 覆盖请求历史保留天数（默认 90），超出自动清理。
func SetRetentionDays(days int) {
	if days < 1 {
		return
	}
	retentionDays.Store(int64(days))
}

// RetentionDays 返回当前保留天数。
func RetentionDays() int {
	d := retentionDays.Load()
	if d < 1 {
		return 90
	}
	return int(d)
}

// SetRetentionEnabled 控制是否允许后台定时执行保留期清理（默认 true）。
// Standby 与 Draining 槽位应设为 false，Promote 为 Active 后恢复为 true。
func SetRetentionEnabled(enabled bool) {
	retentionDisabled.Store(!enabled)
}

// Enabled 返回收集器是否已初始化。
func Enabled() bool {
	return started.Load()
}

// Record 记录一次请求。非阻塞：缓冲满时丢弃该条（不阻塞请求路径）。
// 仅当记录真正进入缓冲后才累加实时计数器，保证 Snapshot 与落库口径一致。
func Record(rec db.UsageRecord) {
	if !started.Load() {
		return
	}
	activeMu.RLock()
	if a := activeReqs[rec.ReqID]; a != nil && rec.ID == 0 {
		rec.ID = a.RecordID
	}
	activeMu.RUnlock()
	currentRun.record(rec)
	recordPublicCompletion(rec)
	select {
	case recCh <- rec:
		if rec.LocalIntercept {
			rtCounters.intercepted.Add(1)
		} else {
			rtCounters.requests.Add(1)
			if rec.Success {
				rtCounters.success.Add(1)
			} else {
				rtCounters.errors.Add(1)
			}
			rtCounters.promptTokens.Add(int64(rec.PromptTokens))
			rtCounters.candidatesTokens.Add(int64(rec.CandidatesTokens))
			rtCounters.totalTokens.Add(int64(rec.TotalTokens))
		}
	default:
		rtCounters.dropped.Add(1)
	}
}

// RecordRace 预留空实现，保持接口兼容。
func RecordRace(_ db.RaceRecord) {}

// RecordRaceOutcome 预留空实现，保持接口兼容。
func RecordRaceOutcome(_, _, _, _ string, _ int64) {}

// RecordNode 记录请求实际使用的出口节点名称与原始 URI；直连或无出口节点身份时 nodeURI 可为空。
func RecordNode(reqID, nodeName, nodeURI string) {
	if !started.Load() || reqID == "" || nodeName == "" {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if a := activeReqs[reqID]; a != nil {
		a.NodeName = nodeName
		a.winnerNodeName = nodeName
		a.winnerNodeURI = nodeURI
		return
	}
	if len(orphanNodes) >= 1024 {
		clear(orphanNodes)
	}
	orphanNodes[reqID] = [2]string{nodeName, nodeURI}
}

// TakeNodeInfo 取出并清除指定请求的出口节点名称与原始 URI。
func TakeNodeInfo(reqID string) (name, uri string) {
	if !started.Load() || reqID == "" {
		return "", ""
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if a := activeReqs[reqID]; a != nil {
		if a.winnerNodeName != "" || a.winnerNodeURI != "" {
			name, uri = a.winnerNodeName, a.winnerNodeURI
			a.winnerNodeName, a.winnerNodeURI = "", ""
			delete(orphanNodes, reqID)
			return name, uri
		}
	}
	if pair, ok := orphanNodes[reqID]; ok {
		delete(orphanNodes, reqID)
		return pair[0], pair[1]
	}
	return "", ""
}

// StartReq 在请求开始时登记到在途注册表（供请求监控实时展示）。
func StartReq(reqID, model, useid, apiKeyName string, streaming bool) {
	startReq(reqID, model, useid, apiKeyName, streaming, false)
}

// StartPersonalReq 在个人服务请求开始时登记到在途注册表（管理员后台可见/可停止，但绝不进入公开大厅）。
func StartPersonalReq(reqID, model, useid, apiKeyName string, streaming bool) {
	startReq(reqID, model, useid, apiKeyName, streaming, true)
}

func startReq(reqID, model, useid, apiKeyName string, streaming, personalDirect bool) {
	if !started.Load() || reqID == "" {
		return
	}
	recordID, err := usage.NextRecordID()
	if err != nil {
		log.Printf("[Stats] 分配请求记录编号失败: %v", err)
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	activeIDSeq++
	if !personalDirect {
		publicRequestStartedLocked(reqID, useid, activeIDSeq)
	}
	queueSec := 0
	queueSet := false
	if !streaming {
		queueSec = -1
		queueSet = true
	}
	activeReqs[reqID] = &ActiveRequest{
		upstreams:       &requestUpstreams{},
		ID:              activeIDSeq,
		RecordID:        recordID,
		ReqID:           reqID,
		Model:           model,
		UseID:           useid,
		APIKeyName:      apiKeyName,
		Status:          "处理中",
		Streaming:       streaming,
		QueueTimeoutSec: queueSec,
		QueueTimeoutSet: queueSet,
		PersonalDirect:  personalDirect,
		StartedAt:       time.Now().Unix(),
	}
}

// UpdateReq 在请求进行中更新在途状态：可更新模型/节点/TTFB/token/状态。
func UpdateReq(reqID string, fn func(a *ActiveRequest)) {
	if !started.Load() || reqID == "" || fn == nil {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if a, ok := activeReqs[reqID]; ok {
		wasOutput := a.OutputStarted || a.TTFBMs > 0
		oldUser := a.UseID
		fn(a)
		if !a.PersonalDirect {
			if oldUser != a.UseID {
				publicRequestStartedLocked(reqID, a.UseID, a.ID)
			}
			if !wasOutput && (a.OutputStarted || a.TTFBMs > 0) {
				rememberWinnerLocked(a)
			}
		}
	}
}

func RequestOutput(reqID string) (written bool, recordID int64) {
	activeMu.RLock()
	defer activeMu.RUnlock()
	a := activeReqs[reqID]
	if a == nil {
		return false, 0
	}
	return a.ModelOutputWritten, a.RecordID
}

func RequestThinkingStrength(reqID string) string {
	activeMu.RLock()
	defer activeMu.RUnlock()
	if a := activeReqs[reqID]; a != nil {
		return a.ThinkingStrength
	}
	return ""
}

// RequestSnapshot 返回指定在途请求的当前快照副本（若存在）。
func RequestSnapshot(reqID string) (ActiveRequest, bool) {
	if !started.Load() || reqID == "" {
		return ActiveRequest{}, false
	}
	activeMu.RLock()
	defer activeMu.RUnlock()
	a := activeReqs[reqID]
	if a == nil {
		return ActiveRequest{}, false
	}
	return snapshotActiveRequest(a, time.Now().Unix()), true
}

// StopReq 在请求结束时从在途注册表移除（成功/失败均移除），并清掉取消控制块。
func StopReq(reqID string) {
	if !started.Load() || reqID == "" {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	finishWinnerLocked(reqID)
	delete(activeReqs, reqID)
	delete(orphanNodes, reqID)
	delete(reqControls, reqID)
}

// SetReqCancel 登记一条在途请求的取消函数，供管理页"强制停止"使用。
// 必须在 StartReq 之后调用；未登记的请求无法被停止（CancelReq 返回 false）。
func SetReqCancel(reqID string, ctx context.Context, cancel context.CancelFunc) {
	if !started.Load() || reqID == "" || cancel == nil {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if _, ok := activeReqs[reqID]; !ok {
		return
	}
	reqControls[reqID] = &reqControl{ctx: ctx, cancel: cancel}
}

// CancelReq 强制停止一条在途请求：先标记"被管理员停止"再取消其上下文，
// 使请求返回时能给出可区分的明确错误。请求已结束（或未登记取消函数）时返回 false。
func CancelReq(reqID string) bool {
	if !started.Load() || reqID == "" {
		return false
	}
	activeMu.Lock()
	ctl, ok := reqControls[reqID]
	if ok {
		ctl.stopped = true
	}
	activeMu.Unlock()
	if !ok || ctl.cancel == nil {
		return false
	}
	ctl.cancel()
	return true
}

// SetReqDiscordUser 为在途请求绑定已通过验证的 Discord 用户 ID（供后台按用户强制中止在途请求与蓝绿跨槽位联动）。
func SetReqDiscordUser(reqID, discordUserID string) {
	if !started.Load() || reqID == "" || discordUserID == "" {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if a, ok := activeReqs[reqID]; ok && a != nil {
		a.DiscordUserID = discordUserID
	}
}

// SetReqClientIP 为在途请求记录真实客户端来源 IP（供后台监控展示与 IP 拉黑时即时掐断在途请求）。
func SetReqClientIP(reqID, clientIP string) {
	if !started.Load() || reqID == "" || clientIP == "" {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	if a, ok := activeReqs[reqID]; ok && a != nil {
		a.ClientIP = clientIP
	}
}

// CancelReqsByIPMatcher 强制停止当前所有尚未结束且来源 IP 命中 match 的在途请求，返回中止数量。
func CancelReqsByIPMatcher(match func(ip string) bool) int {
	if !started.Load() || match == nil {
		return 0
	}
	return cancelReqsMatching(func(a *ActiveRequest) bool {
		return a != nil && a.FinishedAt == 0 && a.ClientIP != "" && match(a.ClientIP)
	})
}

// CancelReqsByDiscordUser 强制停止指定 Discord 用户当前所有尚未结束的在途请求，返回中止数量。
func CancelReqsByDiscordUser(discordUserID string) int {
	if !started.Load() || discordUserID == "" {
		return 0
	}
	return cancelReqsMatching(func(a *ActiveRequest) bool {
		return a != nil && a.FinishedAt == 0 && a.DiscordUserID == discordUserID
	})
}

// CancelAllDiscordReqs 强制停止当前所有带 Discord 用户归属且尚未结束的在途请求，返回中止数量。
func CancelAllDiscordReqs() int {
	if !started.Load() {
		return 0
	}
	return cancelReqsMatching(func(a *ActiveRequest) bool {
		return a != nil && a.FinishedAt == 0 && a.DiscordUserID != ""
	})
}

func cancelReqsMatching(match func(*ActiveRequest) bool) int {
	var cancels []context.CancelFunc
	activeMu.Lock()
	for reqID, a := range activeReqs {
		if !match(a) {
			continue
		}
		if ctl, ok := reqControls[reqID]; ok && ctl != nil && ctl.cancel != nil {
			ctl.stopped = true
			cancels = append(cancels, ctl.cancel)
		}
	}
	activeMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels)
}

// ReqStoppedByAdmin 报告一条在途请求是否已被管理员强制停止。
// 请求结束时条目被移除，故只在处理期间（即需要决定返回什么错误时）有意义。
func ReqStoppedByAdmin(reqID string) bool {
	if !started.Load() || reqID == "" {
		return false
	}
	activeMu.RLock()
	defer activeMu.RUnlock()
	ctl, ok := reqControls[reqID]
	return ok && ctl.stopped
}

// ActiveCount 返回当前尚未结束（FinishedAt == 0）的在途请求数。
func ActiveCount() int {
	activeMu.RLock()
	defer activeMu.RUnlock()
	n := 0
	for _, a := range activeReqs {
		if a != nil && a.FinishedAt == 0 {
			n++
		}
	}
	return n
}

// ActiveRequests 返回在途请求的快照列表（按开始时间倒序，供请求监控实时展示）。
func ActiveRequests() []ActiveRequest {
	activeMu.RLock()
	defer activeMu.RUnlock()
	out := make([]ActiveRequest, 0, len(activeReqs))
	now := time.Now().Unix()
	for _, a := range activeReqs {
		out = append(out, snapshotActiveRequest(a, now))
	}
	// 按 StartedAt 倒序（最近开始在前）；同秒内按登记 ID 倒序保证确定性。
	slices.SortFunc(out, func(a, b ActiveRequest) int {
		if c := cmp.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out
}

func snapshotActiveRequest(a *ActiveRequest, now int64) ActiveRequest {
	cp := *a
	cp.UpstreamProgress = a.upstreams.snapshot()
	cp.upstreams = nil
	cp.ElapsedMs = (now - cp.StartedAt) * 1000
	return cp
}

// Snapshot 返回实时计数器快照（自 Init 以来的累计值）。
func Snapshot() map[string]any {
	return map[string]any{
		"requests":          rtCounters.requests.Load(),
		"success":           rtCounters.success.Load(),
		"errors":            rtCounters.errors.Load(),
		"intercepted":       rtCounters.intercepted.Load(),
		"prompt_tokens":     rtCounters.promptTokens.Load(),
		"candidates_tokens": rtCounters.candidatesTokens.Load(),
		"total_tokens":      rtCounters.totalTokens.Load(),
		"dropped":           rtCounters.dropped.Load(),
		"started_at":        rtStarted.Unix(),
		"race_attempts":     rtCounters.raceAttempts.Load(),
		"race_wins":         rtCounters.raceWins.Load(),
		"race_timeouts":     rtCounters.raceTimeouts.Load(),
		"race_errors":       rtCounters.raceErrors.Load(),
		"race_rate_limits":  rtCounters.raceRateLimits.Load(),
	}
}

// FlushNow 同步排空内存中的统计记录缓冲，并将运行统计增量写入数据库。
func FlushNow() error {
	mu.RLock()
	reqCh := flushReqCh
	stopCh := stop
	stoppedCh := stopped
	mu.RUnlock()
	if !started.Load() || reqCh == nil {
		return currentRun.persist()
	}
	done := make(chan error, 1)
	select {
	case reqCh <- done:
		select {
		case err := <-done:
			return err
		case <-stoppedCh:
			return currentRun.persist()
		}
	case <-stopCh:
		<-stoppedCh
		return currentRun.persist()
	}
}

// Close 停止收集器并排空剩余缓冲；完成后可再次调用 Init 绑定新仓储。
func Close() {
	mu.RLock()
	once := closeOnce
	stopCh := stop
	stoppedCh := stopped
	mu.RUnlock()
	if !started.Load() || once == nil {
		return
	}
	once.Do(func() {
		close(stopCh)
		<-stoppedCh
		started.Store(false)
	})
}

// flushLoop 周期性批量写入缓冲记录，并按保留期清理过期历史记录。
func flushLoop() {
	buf := make([]db.UsageRecord, 0, flushBatchSize)
	flush := func() {
		if len(buf) > 0 {
			batch := buf
			buf = make([]db.UsageRecord, 0, flushBatchSize)
			if usage != nil {
				_ = usage.InsertBatch(batch) // 落库失败静默丢弃，避免阻塞与日志风暴
			}
		}
	}
	drainChannels := func() {
		for {
			select {
			case rec := <-recCh:
				buf = append(buf, rec)
			default:
				flush()
				return
			}
		}
	}
	// retentionTicker 触发保留窗口清理（与落库节奏解耦，避免高频扫描）。
	retentionTicker := time.NewTicker(retentionInterval)
	defer retentionTicker.Stop()
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case rec := <-recCh:
			buf = append(buf, rec)
			if len(buf) >= flushBatchSize {
				flush()
			}
		case reply := <-flushReqCh:
			drainChannels()
			reply <- currentRun.persist()
		case <-ticker.C:
			flush()
			if err := currentRun.persist(); err != nil {
				log.Printf("[Stats] 保存运行概况失败，将重试: %v", err)
			}
		case <-retentionTicker.C:
			runRetentionPrune(usage, time.Now().Unix())
		case <-stop:
			// 排空剩余
			drainChannels()
			if err := currentRun.persistDirty(); err != nil {
				log.Printf("[Stats] 退出时保存运行概况失败: %v", err)
			}
			close(stopped)
			return
		}
	}
}

// runRetentionPrune 按保留窗口清理过期历史记录与门外拦截事件：
// usage_log 遵循 history_retention_days；
// gateway_block_events 高价值类遵循 http_log_retention_days，noise 遵循 failure_diagnostic_retention_days。
func runRetentionPrune(store *db.UsageStore, now int64) {
	if store == nil || retentionDisabled.Load() {
		return
	}
	usageCutoff := now - int64(config.Multiply(RetentionDays(), 86400))
	_, _ = store.ResetOlderThan(usageCutoff)
	mainBlockCutoff := now - int64(config.Multiply(HTTPLogRetentionDays(), 86400))
	noiseBlockCutoff := now - int64(config.Multiply(FailureDiagnosticRetentionDays(), 86400))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, _ = store.PruneGatewayBlockEvents(ctx, mainBlockCutoff, noiseBlockCutoff)
	cancel()
}
