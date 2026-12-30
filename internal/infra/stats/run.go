package stats

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

// RunSummary 汇总自上次手动重置以来的已完成请求统计。
type RunSummary struct {
	AvgTPS          *float64 `json:"avg_tps"`
	TPSSamples      int64    `json:"tps_samples"`
	TPSOutputTokens int64    `json:"tps_output_tokens"`
	TPSOutputMs     int64    `json:"tps_output_ms"`

	CachedTokens            int64    `json:"cached_tokens"`
	ThoughtTokens           int64    `json:"thought_tokens"`
	ToolInputTokens         int64    `json:"tool_input_tokens"`
	CostCNY                 *float64 `json:"cost_cny"`
	CNYRequests             int64    `json:"cny_requests"`
	Canceled                int64    `json:"canceled"`
	Intercepted             int64    `json:"intercepted"`
	CostUSD                 *float64 `json:"cost_usd"`
	PricedRequests          int64    `json:"priced_requests"`
	UnpricedExpressRequests int64    `json:"unpriced_express_requests"`
	StartedAt               int64    `json:"started_at"`
	Since                   int64    `json:"since"`
	Revision                uint64   `json:"revision"`
	Requests                int64    `json:"requests"`
	Success                 int64    `json:"success"`
	Errors                  int64    `json:"errors"`
	PromptTokens            int64    `json:"prompt_tokens"`
	CandidatesTokens        int64    `json:"candidates_tokens"`
	TotalTokens             int64    `json:"total_tokens"`
	AvgTotalMs              float64  `json:"avg_total_ms"`
	AvgUpstreamTTFBMs       float64  `json:"avg_upstream_ttfb_ms"`
	AvgAttemptTTFBMs        float64  `json:"avg_attempt_ttfb_ms"`
}

// runDelta 保存自上次成功落盘以来本进程新增的精确累加增量，
// 供双进程并存交接窗口内通过原子事务合并回共享 SQLite 快照。
type runDelta struct {
	Requests                int64
	Success                 int64
	Errors                  int64
	Canceled                int64
	Intercepted             int64
	PromptTokens            int64
	CandidatesTokens        int64
	TotalTokens             int64
	CachedTokens            int64
	ThoughtTokens           int64
	ToolInputTokens         int64
	TPSSamples              int64
	TPSOutputTokens         int64
	TPSOutputMs             int64
	PricedRequests          int64
	UnpricedExpressRequests int64
	CNYRequests             int64
	TotalMs                 int64
	UpstreamMs              int64
	UpstreamCount           int64
	AttemptMs               int64
	AttemptCount            int64
	CostUSD                 float64
	CostCNY                 float64
}

func (d runDelta) isZero() bool {
	return d == (runDelta{})
}

func (d *runDelta) add(other runDelta) {
	d.Requests += other.Requests
	d.Success += other.Success
	d.Errors += other.Errors
	d.Canceled += other.Canceled
	d.Intercepted += other.Intercepted
	d.PromptTokens += other.PromptTokens
	d.CandidatesTokens += other.CandidatesTokens
	d.TotalTokens += other.TotalTokens
	d.CachedTokens += other.CachedTokens
	d.ThoughtTokens += other.ThoughtTokens
	d.ToolInputTokens += other.ToolInputTokens
	d.TPSSamples += other.TPSSamples
	d.TPSOutputTokens += other.TPSOutputTokens
	d.TPSOutputMs += other.TPSOutputMs
	d.PricedRequests += other.PricedRequests
	d.UnpricedExpressRequests += other.UnpricedExpressRequests
	d.CNYRequests += other.CNYRequests
	d.TotalMs += other.TotalMs
	d.UpstreamMs += other.UpstreamMs
	d.UpstreamCount += other.UpstreamCount
	d.AttemptMs += other.AttemptMs
	d.AttemptCount += other.AttemptCount
	d.CostUSD += other.CostUSD
	d.CostCNY += other.CostCNY
}

func deltaFromRecord(rec db.UsageRecord) runDelta {
	if rec.LocalIntercept {
		return runDelta{Intercepted: 1}
	}
	d := runDelta{
		Requests:         1,
		PromptTokens:     int64(rec.PromptTokens),
		CandidatesTokens: int64(rec.CandidatesTokens),
		TotalTokens:      int64(rec.TotalTokens),
		CachedTokens:     int64(rec.CachedTokens),
		ThoughtTokens:    int64(rec.ThoughtTokens),
		ToolInputTokens:  int64(rec.ToolInputTokens),
		TotalMs:          rec.TotalMs,
	}
	if rec.Success {
		d.Success = 1
	} else {
		d.Errors = 1
		if rec.StatusCode == 499 {
			d.Canceled = 1
		}
	}
	if rec.CostUSD != nil {
		d.CostUSD = *rec.CostUSD
		d.PricedRequests = 1
	} else if rec.Channel == "express" {
		d.UnpricedExpressRequests = 1
	}
	if rec.CostCNY != nil {
		d.CostCNY = *rec.CostCNY
		d.CNYRequests = 1
	}
	if rec.Success && rec.CandidatesTokens > 0 && rec.UpstreamTTFBMs > 0 && rec.TotalMs > rec.UpstreamTTFBMs {
		d.TPSSamples = 1
		d.TPSOutputTokens = int64(rec.CandidatesTokens)
		d.TPSOutputMs = rec.TotalMs - rec.UpstreamTTFBMs
	}
	if rec.UpstreamTTFBMs > 0 {
		d.UpstreamMs = rec.UpstreamTTFBMs
		d.UpstreamCount = 1
	}
	if rec.AttemptTTFBMs > 0 {
		d.AttemptMs = rec.AttemptTTFBMs
		d.AttemptCount = 1
	}
	return d
}

type runCounter struct {
	persistMu            sync.Mutex
	store                runSummaryStore
	savedRevision        uint64
	lastSyncedRev        uint64
	needsBootstrap       bool
	mu                   sync.Mutex
	summary              RunSummary
	totalMs              int64
	upstreamMs           int64
	upstreamCount        int64
	attemptMs            int64
	attemptCount         int64
	costUSD              float64
	costCNY              float64
	personal             runDelta
	pendingDelta         runDelta
	pendingPersonalDelta runDelta
}

//nolint:gochecknoglobals // Cached summary, stored independently of request history.
var currentRun runCounter

func (c *runCounter) resetChecked(start bool) (RunSummary, error) {
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().UnixMilli()
	startedAt := c.summary.StartedAt
	if start || startedAt == 0 {
		startedAt = now
	}
	since := now
	if since <= c.summary.Since {
		since = c.summary.Since + 1
	}
	next := runCheckpoint{
		Version: 1,
		Summary: RunSummary{
			StartedAt: startedAt,
			Since:     since,
			Revision:  c.summary.Revision + 1,
		},
	}
	// 先完成数据库写入再切换内存状态，写入失败时保持原计数不变。
	if c.store != nil {
		if txStore, ok := c.store.(runSummaryTxStore); ok {
			err := txStore.UpdateRunSummaryTx(func(current []byte) ([]byte, bool, error) {
				if len(current) > 0 {
					if cur, derr := decodeCheckpoint(current); derr == nil {
						if next.Summary.Since <= cur.Summary.Since {
							next.Summary.Since = cur.Summary.Since + 1
						}
						if next.Summary.Revision <= cur.Summary.Revision {
							next.Summary.Revision = cur.Summary.Revision + 1
						}
					}
				}
				data, merr := json.Marshal(next)
				if merr != nil {
					return nil, false, merr
				}
				return data, true, nil
			})
			if err != nil {
				return c.summary, err
			}
		} else {
			if err := saveCheckpoint(c.store, next); err != nil {
				return c.summary, err
			}
		}
	}
	c.applyLocked(next)
	c.pendingDelta = runDelta{}
	c.pendingPersonalDelta = runDelta{}
	c.savedRevision = next.Summary.Revision
	c.lastSyncedRev = next.Summary.Revision
	c.needsBootstrap = false
	return c.summary, nil
}

func (c *runCounter) applyDeltaLocked(d runDelta) {
	c.summary.Requests += d.Requests
	c.summary.Success += d.Success
	c.summary.Errors += d.Errors
	c.summary.Canceled += d.Canceled
	c.summary.Intercepted += d.Intercepted
	c.summary.PromptTokens += d.PromptTokens
	c.summary.CandidatesTokens += d.CandidatesTokens
	c.summary.TotalTokens += d.TotalTokens
	c.summary.CachedTokens += d.CachedTokens
	c.summary.ThoughtTokens += d.ThoughtTokens
	c.summary.ToolInputTokens += d.ToolInputTokens
	c.summary.TPSSamples += d.TPSSamples
	c.summary.TPSOutputTokens += d.TPSOutputTokens
	c.summary.TPSOutputMs += d.TPSOutputMs
	c.summary.PricedRequests += d.PricedRequests
	c.summary.UnpricedExpressRequests += d.UnpricedExpressRequests
	c.summary.CNYRequests += d.CNYRequests
	c.totalMs += d.TotalMs
	c.upstreamMs += d.UpstreamMs
	c.upstreamCount += d.UpstreamCount
	c.attemptMs += d.AttemptMs
	c.attemptCount += d.AttemptCount
	c.costUSD += d.CostUSD
	c.costCNY += d.CostCNY
}

func (c *runCounter) record(rec db.UsageRecord) {
	d := deltaFromRecord(rec)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyDeltaLocked(d)
	c.pendingDelta.add(d)
	if rec.PersonalDirect {
		c.personal.add(d)
		c.pendingPersonalDelta.add(d)
	}
	c.summary.Revision++
}

func (c *runCounter) snapshot() RunSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.summary
	if s.TPSOutputMs > 0 {
		value := float64(s.TPSOutputTokens) * 1000 / float64(s.TPSOutputMs)
		s.AvgTPS = &value
	}
	if s.CNYRequests > 0 {
		amount := c.costCNY
		s.CostCNY = &amount
	}
	if s.PricedRequests > 0 {
		amount := c.costUSD
		s.CostUSD = &amount
	}
	if s.Requests > 0 {
		s.AvgTotalMs = float64(c.totalMs) / float64(s.Requests)
	}
	if c.upstreamCount > 0 {
		s.AvgUpstreamTTFBMs = float64(c.upstreamMs) / float64(c.upstreamCount)
	}
	if c.attemptCount > 0 {
		s.AvgAttemptTTFBMs = float64(c.attemptMs) / float64(c.attemptCount)
	}
	return s
}

func (c *runCounter) publicSnapshot() RunSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.personal
	subInt := func(total, part int64) int64 {
		if total <= part {
			return 0
		}
		return total - part
	}
	subFloat := func(total, part float64) float64 {
		if total <= part {
			return 0
		}
		return total - part
	}
	s := RunSummary{
		StartedAt:               c.summary.StartedAt,
		Since:                   c.summary.Since,
		Revision:                c.summary.Revision,
		Requests:                subInt(c.summary.Requests, p.Requests),
		Success:                 subInt(c.summary.Success, p.Success),
		Errors:                  subInt(c.summary.Errors, p.Errors),
		Canceled:                subInt(c.summary.Canceled, p.Canceled),
		Intercepted:             subInt(c.summary.Intercepted, p.Intercepted),
		PromptTokens:            subInt(c.summary.PromptTokens, p.PromptTokens),
		CandidatesTokens:        subInt(c.summary.CandidatesTokens, p.CandidatesTokens),
		TotalTokens:             subInt(c.summary.TotalTokens, p.TotalTokens),
		CachedTokens:            subInt(c.summary.CachedTokens, p.CachedTokens),
		ThoughtTokens:           subInt(c.summary.ThoughtTokens, p.ThoughtTokens),
		ToolInputTokens:         subInt(c.summary.ToolInputTokens, p.ToolInputTokens),
		TPSSamples:              subInt(c.summary.TPSSamples, p.TPSSamples),
		TPSOutputTokens:         subInt(c.summary.TPSOutputTokens, p.TPSOutputTokens),
		TPSOutputMs:             subInt(c.summary.TPSOutputMs, p.TPSOutputMs),
		PricedRequests:          subInt(c.summary.PricedRequests, p.PricedRequests),
		UnpricedExpressRequests: subInt(c.summary.UnpricedExpressRequests, p.UnpricedExpressRequests),
		CNYRequests:             subInt(c.summary.CNYRequests, p.CNYRequests),
	}
	totalMs := subInt(c.totalMs, p.TotalMs)
	upstreamMs := subInt(c.upstreamMs, p.UpstreamMs)
	upstreamCount := subInt(c.upstreamCount, p.UpstreamCount)
	attemptMs := subInt(c.attemptMs, p.AttemptMs)
	attemptCount := subInt(c.attemptCount, p.AttemptCount)
	costUSD := subFloat(c.costUSD, p.CostUSD)
	costCNY := subFloat(c.costCNY, p.CostCNY)

	if s.TPSOutputMs > 0 && s.TPSSamples > 0 {
		value := float64(s.TPSOutputTokens) * 1000 / float64(s.TPSOutputMs)
		s.AvgTPS = &value
	}
	if s.CNYRequests > 0 {
		amount := costCNY
		s.CostCNY = &amount
	}
	if s.PricedRequests > 0 {
		amount := costUSD
		s.CostUSD = &amount
	}
	if s.Requests > 0 {
		s.AvgTotalMs = float64(totalMs) / float64(s.Requests)
	}
	if upstreamCount > 0 {
		s.AvgUpstreamTTFBMs = float64(upstreamMs) / float64(upstreamCount)
	}
	if attemptCount > 0 {
		s.AvgAttemptTTFBMs = float64(attemptMs) / float64(attemptCount)
	}
	return s
}

// RunSnapshot 返回包含未刷盘增量在内的当前运行统计快照。
func RunSnapshot() RunSummary { return currentRun.snapshot() }

// PublicRunSnapshot 返回排除个人网关流量后的公开运行统计快照。
func PublicRunSnapshot() RunSummary { return currentRun.publicSnapshot() }

// ResetRunChecked 重置运行统计并同步写入数据库。
func ResetRunChecked() (RunSummary, error) { return currentRun.resetChecked(false) }
