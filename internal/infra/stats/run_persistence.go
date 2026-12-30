package stats

import (
	"encoding/json"
	"fmt"
	"time"
)

type runSummaryStore interface {
	LoadRunSummary() ([]byte, error)
	SaveRunSummary([]byte) error
}

// runSummaryTxStore 由支持 BEGIN IMMEDIATE 原子读改写事务的存储（如 *db.UsageStore）可选实现。
type runSummaryTxStore interface {
	UpdateRunSummaryTx(fn func(current []byte) (next []byte, write bool, err error)) error
}

// personalRunCheckpoint 保存个人网关流量的精确累计值与样本数。
type personalRunCheckpoint struct {
	Requests                int64   `json:"requests,omitempty"`
	Success                 int64   `json:"success,omitempty"`
	Errors                  int64   `json:"errors,omitempty"`
	Canceled                int64   `json:"canceled,omitempty"`
	Intercepted             int64   `json:"intercepted,omitempty"`
	PromptTokens            int64   `json:"prompt_tokens,omitempty"`
	CandidatesTokens        int64   `json:"candidates_tokens,omitempty"`
	TotalTokens             int64   `json:"total_tokens,omitempty"`
	CachedTokens            int64   `json:"cached_tokens,omitempty"`
	ThoughtTokens           int64   `json:"thought_tokens,omitempty"`
	ToolInputTokens         int64   `json:"tool_input_tokens,omitempty"`
	TPSSamples              int64   `json:"tps_samples,omitempty"`
	TPSOutputTokens         int64   `json:"tps_output_tokens,omitempty"`
	TPSOutputMs             int64   `json:"tps_output_ms,omitempty"`
	PricedRequests          int64   `json:"priced_requests,omitempty"`
	UnpricedExpressRequests int64   `json:"unpriced_express_requests,omitempty"`
	CNYRequests             int64   `json:"cny_requests,omitempty"`
	TotalMs                 int64   `json:"total_ms,omitempty"`
	UpstreamMs              int64   `json:"upstream_ms,omitempty"`
	UpstreamCount           int64   `json:"upstream_count,omitempty"`
	AttemptMs               int64   `json:"attempt_ms,omitempty"`
	AttemptCount            int64   `json:"attempt_count,omitempty"`
	CostUSD                 float64 `json:"cost_usd,omitempty"`
	CostCNY                 float64 `json:"cost_cny,omitempty"`
}

func personalCheckpointFromDelta(d runDelta) *personalRunCheckpoint {
	if d.isZero() {
		return nil
	}
	return &personalRunCheckpoint{
		Requests:                d.Requests,
		Success:                 d.Success,
		Errors:                  d.Errors,
		Canceled:                d.Canceled,
		Intercepted:             d.Intercepted,
		PromptTokens:            d.PromptTokens,
		CandidatesTokens:        d.CandidatesTokens,
		TotalTokens:             d.TotalTokens,
		CachedTokens:            d.CachedTokens,
		ThoughtTokens:           d.ThoughtTokens,
		ToolInputTokens:         d.ToolInputTokens,
		TPSSamples:              d.TPSSamples,
		TPSOutputTokens:         d.TPSOutputTokens,
		TPSOutputMs:             d.TPSOutputMs,
		PricedRequests:          d.PricedRequests,
		UnpricedExpressRequests: d.UnpricedExpressRequests,
		CNYRequests:             d.CNYRequests,
		TotalMs:                 d.TotalMs,
		UpstreamMs:              d.UpstreamMs,
		UpstreamCount:           d.UpstreamCount,
		AttemptMs:               d.AttemptMs,
		AttemptCount:            d.AttemptCount,
		CostUSD:                 d.CostUSD,
		CostCNY:                 d.CostCNY,
	}
}

func (p *personalRunCheckpoint) toDelta() runDelta {
	if p == nil {
		return runDelta{}
	}
	return runDelta{
		Requests:                p.Requests,
		Success:                 p.Success,
		Errors:                  p.Errors,
		Canceled:                p.Canceled,
		Intercepted:             p.Intercepted,
		PromptTokens:            p.PromptTokens,
		CandidatesTokens:        p.CandidatesTokens,
		TotalTokens:             p.TotalTokens,
		CachedTokens:            p.CachedTokens,
		ThoughtTokens:           p.ThoughtTokens,
		ToolInputTokens:         p.ToolInputTokens,
		TPSSamples:              p.TPSSamples,
		TPSOutputTokens:         p.TPSOutputTokens,
		TPSOutputMs:             p.TPSOutputMs,
		PricedRequests:          p.PricedRequests,
		UnpricedExpressRequests: p.UnpricedExpressRequests,
		CNYRequests:             p.CNYRequests,
		TotalMs:                 p.TotalMs,
		UpstreamMs:              p.UpstreamMs,
		UpstreamCount:           p.UpstreamCount,
		AttemptMs:               p.AttemptMs,
		AttemptCount:            p.AttemptCount,
		CostUSD:                 p.CostUSD,
		CostCNY:                 p.CostCNY,
	}
}

type runCheckpoint struct {
	Version       int                    `json:"version"`
	Summary       RunSummary             `json:"summary"`
	TotalMs       int64                  `json:"total_ms"`
	UpstreamMs    int64                  `json:"upstream_ms"`
	UpstreamCount int64                  `json:"upstream_count"`
	AttemptMs     int64                  `json:"attempt_ms"`
	AttemptCount  int64                  `json:"attempt_count"`
	CostUSD       float64                `json:"cost_usd"`
	CostCNY       float64                `json:"cost_cny"`
	Personal      *personalRunCheckpoint `json:"personal,omitempty"`
}

func (p *runCheckpoint) applyDelta(d runDelta) {
	p.Summary.Requests += d.Requests
	p.Summary.Success += d.Success
	p.Summary.Errors += d.Errors
	p.Summary.Canceled += d.Canceled
	p.Summary.Intercepted += d.Intercepted
	p.Summary.PromptTokens += d.PromptTokens
	p.Summary.CandidatesTokens += d.CandidatesTokens
	p.Summary.TotalTokens += d.TotalTokens
	p.Summary.CachedTokens += d.CachedTokens
	p.Summary.ThoughtTokens += d.ThoughtTokens
	p.Summary.ToolInputTokens += d.ToolInputTokens
	p.Summary.TPSSamples += d.TPSSamples
	p.Summary.TPSOutputTokens += d.TPSOutputTokens
	p.Summary.TPSOutputMs += d.TPSOutputMs
	p.Summary.PricedRequests += d.PricedRequests
	p.Summary.UnpricedExpressRequests += d.UnpricedExpressRequests
	p.Summary.CNYRequests += d.CNYRequests
	p.TotalMs += d.TotalMs
	p.UpstreamMs += d.UpstreamMs
	p.UpstreamCount += d.UpstreamCount
	p.AttemptMs += d.AttemptMs
	p.AttemptCount += d.AttemptCount
	p.CostUSD += d.CostUSD
	p.CostCNY += d.CostCNY
}

func (p *runCheckpoint) applyPersonalDelta(d runDelta) {
	if d.isZero() {
		return
	}
	cur := p.Personal.toDelta()
	cur.add(d)
	p.Personal = personalCheckpointFromDelta(cur)
}

func decodeCheckpoint(data []byte) (runCheckpoint, error) {
	var p runCheckpoint
	if err := json.Unmarshal(data, &p); err != nil {
		return runCheckpoint{}, fmt.Errorf("decode running summary: %w", err)
	}
	if p.Version != 1 || p.Summary.Since <= 0 || p.Summary.Requests < 0 || p.Summary.Success < 0 || p.Summary.Errors < 0 || p.Summary.Intercepted < 0 || p.Summary.Success+p.Summary.Errors != p.Summary.Requests {
		return runCheckpoint{}, fmt.Errorf("unsupported or invalid running summary")
	}
	return p, nil
}

func (c *runCounter) checkpointLocked() runCheckpoint {
	return runCheckpoint{
		Version:       1,
		Summary:       c.summary,
		TotalMs:       c.totalMs,
		UpstreamMs:    c.upstreamMs,
		UpstreamCount: c.upstreamCount,
		AttemptMs:     c.attemptMs,
		AttemptCount:  c.attemptCount,
		CostUSD:       c.costUSD,
		CostCNY:       c.costCNY,
		Personal:      personalCheckpointFromDelta(c.personal),
	}
}

func (c *runCounter) applyLocked(p runCheckpoint) {
	c.summary = p.Summary
	c.summary.AvgTPS = nil
	c.summary.CostUSD = nil
	c.summary.CostCNY = nil
	c.totalMs = p.TotalMs
	c.upstreamMs = p.UpstreamMs
	c.upstreamCount = p.UpstreamCount
	c.attemptMs = p.AttemptMs
	c.attemptCount = p.AttemptCount
	c.costUSD = p.CostUSD
	c.costCNY = p.CostCNY
	c.personal = p.Personal.toDelta()
}

func saveCheckpoint(store runSummaryStore, p runCheckpoint) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return store.SaveRunSummary(data)
}

func (c *runCounter) initialize(store runSummaryStore) error {
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().UnixMilli()
	p := runCheckpoint{Version: 1, Summary: RunSummary{Since: now, Revision: 1}}
	loaded := false
	if store != nil {
		data, err := store.LoadRunSummary()
		if err != nil {
			return fmt.Errorf("load running summary: %w", err)
		}
		if len(data) > 0 {
			decoded, err := decodeCheckpoint(data)
			if err != nil {
				return err
			}
			p = decoded
			loaded = true
		}
	}
	p.Summary.StartedAt = now
	if loaded {
		c.lastSyncedRev = p.Summary.Revision
		c.savedRevision = p.Summary.Revision
		c.needsBootstrap = false
	} else {
		p.Summary.Revision++
		c.lastSyncedRev = 0
		c.savedRevision = 0
		c.needsBootstrap = true
	}
	c.applyLocked(p)
	c.pendingDelta = runDelta{}
	c.pendingPersonalDelta = runDelta{}
	c.store = store
	return nil
}

// syncFromDBLocked 将数据库最新权威快照同步回内存，并叠加刷盘期间新到的 pendingDelta。
// 保留本进程的 StartedAt 标识。调用方必须持有 c.mu。
func (c *runCounter) syncFromDBLocked(dbP runCheckpoint, localStartedAt int64) {
	inflight := c.pendingDelta
	inflightPersonal := c.pendingPersonalDelta
	next := dbP
	if dbP.Personal != nil {
		cp := *dbP.Personal
		next.Personal = &cp
	}
	if localStartedAt > 0 {
		next.Summary.StartedAt = localStartedAt
	} else if c.summary.StartedAt > 0 {
		next.Summary.StartedAt = c.summary.StartedAt
	}
	c.lastSyncedRev = dbP.Summary.Revision
	c.savedRevision = dbP.Summary.Revision
	if !inflight.isZero() || !inflightPersonal.isZero() {
		next.applyDelta(inflight)
		next.applyPersonalDelta(inflightPersonal)
		next.Summary.Revision++
	}
	c.applyLocked(next)
}

// persist 将当前内存累计增量合并写入数据库，无新增增量时同步数据库的最新快照。
func (c *runCounter) persist() error {
	return c.persistMode(true)
}

// persistDirty 仅在存在待刷盘增量或尚未初始化落盘时写入数据库，用于进程关闭收尾。
func (c *runCounter) persistDirty() error {
	return c.persistMode(false)
}

func (c *runCounter) persistMode(pullIfIdle bool) error {
	c.persistMu.Lock()
	defer c.persistMu.Unlock()

	c.mu.Lock()
	store := c.store
	if store == nil {
		c.mu.Unlock()
		return nil
	}
	flushing := c.pendingDelta
	flushingPersonal := c.pendingPersonalDelta
	needsBootstrap := c.needsBootstrap
	localSince := c.summary.Since
	localStartedAt := c.summary.StartedAt
	localRev := c.summary.Revision
	localCheckpoint := c.checkpointLocked()
	// 预先将 pendingDelta 置空，刷盘期间新到的请求进入新的 pendingDelta，
	// 避免浮点减法误差；若持久化失败则将 flushing 放回 pendingDelta。
	c.pendingDelta = runDelta{}
	c.pendingPersonalDelta = runDelta{}
	c.mu.Unlock()

	if flushing.isZero() && flushingPersonal.isZero() && !needsBootstrap {
		if !pullIfIdle {
			return nil
		}
		data, err := store.LoadRunSummary()
		if err != nil || len(data) == 0 {
			return err
		}
		dbP, err := decodeCheckpoint(data)
		if err != nil {
			return err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if dbP.Summary.Since > c.summary.Since || (dbP.Summary.Since == c.summary.Since && dbP.Summary.Revision != c.lastSyncedRev) {
			c.syncFromDBLocked(dbP, localStartedAt)
		}
		return nil
	}

	var (
		merged    runCheckpoint
		hasMerged bool
	)

	mergeFn := func(current []byte) ([]byte, bool, error) {
		if len(current) == 0 {
			base := localCheckpoint
			if base.Summary.Since <= 0 {
				base.Summary.Since = time.Now().UnixMilli()
			}
			if base.Summary.Revision == 0 {
				base.Summary.Revision = 1
			}
			data, err := json.Marshal(base)
			if err != nil {
				return nil, false, err
			}
			merged = base
			hasMerged = true
			return data, true, nil
		}

		dbP, err := decodeCheckpoint(current)
		if err != nil {
			return nil, false, err
		}

		switch {
		case dbP.Summary.Since > localSince:
			// 管理员已在另一进程重置统计：同步新周期快照并丢弃旧周期 delta。
			merged = dbP
			hasMerged = true
			return nil, false, nil

		case dbP.Summary.Since == localSince || needsBootstrap:
			// 同一周期或空库并发启动（另一进程已抢先落盘权威窗口）：采纳 DB 窗口并叠加本进程增量。
			if flushing.isZero() && flushingPersonal.isZero() {
				merged = dbP
				hasMerged = true
				return nil, false, nil
			}
			dbP.applyDelta(flushing)
			dbP.applyPersonalDelta(flushingPersonal)
			if localRev > dbP.Summary.Revision {
				dbP.Summary.Revision = localRev
			}
			dbP.Summary.Revision++
			data, err := json.Marshal(dbP)
			if err != nil {
				return nil, false, err
			}
			merged = dbP
			hasMerged = true
			return data, true, nil

		default:
			// 本地周期较新（dbP.Summary.Since < localSince）：写回本地完整快照。
			base := localCheckpoint
			if dbP.Summary.Revision >= base.Summary.Revision {
				base.Summary.Revision = dbP.Summary.Revision + 1
			}
			data, err := json.Marshal(base)
			if err != nil {
				return nil, false, err
			}
			merged = base
			hasMerged = true
			return data, true, nil
		}
	}

	var err error
	if txStore, ok := store.(runSummaryTxStore); ok {
		err = txStore.UpdateRunSummaryTx(mergeFn)
	} else {
		var current []byte
		current, err = store.LoadRunSummary()
		if err == nil {
			var next []byte
			var write bool
			next, write, err = mergeFn(current)
			if err == nil && write {
				err = store.SaveRunSummary(next)
			}
		}
	}

	if err != nil {
		c.mu.Lock()
		c.pendingDelta.add(flushing)
		c.pendingPersonalDelta.add(flushingPersonal)
		c.mu.Unlock()
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.needsBootstrap = false
	if hasMerged {
		c.syncFromDBLocked(merged, localStartedAt)
	}
	return nil
}
