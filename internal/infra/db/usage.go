package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
	DiscordUserID         string
	ClientIP              string
	LocalIntercept        bool `json:"local_intercept"`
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
	DiscordUserID         string
	ClientIP              string
	LocalIntercept        bool `json:"local_intercept"`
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
			continuation_triggered, continuation_segments, is_personal, discord_user_id, client_ip, local_intercept
		FROM usage_log ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return UsageHistoryPage{}, err
	}
	defer func() { _ = rows.Close() }()

	var out []UsageHistoryItem
	for rows.Next() {
		var it UsageHistoryItem
		var streaming, success, antiTruncate, continuationTriggered, isPersonal, localIntercept int
		if err := rows.Scan(&it.ID, &it.TS, &it.ReqID, &it.Model, &it.RequestedModel, &it.Family,
			&it.APIKeyName, &it.UseID, &it.NodeName, &it.NodeURI, &streaming, &it.ResponseMode,
			&antiTruncate, &it.AntiTruncateTransport, &it.ToolTransportAudit, &it.Integrity, &success, &it.StatusCode, &it.ErrorReason,
			&it.PromptTokens, &it.CandidatesTokens, &it.TotalTokens,
			&it.TotalMs, &it.TTFBMs, &it.UpstreamTTFBMs, &it.AttemptTTFBMs, &it.OutputMs, &it.FinishReason,
			&it.Channel, &it.UsageSource, &it.CachedTokens, &it.ThoughtTokens, &it.ToolInputTokens, &it.UsageMetadata, &it.CostUSD, &it.CostDetails, &it.CostCNY, &it.ExchangeRate,
			&continuationTriggered, &it.ContinuationSegments, &isPersonal, &it.DiscordUserID, &it.ClientIP, &localIntercept); err != nil {
			return UsageHistoryPage{}, err
		}
		it.Streaming = streaming != 0
		it.Success = success != 0
		it.AntiTruncate = antiTruncate != 0
		it.ContinuationTriggered = continuationTriggered != 0
		it.PersonalDirect = isPersonal != 0
		it.LocalIntercept = localIntercept != 0
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return UsageHistoryPage{}, err
	}
	return UsageHistoryPage{Items: out, Total: total, Page: page, Limit: limit}, nil
}

// usageRecordSelectCols 是单条请求全列查询的列清单，GetByID、GetByReqID 与 QueryByIdentity 共用以避免列漂移。
const usageRecordSelectCols = `id, ts, req_id, model, requested_model, family, api_key_name, useid, node_name, node_uri,
	streaming, response_mode, anti_truncate, anti_truncate_transport, tool_transport_audit, integrity, success,
	status_code, error_reason, prompt_tokens, candidates_tokens, total_tokens,
	total_ms, ttfb_ms, upstream_ttfb_ms, attempt_ttfb_ms, output_ms, finish_reason,
	channel, usage_source, cached_tokens, thought_tokens, tool_input_tokens, usage_metadata, cost_usd, cost_details, cost_cny, exchange_rate,
	continuation_triggered, continuation_segments, rate_limits, is_personal, discord_user_id, client_ip, local_intercept`

// scanUsageRecord 按 usageRecordSelectCols 顺序将单行扫描到 UsageRecord。
func scanUsageRecord(scan func(dest ...any) error) (UsageRecord, error) {
	var rec UsageRecord
	var streaming, success, antiTruncate, continuationTriggered, isPersonal, localIntercept int
	if err := scan(
		&rec.ID, &rec.TS, &rec.ReqID, &rec.Model, &rec.RequestedModel, &rec.Family,
		&rec.APIKeyName, &rec.UseID, &rec.NodeName, &rec.NodeURI,
		&streaming, &rec.ResponseMode, &antiTruncate, &rec.AntiTruncateTransport,
		&rec.ToolTransportAudit, &rec.Integrity, &success,
		&rec.StatusCode, &rec.ErrorReason, &rec.PromptTokens, &rec.CandidatesTokens, &rec.TotalTokens,
		&rec.TotalMs, &rec.TTFBMs, &rec.UpstreamTTFBMs, &rec.AttemptTTFBMs, &rec.OutputMs, &rec.FinishReason,
		&rec.Channel, &rec.UsageSource, &rec.CachedTokens, &rec.ThoughtTokens, &rec.ToolInputTokens,
		&rec.UsageMetadata, &rec.CostUSD, &rec.CostDetails, &rec.CostCNY, &rec.ExchangeRate,
		&continuationTriggered, &rec.ContinuationSegments, &rec.RateLimits, &isPersonal, &rec.DiscordUserID, &rec.ClientIP, &localIntercept,
	); err != nil {
		return UsageRecord{}, err
	}
	rec.Streaming = streaming != 0
	rec.Success = success != 0
	rec.AntiTruncate = antiTruncate != 0
	rec.ContinuationTriggered = continuationTriggered != 0
	rec.PersonalDirect = isPersonal != 0
	rec.LocalIntercept = localIntercept != 0
	return rec, nil
}

// GetByID 按记录编号（usage_log.id）读取单条完整请求记录；不存在时返回 (zero, false, nil)。
func (s *UsageStore) GetByID(id int64) (UsageRecord, bool, error) {
	if id <= 0 {
		return UsageRecord{}, false, nil
	}
	rec, err := scanUsageRecord(s.readDB().QueryRow(
		"SELECT "+usageRecordSelectCols+" FROM usage_log WHERE id = ?", id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageRecord{}, false, nil
	}
	if err != nil {
		return UsageRecord{}, false, err
	}
	return rec, true, nil
}

// GetByReqID 按 req_id 读取单条完整请求记录（若存在多条则取最新一条）；不存在时返回 (zero, false, nil)。
func (s *UsageStore) GetByReqID(reqID string) (UsageRecord, bool, error) {
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		return UsageRecord{}, false, nil
	}
	rec, err := scanUsageRecord(s.readDB().QueryRow(
		"SELECT "+usageRecordSelectCols+" FROM usage_log WHERE req_id = ? ORDER BY ts DESC, id DESC LIMIT 1", reqID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageRecord{}, false, nil
	}
	if err != nil {
		return UsageRecord{}, false, err
	}
	return rec, true, nil
}

// IdentityUsageSummary 汇总按项目 ID / Discord 用户身份检索命中的全部历史请求指标。
type IdentityUsageSummary struct {
	Total       int64    `json:"total"`
	Success     int64    `json:"success"`
	Errors      int64    `json:"errors"`
	Canceled    int64    `json:"canceled"`
	Intercepted int64    `json:"intercepted"`
	Total429    int64    `json:"total_429"`
	RecentIPs   []string `json:"recent_ips"`
}

func cleanIdentityFilterList(raw []string, skipAnonymous bool) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if skipAnonymous && strings.EqualFold(v, "anonymous") {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
		if len(out) >= 500 {
			break
		}
	}
	return out
}

// QueryByIdentity 按 useid IN (...) OR discord_user_id IN (...) 检索历史请求记录，
// 按 ts DESC, id DESC 排序并分页，同时汇总全部匹配行的核心指标与近期去重来源 IP。
func (s *UsageStore) QueryByIdentity(
	ctx context.Context,
	projectIDs []string,
	discordUserIDs []string,
	onlyFailed bool,
	limit, offset int,
) ([]UsageRecord, int, IdentityUsageSummary, error) {
	summary := IdentityUsageSummary{RecentIPs: []string{}}
	cleanProjects := cleanIdentityFilterList(projectIDs, true)
	cleanUsers := cleanIdentityFilterList(discordUserIDs, false)
	if len(cleanProjects) == 0 && len(cleanUsers) == 0 {
		return []UsageRecord{}, 0, summary, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	var conds []string
	baseArgs := make([]any, 0, len(cleanProjects)+len(cleanUsers))
	if len(cleanProjects) > 0 {
		ph := make([]string, len(cleanProjects))
		for i, id := range cleanProjects {
			ph[i] = "?"
			baseArgs = append(baseArgs, id)
		}
		conds = append(conds, "useid IN ("+strings.Join(ph, ",")+")")
	}
	if len(cleanUsers) > 0 {
		ph := make([]string, len(cleanUsers))
		for i, id := range cleanUsers {
			ph[i] = "?"
			baseArgs = append(baseArgs, id)
		}
		conds = append(conds, "discord_user_id IN ("+strings.Join(ph, ",")+")")
	}
	identityWhere := "(" + strings.Join(conds, " OR ") + ")"

	// 1. 汇总全部匹配行统计（不受 onlyFailed 与分页限制）。
	sumSQL := `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success <> 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 AND status_code = 499 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept <> 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE
				WHEN local_intercept = 0 THEN
					CASE
						WHEN status_code = 429 AND rate_limits < 1 THEN 1
						WHEN rate_limits > 0 THEN rate_limits
						ELSE 0
					END
				ELSE 0
			END), 0)
		FROM usage_log
		WHERE ` + identityWhere
	if err := s.readDB().QueryRowContext(ctx, sumSQL, baseArgs...).Scan(
		&summary.Total,
		&summary.Success,
		&summary.Errors,
		&summary.Canceled,
		&summary.Intercepted,
		&summary.Total429,
	); err != nil {
		return nil, 0, IdentityUsageSummary{}, err
	}
	if summary.Total == 0 {
		return []UsageRecord{}, 0, summary, nil
	}

	// 2. 近期去重来源 IP（按最近出现时间倒序，最多 20 个）。
	ipRows, err := s.readDB().QueryContext(ctx, `
		SELECT client_ip
		FROM usage_log
		WHERE `+identityWhere+` AND client_ip <> ''
		GROUP BY client_ip
		ORDER BY MAX(ts) DESC, MAX(id) DESC
		LIMIT 20`, baseArgs...)
	if err != nil {
		return nil, 0, IdentityUsageSummary{}, err
	}
	for ipRows.Next() {
		var ip string
		if scanErr := ipRows.Scan(&ip); scanErr != nil {
			_ = ipRows.Close()
			return nil, 0, IdentityUsageSummary{}, scanErr
		}
		if trimmed := strings.TrimSpace(ip); trimmed != "" {
			summary.RecentIPs = append(summary.RecentIPs, trimmed)
		}
	}
	if err := ipRows.Err(); err != nil {
		_ = ipRows.Close()
		return nil, 0, IdentityUsageSummary{}, err
	}
	_ = ipRows.Close()

	// 3. 分页查询记录明细。
	listWhere := identityWhere
	total := int(summary.Total)
	if onlyFailed {
		listWhere = identityWhere + " AND success = 0"
		if err := s.readDB().QueryRowContext(ctx,
			"SELECT COUNT(*) FROM usage_log WHERE "+listWhere, baseArgs...).Scan(&total); err != nil {
			return nil, 0, IdentityUsageSummary{}, err
		}
	}
	if total == 0 || offset >= total {
		return []UsageRecord{}, total, summary, nil
	}

	listArgs := make([]any, 0, len(baseArgs)+2)
	listArgs = append(listArgs, baseArgs...)
	listArgs = append(listArgs, limit, offset)
	rows, err := s.readDB().QueryContext(ctx,
		"SELECT "+usageRecordSelectCols+" FROM usage_log WHERE "+listWhere+" ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?",
		listArgs...)
	if err != nil {
		return nil, 0, IdentityUsageSummary{}, err
	}
	defer func() { _ = rows.Close() }()

	records := make([]UsageRecord, 0, min(limit, total-offset))
	for rows.Next() {
		rec, scanErr := scanUsageRecord(rows.Scan)
		if scanErr != nil {
			return nil, 0, IdentityUsageSummary{}, scanErr
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, IdentityUsageSummary{}, err
	}
	return records, total, summary, nil
}

// traceUsageCIDRScanLimit 是 CIDR 网段游标过滤时的最大扫描行数保护上限。
var traceUsageCIDRScanLimit = 100000

// TraceUsageFilter 定义运维记录追踪的多维组合查询条件（支持身份、单 IP / CIDR、节点、时间窗、结果及关键词）。
type TraceUsageFilter struct {
	ProjectIDs     []string
	DiscordUserIDs []string
	ClientIP       string
	ClientCIDR     string
	NodeKeyword    string
	FromTS         int64
	ToTS           int64
	Outcome        string // "", "failed", "upstream_failed", "intercepted", "canceled"
	OnlyFailed     bool
	StatusCode     int
	ModelKeyword   string
	ErrorKeyword   string
	Limit          int
	Offset         int
}

// TraceUsageSummary 汇总记录追踪命中的全部历史请求统计与关联维度。
type TraceUsageSummary struct {
	Total              int64    `json:"total"`
	Success            int64    `json:"success"`
	Errors             int64    `json:"errors"`
	Canceled           int64    `json:"canceled"`
	Intercepted        int64    `json:"intercepted"`
	Total429           int64    `json:"total_429"`
	AvgFirstMs         int64    `json:"avg_first_ms"`
	RecentIPs          []string `json:"recent_ips"`
	AssociatedProjects []string `json:"associated_projects"`
	AssociatedUsers    []string `json:"associated_users"`
	TruncatedScan      bool     `json:"truncated_scan,omitempty"`
}

func newEmptyTraceUsageSummary() TraceUsageSummary {
	return TraceUsageSummary{
		RecentIPs:          []string{},
		AssociatedProjects: []string{},
		AssociatedUsers:    []string{},
	}
}

// parseCIDRPrefix 解析任意合法的 IPv4/IPv6 CIDR 网段并归一化掩码（支持 ::ffff:x.x.x.x/n 映射段）。
func parseCIDRPrefix(raw string) (netip.Prefix, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Prefix{}, errors.New("CIDR 网段不能为空")
	}
	p, err := netip.ParsePrefix(trimmed)
	if err != nil || !p.IsValid() || p.Addr().Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("无效的 CIDR 网段格式: %s", trimmed)
	}
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), nil
}

// buildClientIPExactSQLCond 构造命中 IP 索引的精确等值条件，自动兼容规范化后的 IPv4/IPv6 形态。
func buildClientIPExactSQLCond(col, rawIP string) (string, []any) {
	trimmed := strings.TrimSpace(rawIP)
	if addr, ok := ParseClientIP(trimmed); ok {
		canon := addr.String()
		if canon == trimmed {
			return col + " = ?", []any{canon}
		}
		return col + " IN (?, ?)", []any{canon, trimmed}
	}
	return col + " = ?", []any{trimmed}
}

func effectiveTraceOutcome(outcome string, onlyFailed bool) string {
	o := strings.ToLower(strings.TrimSpace(outcome))
	if o == "" && onlyFailed {
		return "failed"
	}
	switch o {
	case "failed", "upstream_failed", "intercepted", "canceled":
		return o
	default:
		return ""
	}
}

func buildTraceUsageBaseSQLConds(f TraceUsageFilter, includeClientIP bool) ([]string, []any) {
	var conds []string
	var args []any

	cleanProjects := cleanIdentityFilterList(f.ProjectIDs, true)
	cleanUsers := cleanIdentityFilterList(f.DiscordUserIDs, false)
	if len(cleanProjects) > 0 || len(cleanUsers) > 0 {
		var idConds []string
		if len(cleanProjects) > 0 {
			ph := make([]string, len(cleanProjects))
			for i, id := range cleanProjects {
				ph[i] = "?"
				args = append(args, id)
			}
			idConds = append(idConds, "useid IN ("+strings.Join(ph, ",")+")")
		}
		if len(cleanUsers) > 0 {
			ph := make([]string, len(cleanUsers))
			for i, id := range cleanUsers {
				ph[i] = "?"
				args = append(args, id)
			}
			idConds = append(idConds, "discord_user_id IN ("+strings.Join(ph, ",")+")")
		}
		conds = append(conds, "("+strings.Join(idConds, " OR ")+")")
	}

	if includeClientIP {
		if rawIP := strings.TrimSpace(f.ClientIP); rawIP != "" {
			ipCond, ipArgs := buildClientIPExactSQLCond("client_ip", rawIP)
			conds = append(conds, ipCond)
			args = append(args, ipArgs...)
		}
	}

	if kw := strings.TrimSpace(f.NodeKeyword); kw != "" {
		pat := "%" + escapeSQLiteLike(strings.ToLower(kw)) + "%"
		conds = append(conds, `(LOWER(node_name) LIKE ? ESCAPE '\' OR LOWER(node_uri) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}
	if f.FromTS > 0 {
		conds = append(conds, "ts >= ?")
		args = append(args, f.FromTS)
	}
	if f.ToTS > 0 {
		conds = append(conds, "ts <= ?")
		args = append(args, f.ToTS)
	}
	if f.StatusCode > 0 {
		conds = append(conds, "status_code = ?")
		args = append(args, f.StatusCode)
	}
	if kw := strings.TrimSpace(f.ModelKeyword); kw != "" {
		pat := "%" + escapeSQLiteLike(strings.ToLower(kw)) + "%"
		conds = append(conds, `(LOWER(model) LIKE ? ESCAPE '\' OR LOWER(requested_model) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}
	if kw := strings.TrimSpace(f.ErrorKeyword); kw != "" {
		pat := "%" + escapeSQLiteLike(strings.ToLower(kw)) + "%"
		conds = append(conds, `LOWER(error_reason) LIKE ? ESCAPE '\'`)
		args = append(args, pat)
	}

	switch effectiveTraceOutcome(f.Outcome, f.OnlyFailed) {
	case "failed":
		conds = append(conds, "(success = 0 OR local_intercept <> 0)")
	case "upstream_failed":
		conds = append(conds, "(local_intercept = 0 AND success = 0 AND status_code <> 499)")
	case "intercepted":
		conds = append(conds, "local_intercept <> 0")
	case "canceled":
		conds = append(conds, "(local_intercept = 0 AND success = 0 AND status_code = 499)")
	}

	return conds, args
}

// QueryTraceUsage 支持单 IP、CIDR 网段、身份、节点与全局组合筛选的记录追踪查询：
// - 非 CIDR 模式全部走参数化 SQL，充分利用时间/身份/IP 索引；
// - CIDR 模式按时间窗与非空 client_ip 游标扫描并由 netip.Prefix 精准匹配 IPv4/IPv6（含扫描上限保护）。
func (s *UsageStore) QueryTraceUsage(ctx context.Context, f TraceUsageFilter) ([]UsageRecord, int, TraceUsageSummary, error) {
	summary := newEmptyTraceUsageSummary()
	if f.FromTS > 0 && f.ToTS > 0 && f.ToTS < f.FromTS {
		return []UsageRecord{}, 0, summary, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	if rawCIDR := strings.TrimSpace(f.ClientCIDR); rawCIDR != "" {
		prefix, err := parseCIDRPrefix(rawCIDR)
		if err != nil {
			return nil, 0, TraceUsageSummary{}, err
		}
		return s.queryTraceUsageByCIDR(ctx, f, prefix, limit, offset)
	}

	conds, baseArgs := buildTraceUsageBaseSQLConds(f, true)
	whereSQL := ""
	andPrefix := " WHERE "
	if len(conds) > 0 {
		whereSQL = " WHERE " + strings.Join(conds, " AND ")
		andPrefix = whereSQL + " AND "
	}

	// 1. 聚合核心统计与平均上游首字耗时。
	sumSQL := `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success <> 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 AND status_code = 499 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_intercept <> 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE
				WHEN local_intercept = 0 THEN
					CASE
						WHEN status_code = 429 AND rate_limits < 1 THEN 1
						WHEN rate_limits > 0 THEN rate_limits
						ELSE 0
					END
				ELSE 0
			END), 0),
			CAST(ROUND(COALESCE(AVG(CASE WHEN local_intercept = 0 AND upstream_ttfb_ms > 0 THEN upstream_ttfb_ms END), 0)) AS INTEGER)
		FROM usage_log` + whereSQL
	if err := s.readDB().QueryRowContext(ctx, sumSQL, baseArgs...).Scan(
		&summary.Total,
		&summary.Success,
		&summary.Errors,
		&summary.Canceled,
		&summary.Intercepted,
		&summary.Total429,
		&summary.AvgFirstMs,
	); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	if summary.Total == 0 {
		return []UsageRecord{}, 0, summary, nil
	}

	// 2. 关联去重维度：近期来源 IP（最多 20）、关联项目（最多 50）、关联 Discord 用户（最多 50）。
	var err error
	if summary.RecentIPs, err = s.queryDistinctRecentColumn(ctx,
		"SELECT client_ip FROM usage_log"+andPrefix+"client_ip <> '' GROUP BY client_ip ORDER BY MAX(ts) DESC, MAX(id) DESC LIMIT 20",
		baseArgs, false); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	if summary.AssociatedProjects, err = s.queryDistinctRecentColumn(ctx,
		"SELECT useid FROM usage_log"+andPrefix+"useid <> '' AND LOWER(useid) <> 'anonymous' GROUP BY useid ORDER BY MAX(ts) DESC, MAX(id) DESC LIMIT 50",
		baseArgs, true); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	if summary.AssociatedUsers, err = s.queryDistinctRecentColumn(ctx,
		"SELECT discord_user_id FROM usage_log"+andPrefix+"discord_user_id <> '' GROUP BY discord_user_id ORDER BY MAX(ts) DESC, MAX(id) DESC LIMIT 50",
		baseArgs, false); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}

	total := int(summary.Total)
	if offset >= total {
		return []UsageRecord{}, total, summary, nil
	}

	// 3. 分页查询记录明细。
	listArgs := make([]any, 0, len(baseArgs)+2)
	listArgs = append(listArgs, baseArgs...)
	listArgs = append(listArgs, limit, offset)
	rows, err := s.readDB().QueryContext(ctx,
		"SELECT "+usageRecordSelectCols+" FROM usage_log"+whereSQL+" ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?",
		listArgs...)
	if err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	defer func() { _ = rows.Close() }()

	records := make([]UsageRecord, 0, min(limit, total-offset))
	for rows.Next() {
		rec, scanErr := scanUsageRecord(rows.Scan)
		if scanErr != nil {
			return nil, 0, TraceUsageSummary{}, scanErr
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	return records, total, summary, nil
}

func (s *UsageStore) queryDistinctRecentColumn(ctx context.Context, query string, args []any, skipAnonymous bool) ([]string, error) {
	rows, err := s.readDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []string{}
	seen := make(map[string]struct{})
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if skipAnonymous && strings.EqualFold(v, "anonymous") {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *UsageStore) queryTraceUsageByCIDR(
	ctx context.Context,
	f TraceUsageFilter,
	prefix netip.Prefix,
	limit, offset int,
) ([]UsageRecord, int, TraceUsageSummary, error) {
	summary := newEmptyTraceUsageSummary()
	conds, args := buildTraceUsageBaseSQLConds(f, false)
	conds = append(conds, "client_ip <> ''")
	whereSQL := " WHERE " + strings.Join(conds, " AND ")

	var exactAddr netip.Addr
	hasExactIP := false
	rawExactIP := strings.TrimSpace(f.ClientIP)
	if rawExactIP != "" {
		if a, ok := ParseClientIP(rawExactIP); ok {
			exactAddr = a
			hasExactIP = true
		}
	}

	scanCap := traceUsageCIDRScanLimit
	if scanCap <= 0 {
		scanCap = 100000
	}
	queryArgs := make([]any, 0, len(args)+1)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, scanCap+1)

	rows, err := s.readDB().QueryContext(ctx,
		"SELECT "+usageRecordSelectCols+" FROM usage_log"+whereSQL+" ORDER BY ts DESC, id DESC LIMIT ?",
		queryArgs...)
	if err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	defer func() { _ = rows.Close() }()

	records := make([]UsageRecord, 0, limit)
	seenIPs := make(map[string]struct{}, 20)
	seenProjects := make(map[string]struct{}, 50)
	seenUsers := make(map[string]struct{}, 50)
	var (
		scanned    int
		firstMsSum int64
		firstMsCnt int64
	)

	for rows.Next() {
		scanned++
		if scanned > scanCap {
			summary.TruncatedScan = true
			break
		}
		rec, scanErr := scanUsageRecord(rows.Scan)
		if scanErr != nil {
			return nil, 0, TraceUsageSummary{}, scanErr
		}
		addr, ok := ParseClientIP(rec.ClientIP)
		if !ok || !prefix.Contains(addr) {
			continue
		}
		if rawExactIP != "" {
			if hasExactIP {
				if addr != exactAddr {
					continue
				}
			} else if strings.TrimSpace(rec.ClientIP) != rawExactIP {
				continue
			}
		}

		matchedIdx := int(summary.Total)
		summary.Total++
		if rec.LocalIntercept {
			summary.Intercepted++
		} else {
			if rec.Success {
				summary.Success++
			} else {
				summary.Errors++
				if rec.StatusCode == 499 {
					summary.Canceled++
				}
			}
			switch {
			case rec.StatusCode == 429 && rec.RateLimits < 1:
				summary.Total429++
			case rec.RateLimits > 0:
				summary.Total429 += int64(rec.RateLimits)
			}
			if rec.UpstreamTTFBMs > 0 {
				firstMsSum += rec.UpstreamTTFBMs
				firstMsCnt++
			}
		}

		if ip := strings.TrimSpace(rec.ClientIP); ip != "" && len(summary.RecentIPs) < 20 {
			if _, dup := seenIPs[ip]; !dup {
				seenIPs[ip] = struct{}{}
				summary.RecentIPs = append(summary.RecentIPs, ip)
			}
		}
		if pid := strings.TrimSpace(rec.UseID); pid != "" && !strings.EqualFold(pid, "anonymous") && len(summary.AssociatedProjects) < 50 {
			if _, dup := seenProjects[pid]; !dup {
				seenProjects[pid] = struct{}{}
				summary.AssociatedProjects = append(summary.AssociatedProjects, pid)
			}
		}
		if uid := strings.TrimSpace(rec.DiscordUserID); uid != "" && len(summary.AssociatedUsers) < 50 {
			if _, dup := seenUsers[uid]; !dup {
				seenUsers[uid] = struct{}{}
				summary.AssociatedUsers = append(summary.AssociatedUsers, uid)
			}
		}

		if matchedIdx >= offset && len(records) < limit {
			records = append(records, rec)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, TraceUsageSummary{}, err
	}
	if firstMsCnt > 0 {
		summary.AvgFirstMs = (firstMsSum + firstMsCnt/2) / firstMsCnt
	}
	return records, int(summary.Total), summary, nil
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
		continuation_triggered, continuation_segments, rate_limits, is_personal, discord_user_id, client_ip, local_intercept)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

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
	localIntercept := 0
	if rec.LocalIntercept {
		localIntercept = 1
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
		continuationTriggered, rec.ContinuationSegments, rateLimits, isPersonal, rec.DiscordUserID, rec.ClientIP, localIntercept,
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

// DailySeriesInLocation 返回 [from, to) 范围内的趋势序列，升序。
// 当 bucketSec == 86400 且 loc != nil 时，按 loc 的真实自然日零点分桶（正确处理非整点时区与夏令时，
// 每个桶的 Ts 为该自然日零点 Unix 秒）；其余情况（如按小时 3600 或 loc == nil）沿用 DailySeries。
func (s *UsageStore) DailySeriesInLocation(from, to int64, bucketSec int64, loc *time.Location) ([]UsagePoint, error) {
	if to <= from {
		return nil, nil
	}
	if bucketSec <= 0 {
		bucketSec = 86400
	}
	if bucketSec != 86400 || loc == nil {
		return s.DailySeries(from, to, bucketSec)
	}

	subBucketSec := chooseLocationSubBucket(from, to, loc)

	var (
		rows *sql.Rows
		err  error
	)
	if from >= 0 && subBucketSec > 1 {
		q := fmt.Sprintf(`
		SELECT (ts / ?) * ? AS bucket, COUNT(*), %s, %s, %s, %s, %s, %s,
			COALESCE(SUM(CASE WHEN upstream_ttfb_ms > 0 THEN upstream_ttfb_ms ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN upstream_ttfb_ms > 0 THEN 1 ELSE 0 END), 0),
			%s, %s
		FROM usage_log WHERE ts >= ? AND ts < ?
		GROUP BY bucket ORDER BY bucket ASC`,
			exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprCostUSD, exprCostCNY)
		rows, err = s.readDB().Query(q, subBucketSec, subBucketSec, from, to)
	} else {
		q := fmt.Sprintf(`
		SELECT ts AS bucket, COUNT(*), %s, %s, %s, %s, %s, %s,
			COALESCE(SUM(CASE WHEN upstream_ttfb_ms > 0 THEN upstream_ttfb_ms ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN upstream_ttfb_ms > 0 THEN 1 ELSE 0 END), 0),
			%s, %s
		FROM usage_log WHERE ts >= ? AND ts < ?
		GROUP BY ts ORDER BY ts ASC`,
			exprSuccess, exprErrors, exprRateLimits, exprPrompt, exprCand, exprTotal, exprCostUSD, exprCostCNY)
		rows, err = s.readDB().Query(q, from, to)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	type dayAgg struct {
		point     UsagePoint
		ttfbSum   int64
		ttfbCount int64
		hasUSD    bool
		costUSD   float64
		hasCNY    bool
		costCNY   float64
	}
	byDay := make(map[int64]*dayAgg)
	dayOrder := make([]int64, 0, 32)

	for rows.Next() {
		var (
			subTS     int64
			reqs      int
			succ      int
			errs      int
			rl        int
			prompt    int
			cand      int
			total     int
			ttfbSum   int64
			ttfbCount int64
			costUSD   *float64
			costCNY   *float64
		)
		if err := rows.Scan(&subTS, &reqs, &succ, &errs, &rl, &prompt, &cand, &total, &ttfbSum, &ttfbCount, &costUSD, &costCNY); err != nil {
			return nil, err
		}
		lt := time.Unix(subTS, 0).In(loc)
		dayStart := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc).Unix()
		agg, exists := byDay[dayStart]
		if !exists {
			agg = &dayAgg{point: UsagePoint{Ts: dayStart}}
			byDay[dayStart] = agg
			dayOrder = append(dayOrder, dayStart)
		}
		agg.point.Requests += reqs
		agg.point.Success += succ
		agg.point.Errors += errs
		agg.point.RateLimits += rl
		agg.point.PromptTokens += prompt
		agg.point.CandidatesTokens += cand
		agg.point.TotalTokens += total
		agg.ttfbSum += ttfbSum
		agg.ttfbCount += ttfbCount
		if costUSD != nil {
			agg.hasUSD = true
			agg.costUSD += *costUSD
		}
		if costCNY != nil {
			agg.hasCNY = true
			agg.costCNY += *costCNY
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(dayOrder) == 0 {
		return nil, nil
	}

	slices.Sort(dayOrder)
	out := make([]UsagePoint, 0, len(dayOrder))
	for _, dayTS := range dayOrder {
		agg := byDay[dayTS]
		p := agg.point
		if agg.ttfbCount > 0 {
			p.AvgUpstreamTTFBMs = float64(agg.ttfbSum) / float64(agg.ttfbCount)
		}
		if agg.hasUSD {
			v := agg.costUSD
			p.CostUSD = &v
		}
		if agg.hasCNY {
			v := agg.costCNY
			p.CostCNY = &v
		}
		out = append(out, p)
	}
	return out, nil
}

// chooseLocationSubBucket 选择最大的 SQL 子桶长度（3600/1800/900/60/1 秒），
// 使得 [from, to) 覆盖的所有 loc 自然日零点都是该子桶长度的整数倍，确保任何子桶永不跨日。
func chooseLocationSubBucket(from, to int64, loc *time.Location) int64 {
	if from < 0 || to <= from {
		return 1
	}
	// 超过约 10 年范围直接退到 1 秒精确按 ts 聚合，避免枚举过多日期。
	if to-from > 4000*86400 {
		return 1
	}
	candidates := []int64{3600, 1800, 900, 60}
	startLocal := time.Unix(from, 0).In(loc)
	y, m, d := startLocal.Date()
	cur := time.Date(y, m, d, 0, 0, 0, 0, loc)
	dividesAll := [4]bool{true, true, true, true}
	for step := 0; cur.Unix() <= to && step <= 4005; step++ {
		midnight := cur.Unix()
		for i, c := range candidates {
			if dividesAll[i] && midnight%c != 0 {
				dividesAll[i] = false
			}
		}
		cur = time.Date(y, m, d+step+1, 0, 0, 0, 0, loc)
	}
	for i, c := range candidates {
		if dividesAll[i] {
			return c
		}
	}
	return 1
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
