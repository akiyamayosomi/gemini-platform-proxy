package db

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
)

// UsageRecord 是一次请求的完整统计记录，对应 usage_log 表的一行。
// TS 使用 Unix 秒；各耗时字段单位均为毫秒。
type UsageRecord struct {
	ID int64 // 请求开始时预分配的记录编号；为 0 时由数据库自增生成。
	UsageAccounting
	TS    int64
	ReqID string
	Model string
	// RequestedModel 是客户端传入的原始模型名（可能带有 -假流式 / -抗截断 等变体后缀）。
	RequestedModel string
	Family         string
	APIKeyName     string
	UseID          string
	NodeName       string
	NodeURI        string
	Streaming      bool
	// ResponseMode 是客户端实际接收形态：增量 / 聚合 / 单次。
	ResponseMode string
	// AntiTruncate 标记是否启用抗截断模式。
	AntiTruncate bool
	// AntiTruncateTransport 记录合成工具传输方式：空串表示未启用，tool-transport 表示正文经工具参数传输并还原。
	AntiTruncateTransport string
	ToolTransportAudit    string
	// Integrity 是响应完整性根因分类：complete / length / content_filter /
	// tool_calls / empty / incomplete；空串表示未产出响应。
	Integrity        string
	Success          bool
	StatusCode       int
	ErrorReason      string
	PromptTokens     int
	CandidatesTokens int
	TotalTokens      int
	TotalMs          int64
	TTFBMs           int64
	// UpstreamTTFBMs 为请求发起到收到上游首字节的耗时；AttemptTTFBMs 为最终成功尝试的首字节耗时；TTFBMs 为客户端首帧耗时。
	UpstreamTTFBMs int64
	AttemptTTFBMs  int64
	OutputMs       int64
	// FinishReason 记录上游返回的原始终止原因（如 STOP、MAX_TOKENS、SAFETY），不参与 Success 判定。
	FinishReason          string
	ContinuationTriggered bool
	ContinuationSegments  int
	RateLimits            int
	PersonalDirect        bool
}

// UsageHistoryItem 是历史请求列表中的单条记录（用于前端分页展示）。
type UsageHistoryItem struct {
	UsageAccounting
	ID                    int64
	TS                    int64
	ReqID                 string
	Model                 string
	RequestedModel        string
	Family                string
	APIKeyName            string
	UseID                 string
	NodeName              string
	NodeURI               string
	Streaming             bool
	ResponseMode          string
	AntiTruncate          bool
	AntiTruncateTransport string
	ToolTransportAudit    string
	Integrity             string
	Success               bool
	StatusCode            int
	ErrorReason           string
	PromptTokens          int
	CandidatesTokens      int
	TotalTokens           int
	TotalMs               int64
	TTFBMs                int64
	UpstreamTTFBMs        int64
	AttemptTTFBMs         int64
	OutputMs              int64
	FinishReason          string
	ContinuationTriggered bool
	ContinuationSegments  int
	PersonalDirect        bool
}

// UsageAccounting 记录请求的 Token 细分用量与计费金额。
type UsageAccounting struct {
	CostCNY         *float64 `json:"cost_cny"`
	ExchangeRate    *float64 `json:"exchange_rate"`
	Channel         string   `json:"channel"`
	UsageSource     string   `json:"usage_source"`
	CachedTokens    int      `json:"cached_tokens"`
	ThoughtTokens   int      `json:"thought_tokens"`
	ToolInputTokens int      `json:"tool_input_tokens"`
	UsageMetadata   string   `json:"usage_metadata"`
	CostUSD         *float64 `json:"cost_usd"`
	CostDetails     string   `json:"cost_details"`
}

// UsageHistoryPage 是分页响应的数据载体。
type UsageHistoryPage struct {
	Items []UsageHistoryItem
	Total int64
	Page  int
	Limit int
}

// History 返回按时间倒序分页的历史请求记录；page 从 1 开始，limit 每页条数（默认 20，上限 200）。
func (s *UsageStore) History(page, limit int) (UsageHistoryPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	var total int64
	if err := s.readDB().QueryRow("SELECT COUNT(*) FROM usage_log").Scan(&total); err != nil {
		return UsageHistoryPage{}, err
	}
	offset := (page - 1) * limit
	rows, err := s.readDB().Query(`
		SELECT id, ts, req_id, model, requested_model, family, api_key_name, useid, node_name, node_uri,
			streaming, response_mode, anti_truncate, anti_truncate_transport, tool_transport_audit, integrity, success,
			status_code, error_reason, prompt_tokens, candidates_tokens, total_tokens,
			total_ms, ttfb_ms, upstream_ttfb_ms, attempt_ttfb_ms, output_ms, finish_reason,
			channel, usage_source, cached_tokens, thought_tokens, tool_input_tokens, usage_metadata, cost_usd, cost_details, cost_cny, exchange_rate,
			continuation_triggered, continuation_segments, is_personal
		FROM usage_log ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return UsageHistoryPage{}, err
	}
	defer func() { _ = rows.Close() }()

	var out []UsageHistoryItem
	for rows.Next() {
		var it UsageHistoryItem
		var streaming, success, antiTruncate, continuationTriggered, isPersonal int
		if err := rows.Scan(&it.ID, &it.TS, &it.ReqID, &it.Model, &it.RequestedModel, &it.Family,
			&it.APIKeyName, &it.UseID, &it.NodeName, &it.NodeURI, &streaming, &it.ResponseMode,
			&antiTruncate, &it.AntiTruncateTransport, &it.ToolTransportAudit, &it.Integrity, &success, &it.StatusCode, &it.ErrorReason,
			&it.PromptTokens, &it.CandidatesTokens, &it.TotalTokens,
			&it.TotalMs, &it.TTFBMs, &it.UpstreamTTFBMs, &it.AttemptTTFBMs, &it.OutputMs, &it.FinishReason,
			&it.Channel, &it.UsageSource, &it.CachedTokens, &it.ThoughtTokens, &it.ToolInputTokens, &it.UsageMetadata, &it.CostUSD, &it.CostDetails, &it.CostCNY, &it.ExchangeRate,
			&continuationTriggered, &it.ContinuationSegments, &isPersonal); err != nil {
			return UsageHistoryPage{}, err
		}
		it.Streaming = streaming != 0
		it.Success = success != 0
		it.AntiTruncate = antiTruncate != 0
		it.ContinuationTriggered = continuationTriggered != 0
		it.PersonalDirect = isPersonal != 0
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return UsageHistoryPage{}, err
	}
	return UsageHistoryPage{Items: out, Total: total, Page: page, Limit: limit}, nil
}

// ResetAll 清空 usage_log 全部记录，返回删除行数。
func (s *UsageStore) ResetAll() (int64, error) {
	return s.reset("DELETE FROM usage_log")
}

// UsageSummary 是某时间范围内的汇总指标。
type UsageSummary struct {
	CachedTokens            int64    `json:"cached_tokens"`
	ThoughtTokens           int64    `json:"thought_tokens"`
	ToolInputTokens         int64    `json:"tool_input_tokens"`
	CostCNY                 *float64 `json:"cost_cny"`
	CNYRequests             int      `json:"cny_requests"`
	Canceled                int      `json:"canceled"`
	CostUSD                 *float64 `json:"cost_usd"`
	PricedRequests          int      `json:"priced_requests"`
	UnpricedExpressRequests int      `json:"unpriced_express_requests"`
	Requests                int      `json:"requests"`
	Success                 int      `json:"success"`
	Errors                  int      `json:"errors"`
	RateLimits              int      `json:"rate_limits"`
	PromptTokens            int      `json:"prompt_tokens"`
	CandidatesTokens        int      `json:"candidates_tokens"`
	TotalTokens             int      `json:"total_tokens"`
	AvgTotalMs              float64  `json:"avg_total_ms"`
	AvgTTFBMs               float64  `json:"avg_ttfb_ms"`
	AvgOutputMs             float64  `json:"avg_output_ms"`
	// 两项平均值仅统计大于 0 的有效样本。
	AvgUpstreamTTFBMs float64 `json:"avg_upstream_ttfb_ms"`
	AvgAttemptTTFBMs  float64 `json:"avg_attempt_ttfb_ms"`
}

// UsageRow 是按某个维度（模型/API Key/节点）分组的聚合行。
type UsageRow struct {
	Name              string   `json:"name"`
	Requests          int      `json:"requests"`
	Success           int      `json:"success"`
	Errors            int      `json:"errors"`
	RateLimits        int      `json:"rate_limits"`
	PromptTokens      int      `json:"prompt_tokens"`
	CandidatesTokens  int      `json:"candidates_tokens"`
	TotalTokens       int      `json:"total_tokens"`
	AvgUpstreamTTFBMs float64  `json:"avg_upstream_ttfb_ms"`
	CostUSD           *float64 `json:"cost_usd"`
	CostCNY           *float64 `json:"cost_cny"`
	// RawURI 在按节点分组时记录节点的 node_uri；为空时由上层按节点名匹配。
	RawURI string `json:"raw_uri"`
	// Locked 仅在按节点分组时由 API 层增强填充：该节点是否处于防删锁状态。
	Locked bool `json:"locked"`
	// Disabled 仅在按节点分组时由 API 层增强填充：该节点当前是否被禁用。
	Disabled bool `json:"disabled"`
}

// UsagePoint 是趋势序列的一个数据点：bucket 为桶起始的 Unix 秒。
type UsagePoint struct {
	Ts                int64    `json:"ts"`
	Requests          int      `json:"requests"`
	Success           int      `json:"success"`
	Errors            int      `json:"errors"`
	RateLimits        int      `json:"rate_limits"`
	PromptTokens      int      `json:"prompt_tokens"`
	CandidatesTokens  int      `json:"candidates_tokens"`
	TotalTokens       int      `json:"total_tokens"`
	AvgUpstreamTTFBMs float64  `json:"avg_upstream_ttfb_ms"`
	CostUSD           *float64 `json:"cost_usd"`
	CostCNY           *float64 `json:"cost_cny"`
}

// UsageStore 是 usage_log 表的读写仓储。由 db.Open 建立的单连接 SQLite 实例驱动，
// 不持有包级状态，线程安全由底层 *sql.DB 保证。
type UsageStore struct {
	db                          *sql.DB
	reader                      *sql.DB
	statsRevision               atomic.Uint64
	recordIDMu                  sync.Mutex
	nextRecordID, recordIDLimit int64
}

// RecentExpressExitSuccesses 按节点 URI 返回 ts >= since 的 Express 成功时间戳列表（倒序）。
func (s *UsageStore) RecentExpressExitSuccesses(since int64) (map[string][]int64, error) {
	rows, err := s.readDB().Query(`
		SELECT node_uri, ts FROM usage_log
		WHERE ts >= ? AND success = 1 AND channel = 'express' AND node_uri <> ''
		ORDER BY ts DESC`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := make(map[string][]int64)
	for rows.Next() {
		var uri string
		var at int64
		if err := rows.Scan(&uri, &at); err != nil {
			return nil, err
		}
		history[uri] = append(history[uri], at)
	}
	return history, rows.Err()
}

// usageInsertSQL 是单条写入语句，Insert 与 InsertBatch 共用，避免列清单漂移。
const usageInsertSQL = `
	INSERT INTO usage_log (id, ts, req_id, model, requested_model, family, api_key_name, useid, node_name, node_uri,
		streaming, response_mode, anti_truncate, anti_truncate_transport, tool_transport_audit, integrity, success,
		status_code, error_reason, prompt_tokens, candidates_tokens, total_tokens,
		total_ms, ttfb_ms, upstream_ttfb_ms, attempt_ttfb_ms, output_ms, finish_reason,
		channel, usage_source, cached_tokens, thought_tokens, tool_input_tokens, usage_metadata, cost_usd, cost_details, cost_cny, exchange_rate,
		continuation_triggered, continuation_segments, rate_limits, is_personal)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// recArgs 将记录展开为与 usageInsertSQL 占位符顺序一致的绑定参数。
func recArgs(rec UsageRecord, success int) []any {
	streaming := 0
	if rec.Streaming {
		streaming = 1
	}
	antiTruncate := 0
	if rec.AntiTruncate {
		antiTruncate = 1
	}
	continuationTriggered := 0
	if rec.ContinuationTriggered {
		continuationTriggered = 1
	}
	isPersonal := 0
	if rec.PersonalDirect {
		isPersonal = 1
	}
	var id any
	if rec.ID > 0 {
		id = rec.ID
	}
	rateLimits := max(int64(rec.RateLimits), extractAuditRateLimits(rec.ToolTransportAudit, rec.StatusCode))
	return []any{
		id, rec.TS, rec.ReqID, rec.Model, rec.RequestedModel, rec.Family, rec.APIKeyName, rec.UseID,
		rec.NodeName, rec.NodeURI, streaming, rec.ResponseMode, antiTruncate,
		rec.AntiTruncateTransport, rec.ToolTransportAudit, rec.Integrity, success,
		rec.StatusCode, rec.ErrorReason, rec.PromptTokens, rec.CandidatesTokens, rec.TotalTokens,
		rec.TotalMs, rec.TTFBMs, rec.UpstreamTTFBMs, rec.AttemptTTFBMs, rec.OutputMs, rec.FinishReason,
		rec.Channel, rec.UsageSource, rec.CachedTokens, rec.ThoughtTokens, rec.ToolInputTokens, rec.UsageMetadata, rec.CostUSD, rec.CostDetails, rec.CostCNY, rec.ExchangeRate,
		continuationTriggered, rec.ContinuationSegments, rateLimits, isPersonal,
	}
}

// 聚合查询共用的 SELECT 表达式片段（Aggregate/grouped/DailySeries 复用，避免口径漂移）。
const (
	exprSuccess      = "COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0)"
	exprErrors       = "COALESCE(SUM(CASE WHEN success=0 THEN 1 ELSE 0 END), 0)"
	exprRateLimits   = "COALESCE(SUM(rate_limits), 0)"
	exprPrompt       = "COALESCE(SUM(prompt_tokens), 0)"
	exprCand         = "COALESCE(SUM(candidates_tokens), 0)"
	exprTotal        = "COALESCE(SUM(total_tokens), 0)"
	exprAvgUpTTFB    = "COALESCE(AVG(CASE WHEN upstream_ttfb_ms > 0 THEN upstream_ttfb_ms END), 0)"
	exprCostUSD      = "SUM(cost_usd)"
	exprCostCNY      = "SUM(cost_cny)"
)

// NewUsageStore 构造 UsageStore。database 必须已 Open 并完成表结构初始化。
func NewUsageStore(database *sql.DB) *UsageStore {
	return &UsageStore{db: database}
}

// NewUsageStoreWithReader 构造读写分离的 UsageStore，连接池生命周期由调用方管理。
func NewUsageStoreWithReader(database, reader *sql.DB) *UsageStore {
	return &UsageStore{db: database, reader: reader}
}

func (s *UsageStore) readDB() *sql.DB {
	if s.reader != nil {
		return s.reader
	}
	return s.db
}

func (s *UsageStore) StatsRevision() uint64 { return s.statsRevision.Load() }

// Close 关闭底层数据库连接（仅对 NewMemoryStore 创建的实例有意义；
// 由 db.Open 创建的实例关闭权归调用方持有的 *sql.DB）。
func (s *UsageStore) Close() error {
	if s != nil && s.db != nil {
		return s.db.Close()
	}
	return nil
}

// NewMemoryStore 构造一个内存态 UsageStore（sqlite :memory:），供测试与未注入场景使用。
func NewMemoryStore() (*UsageStore, error) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	// :memory: 数据库绑定于单连接，保持最大连接数为 1。
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	if err := createTables(database); err != nil {
		_ = database.Close()
		return nil, err
	}
	return &UsageStore{db: database}, nil
}

// Insert 写入单条统计记录。
func (s *UsageStore) Insert(rec UsageRecord) error {
	success := 0
	if rec.Success {
		success = 1
	}
	_, err := s.db.Exec(usageInsertSQL, recArgs(rec, success)...)
	if err != nil {
		return err
	}
	return nil
}

// InsertBatch 在单事务内批量写入统计记录，显著降低高并发下的写放大。
func (s *UsageStore) InsertBatch(recs []UsageRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(usageInsertSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, rec := range recs {
		success := 0
		if rec.Success {
			success = 1
		}
		if _, err = stmt.Exec(recArgs(rec, success)...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

// Aggregate 返回 [from, to) 时间范围内的汇总指标。from/to 为 Unix 秒；to<=from 时返回零值。
func (s *UsageStore) Aggregate(from, to int64) (UsageSummary, error) {
	var sum UsageSummary
	if to <= from {
		return sum, nil
	}
	q := fmt.Sprintf(`
	SELECT COUNT(*), %s, %s, %s, %s, %s, %s,
		COALESCE(AVG(total_ms), 0),
		COALESCE(AVG(ttfb_ms), 0),
		COALESCE(AVG(output_ms), 0),
		%s,
		COALESCE(AVG(CASE WHEN attempt_ttfb_ms > 0 THEN attempt_ttfb_ms END), 0),
		COALESCE(SUM(CASE WHEN success=0 AND status_code=499 THEN 1 ELSE 0 END),0),
		%s, COUNT(cost_usd), %s, COUNT(cost_cny),
		COALESCE(SUM(CASE WHEN channel='express' AND cost_usd IS NULL THEN 1 ELSE 0 END),0),
		COALESCE(SUM(cached_tokens),0), COALESCE(SUM(thought_tokens),0), COALESCE(SUM(tool_input_tokens),0)
	FROM usage_log WHERE ts >= ? AND ts < ?`,
		exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprAvgUpTTFB, exprCostUSD, exprCostCNY)
	err := s.readDB().QueryRow(q, from, to).Scan(
		&sum.Requests, &sum.Success, &sum.Errors, &sum.RateLimits,
		&sum.PromptTokens, &sum.CandidatesTokens, &sum.TotalTokens,
		&sum.AvgTotalMs, &sum.AvgTTFBMs, &sum.AvgOutputMs, &sum.AvgUpstreamTTFBMs, &sum.AvgAttemptTTFBMs,
		&sum.Canceled, &sum.CostUSD, &sum.PricedRequests, &sum.CostCNY, &sum.CNYRequests, &sum.UnpricedExpressRequests,
		&sum.CachedTokens, &sum.ThoughtTokens, &sum.ToolInputTokens)
	if err != nil {
		return sum, err
	}
	return sum, nil
}

// ByModel 返回 [from, to) 范围内按模型分组的聚合行，按请求数降序。
func (s *UsageStore) ByModel(from, to int64) ([]UsageRow, error) {
	return s.grouped(from, to, "model")
}

// ByKey 返回 [from, to) 范围内按 API Key 名称分组的聚合行，按请求数降序。
func (s *UsageStore) ByKey(from, to int64) ([]UsageRow, error) {
	return s.grouped(from, to, "api_key_name")
}

// ByNode 返回 [from, to) 范围内按代理节点分组的聚合行，按请求数降序。
// 分组键优先取 node_uri，为空时取 node_name。
func (s *UsageStore) ByNode(from, to int64) ([]UsageRow, error) {
	return s.ByNodeContext(context.Background(), from, to)
}

func (s *UsageStore) ByNodeContext(ctx context.Context, from, to int64) ([]UsageRow, error) {
	return s.byNode(ctx, from, to, false)
}

func (s *UsageStore) PoolUsageByNode(ctx context.Context, from, to int64) ([]UsageRow, error) {
	return s.byNode(ctx, from, to, true)
}

func (s *UsageStore) byNode(ctx context.Context, from, to int64, current bool) ([]UsageRow, error) {
	if to <= from {
		return nil, nil
	}
	source := "usage_log"
	if current {
		source = `(SELECT * FROM usage_log WHERE node_uri IN (SELECT raw_uri FROM nodes)
		OR (node_uri='' AND node_name IN (SELECT name FROM nodes)))`
	}
	q := fmt.Sprintf(`
	SELECT COALESCE(NULLIF(node_uri, ''), node_name) AS k, MAX(node_name), MAX(node_uri),
		COUNT(*), %s, %s, %s, %s, %s, %s, %s, %s, %s
	FROM %s WHERE ts >= ? AND ts < ?
	GROUP BY k ORDER BY COUNT(*) DESC`,
		exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprAvgUpTTFB, exprCostUSD, exprCostCNY, source)
	rows, err := s.readDB().QueryContext(ctx, q, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []UsageRow
	for rows.Next() {
		var r UsageRow
		var groupKey, uri string
		if err := rows.Scan(&groupKey, &r.Name, &uri, &r.Requests, &r.Success, &r.Errors, &r.RateLimits,
			&r.PromptTokens, &r.CandidatesTokens, &r.TotalTokens, &r.AvgUpstreamTTFBMs, &r.CostUSD, &r.CostCNY); err != nil {
			return nil, err
		}
		if uri != "" {
			r.RawURI = uri
		} else {
			r.RawURI = ""
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// grouped 是 ByModel/ByKey 的公共实现。
func (s *UsageStore) grouped(from, to int64, col string) ([]UsageRow, error) {
	if to <= from {
		return nil, nil
	}
	q := fmt.Sprintf(`
	SELECT %s, COUNT(*), %s, %s, %s, %s, %s, %s, %s, %s, %s
	FROM usage_log WHERE ts >= ? AND ts < ?
	GROUP BY %s ORDER BY COUNT(*) DESC`,
		col, exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprAvgUpTTFB, exprCostUSD, exprCostCNY, col)
	rows, err := s.readDB().Query(q, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []UsageRow
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.Name, &r.Requests, &r.Success, &r.Errors, &r.RateLimits,
			&r.PromptTokens, &r.CandidatesTokens, &r.TotalTokens, &r.AvgUpstreamTTFBMs, &r.CostUSD, &r.CostCNY); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DailySeries 返回 [from, to) 范围内按固定桶长（秒）聚合的趋势序列，升序。
// bucketSec 例如 86400（按天）或 3600（按小时）；<=0 时回退为 86400。
func (s *UsageStore) DailySeries(from, to int64, bucketSec int64) ([]UsagePoint, error) {
	if to <= from {
		return nil, nil
	}
	if bucketSec <= 0 {
		bucketSec = 86400
	}
	q := fmt.Sprintf(`
	SELECT (ts / ?) * ? AS bucket, COUNT(*), %s, %s, %s, %s, %s, %s, %s, %s, %s
	FROM usage_log WHERE ts >= ? AND ts < ?
	GROUP BY bucket ORDER BY bucket ASC`,
		exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprAvgUpTTFB, exprCostUSD, exprCostCNY)
	rows, err := s.readDB().Query(q, bucketSec, bucketSec, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []UsagePoint
	for rows.Next() {
		var p UsagePoint
		if err := rows.Scan(&p.Ts, &p.Requests, &p.Success, &p.Errors, &p.RateLimits,
			&p.PromptTokens, &p.CandidatesTokens, &p.TotalTokens, &p.AvgUpstreamTTFBMs, &p.CostUSD, &p.CostCNY); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ResetOlderThan 删除 ts < cutoff 的统计记录，返回删除行数。
func (s *UsageStore) ResetOlderThan(cutoff int64) (int64, error) {
	return s.reset("DELETE FROM usage_log WHERE ts < ?", cutoff)
}

func (s *UsageStore) reset(q string, args ...any) (int64, error) {
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	s.statsRevision.Add(1)
	return n, nil
}
