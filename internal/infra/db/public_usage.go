package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

var publicAllowedHistoryFields = map[string]string{
	"thinking_strength": `CASE WHEN json_valid(tool_transport_audit) THEN COALESCE(
		NULLIF(json_extract(tool_transport_audit,'$.thinking_strength'),'不知道'),''
	) ELSE '' END`,
	"request_adjusted": "tool_transport_audit",
	"rate_limits":      "tool_transport_audit",
	"tried_nodes":      "tool_transport_audit", "pvp_attempts": "tool_transport_audit",
	"cost":            "json_object('usd',cost_usd,'cny',cost_cny)",
	"express_project": "CASE WHEN channel='express' AND success<>0 THEN tool_transport_audit ELSE '' END", "express_group": "tool_transport_audit", "credential_projects": "tool_transport_audit",
	"time":       "ts",
	"exact_time": "ts",
	"record_id":  "id",
	"model":      "model",
	"channel":    "channel",
	"result": "CASE WHEN local_intercept<>0 THEN '请求非法' WHEN status_code=499 THEN '\u5df2\u53d6\u6d88' WHEN success<>0 THEN '\u6210\u529f' ELSE '\u5931\u8d25' END",
	"raw_status": `CASE WHEN local_intercept<>0 THEN '请求非法'
		WHEN success<>0 AND (finish_reason='TIMEOUT_STOP' OR CASE WHEN json_valid(tool_transport_audit)
		THEN json_type(tool_transport_audit,'$.graceful_timeout')='true' ELSE 0 END) THEN '超时收尾'
		WHEN success=0 AND CASE WHEN json_valid(tool_transport_audit)
		THEN json_type(tool_transport_audit,'$.canceled_after_output')='true' ELSE 0 END THEN '取消出字'
		WHEN status_code=499 THEN '已取消' WHEN success<>0 THEN '成功' ELSE '失败' END`,
	"local_intercept": "local_intercept<>0",
	"status":                 "status_code",
	"first_ms":               "upstream_ttfb_ms",
	"attempt_first_ms":       "attempt_ttfb_ms",
	"total_ms":               "total_ms",
	"prompt_tokens":          "prompt_tokens",
	"output_tokens":          "candidates_tokens",
	"total_tokens":           "total_tokens",
	"streaming":              "streaming<>0",
	"anti_truncate":          "anti_truncate<>0",
	"continuation_triggered": "continuation_triggered<>0",
	"continuation_segments":  "continuation_segments",
	"client_first_ms":        "ttfb_ms",
	"request_id":             "req_id",
	"username":               "useid",
	"api_key_name":           "api_key_name",
	"node_name":              "node_name",
	"requested_model":        "requested_model",
	"family":                 "family",
	"node_address":           "node_uri",
	"success":                "success<>0",
	"cached_tokens":          "cached_tokens",
	"thought_tokens":         "thought_tokens",
	"tool_input_tokens":      "tool_input_tokens",
	"usage_source":           "usage_source",
	"cost_usd":               "cost_usd",
	"cost_cny":               "cost_cny",
	"exchange_rate":          "exchange_rate",
	"usage_metadata":         "usage_metadata",
	"cost_details":           "cost_details",
	"response_mode":          "response_mode",
	"output_ms":              "output_ms",
	"tps": `CASE WHEN local_intercept=0 AND success<>0 AND candidates_tokens>0 THEN CASE
		WHEN response_mode='增量' AND output_ms>0 THEN 1000.0*candidates_tokens/output_ms
		WHEN response_mode IN ('单次','聚合') AND upstream_ttfb_ms>0 AND total_ms>upstream_ttfb_ms
			THEN 1000.0*candidates_tokens/(total_ms-upstream_ttfb_ms)
	END END`,
	"finish_reason": `json_object('reason',finish_reason,'status',status_code,'error',error_reason,
		'review_truncated',json(CASE WHEN integrity='content_filter' AND candidates_tokens>0 AND output_ms>0 THEN 'true' ELSE 'false' END),
		'canceled_after_output',json(CASE WHEN success=0 AND CASE WHEN json_valid(tool_transport_audit) THEN json_type(tool_transport_audit,'$.canceled_after_output')='true' ELSE 0 END THEN 'true' ELSE 'false' END),
		'graceful_timeout',json(CASE WHEN success<>0 AND (finish_reason='TIMEOUT_STOP' OR CASE WHEN json_valid(tool_transport_audit) THEN json_type(tool_transport_audit,'$.graceful_timeout')='true' ELSE 0 END) THEN 'true' ELSE 'false' END),
		'local_intercept',json(CASE WHEN local_intercept<>0 THEN 'true' ELSE 'false' END))`,
	"integrity":               "integrity",
	"error_reason":            "error_reason",
	"anti_truncate_transport": "anti_truncate_transport",
	"tool_transport_audit":    "tool_transport_audit",
	"started_at":              "MAX(0, ts - ((CASE WHEN total_ms > 0 THEN total_ms ELSE 0 END + 500) / 1000))",
	"api_protocol":            "tool_transport_audit",
	"priority_headers":        "tool_transport_audit",
	"search_grounding":        "tool_transport_audit",
	"thought_keepalive":       "tool_transport_audit",
	"signature_fallback":      "tool_transport_audit",
	"queue_timeout_sec":       "tool_transport_audit",
	"express_location":        "tool_transport_audit",
	"credential_count":        "tool_transport_audit",
	"outbound_mode": `CASE
		WHEN json_valid(tool_transport_audit) AND COALESCE(json_extract(tool_transport_audit,'$.outbound_mode'),'')<>'' THEN tool_transport_audit
		WHEN node_uri='express-race://direct' OR node_uri LIKE 'direct%' THEN '{"outbound_mode":"直连"}'
		WHEN node_uri<>'' THEN '{"outbound_mode":"代理池"}'
		ELSE '' END`,
	"node_protocol": `CASE
		WHEN json_valid(tool_transport_audit) AND COALESCE(json_extract(tool_transport_audit,'$.node_protocol'),'')<>'' THEN tool_transport_audit
		WHEN node_uri<>'' THEN '__uri__:'||node_uri
		ELSE '' END`,
	"brewing_ms":             "CASE WHEN upstream_ttfb_ms > 0 THEN MAX(0, ttfb_ms - upstream_ttfb_ms) END",
	"retry_wait_ms":          "CASE WHEN upstream_ttfb_ms > 0 AND attempt_ttfb_ms > 0 THEN MAX(0, upstream_ttfb_ms - attempt_ttfb_ms) END",
	"cache_hit_rate":         "json_object('p',prompt_tokens,'c',cached_tokens)",
	"uncached_prompt_tokens": "MAX(0, prompt_tokens - cached_tokens)",
	"thought_ratio":          "json_object('t',thought_tokens,'o',candidates_tokens)",
}

func resolvePublicHistoryExpressions(fields []string) ([]string, error) {
	expressions := make([]string, len(fields))
	for i, id := range fields {
		expr, ok := publicAllowedHistoryFields[id]
		if !ok {
			return nil, fmt.Errorf("unsupported public history field %q", id)
		}
		expressions[i] = expr
	}
	return expressions, nil
}

func scanPublicHistoryRows(rows *sql.Rows, fields []string) ([]map[string]any, error) {
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(fields))
		ptrs := make([]any, len(fields))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		item := make(map[string]any, len(fields))
		for i, id := range fields {
			v := values[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			if id == "success" || id == "streaming" || id == "anti_truncate" || id == "continuation_triggered" || id == "local_intercept" {
				if n, ok := v.(int64); ok {
					v = n != 0
				}
			}
			item[id] = v
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// PublicRecent 读取最近 30 条公开请求记录（仅限白名单字段）。
func (s *UsageStore) PublicRecent(fields []string) ([]map[string]any, error) {
	items, _, err := s.PublicRecentPage(fields, 0, 1, 30)
	return items, err
}

// PublicRecentPage 分页读取 ts >= since 的公开请求记录（仅限白名单字段）。
func (s *UsageStore) PublicRecentPage(fields []string, since int64, page, limit int) ([]map[string]any, int64, error) {
	out := []map[string]any{}
	if len(fields) == 0 {
		return out, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	expressions, err := resolvePublicHistoryExpressions(fields)
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var total int64
	if err := s.readDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_log WHERE is_personal = 0 AND ts >= ?", since).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return out, 0, nil
	}
	maxPage := int((total + int64(limit) - 1) / int64(limit))
	if page > maxPage {
		page = maxPage
	}
	offset := (page - 1) * limit
	rows, err := s.readDB().QueryContext(ctx, "SELECT "+strings.Join(expressions, ",")+" FROM usage_log WHERE is_personal = 0 AND ts >= ? ORDER BY ts DESC,id DESC LIMIT ? OFFSET ?", since, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, err = scanPublicHistoryRows(rows, fields)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// PublicWindowSummary 汇总指定时间窗口内的公开请求指标。
type PublicWindowSummary struct {
	AvgTPS       *float64 `json:"avg_tps"`
	TPSSamples   int64    `json:"tps_samples"`
	Since        int64    `json:"since"`
	Requests     int64    `json:"requests"`
	Success      int64    `json:"success"`
	Errors       int64    `json:"errors"`
	Canceled     int64    `json:"canceled"`
	Intercepted  int64    `json:"intercepted"`
	Tokens       int64    `json:"tokens"`
	PromptTokens int64    `json:"prompt_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CachedTokens int64    `json:"cached_tokens"`
	CostUSD      *float64 `json:"cost_usd"`
	CostCNY      *float64 `json:"cost_cny"`
	AvgTotalMs   float64  `json:"avg_total_ms"`
	AvgFirstMs   float64  `json:"avg_first_ms"`
	AvgAttemptMs float64  `json:"avg_attempt_ms"`
}

// PublicSummary 为 PublicWindowSummary 的类型别名，保持窗口汇总类型命名兼容。
type PublicSummary = PublicWindowSummary

// PublicHourlySuccessPoint 记录单个整点小时桶的完成请求计数。
type PublicHourlySuccessPoint struct {
	Hour     int64 `json:"hour"`
	Requests int64 `json:"requests"`
	Success  int64 `json:"success"`
	Canceled int64 `json:"canceled"`
}

// PublicHourlySuccessWindow 返回从 startHour 开始连续 hours 个小时桶的请求计数。
func (s *UsageStore) PublicHourlySuccessWindow(startHour int64, hours int) ([]PublicHourlySuccessPoint, error) {
	if hours <= 0 {
		return []PublicHourlySuccessPoint{}, nil
	}
	startHour = (startHour / 3600) * 3600
	endExclusive := startHour + int64(hours)*3600
	out := make([]PublicHourlySuccessPoint, hours)
	for i := 0; i < hours; i++ {
		out[i].Hour = startHour + int64(i)*3600
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT (ts / 3600) * 3600 AS bucket,
			COUNT(*),
			COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN success=0 AND status_code=499 THEN 1 ELSE 0 END), 0)
		FROM usage_log
		WHERE is_personal = 0 AND local_intercept = 0 AND ts >= ? AND ts < ?
		GROUP BY bucket
		ORDER BY bucket ASC`, startHour, endExclusive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket, requests, success, canceled int64
		if err := rows.Scan(&bucket, &requests, &success, &canceled); err != nil {
			return nil, err
		}
		idx := int((bucket - startHour) / 3600)
		if idx >= 0 && idx < hours {
			out[idx].Requests = requests
			out[idx].Success = success
			out[idx].Canceled = canceled
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// PublicSummarySince 汇总 ts >= since 的公开请求统计。
func (s *UsageStore) PublicSummarySince(since int64) (PublicWindowSummary, error) {
	return s.PublicSummaryBetween(since, 0)
}

// PublicSummaryBetween 汇总指定时间区间内的公开请求统计；当 toTS > 0 时统计 [fromTS, toTS) 左闭右开区间。
func (s *UsageStore) PublicSummaryBetween(fromTS, toTS int64) (PublicSummary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sum := PublicWindowSummary{Since: fromTS * 1000}
	var tpsTok, tpsMs int64
	q := `
	SELECT
		COALESCE(SUM(CASE WHEN local_intercept=0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=0 AND status_code=499 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept<>0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 THEN prompt_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 THEN candidates_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 THEN total_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 THEN cached_tokens ELSE 0 END), 0),
		SUM(CASE WHEN local_intercept=0 THEN cost_usd END),
		SUM(CASE WHEN local_intercept=0 THEN cost_cny END),
		COALESCE(AVG(CASE WHEN local_intercept=0 THEN total_ms END), 0),
		COALESCE(AVG(CASE WHEN local_intercept=0 AND upstream_ttfb_ms > 0 THEN upstream_ttfb_ms END), 0),
		COALESCE(AVG(CASE WHEN local_intercept=0 AND attempt_ttfb_ms > 0 THEN attempt_ttfb_ms END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=1 AND candidates_tokens>0 AND upstream_ttfb_ms>0 AND total_ms>upstream_ttfb_ms THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=1 AND candidates_tokens>0 AND upstream_ttfb_ms>0 AND total_ms>upstream_ttfb_ms THEN candidates_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept=0 AND success=1 AND candidates_tokens>0 AND upstream_ttfb_ms>0 AND total_ms>upstream_ttfb_ms THEN total_ms - upstream_ttfb_ms ELSE 0 END), 0)
	FROM usage_log WHERE is_personal = 0 AND ts >= ?`
	args := make([]any, 0, 2)
	args = append(args, fromTS)
	if toTS > 0 {
		q += " AND ts < ?"
		args = append(args, toTS)
	}
	err := s.readDB().QueryRowContext(ctx, q, args...).Scan(
		&sum.Requests, &sum.Success, &sum.Errors, &sum.Canceled, &sum.Intercepted,
		&sum.PromptTokens, &sum.OutputTokens, &sum.Tokens, &sum.CachedTokens,
		&sum.CostUSD, &sum.CostCNY,
		&sum.AvgTotalMs, &sum.AvgFirstMs, &sum.AvgAttemptMs,
		&sum.TPSSamples, &tpsTok, &tpsMs,
	)
	if err != nil {
		return sum, err
	}
	if tpsMs > 0 {
		tps := float64(tpsTok) * 1000 / float64(tpsMs)
		sum.AvgTPS = &tps
	}
	return sum, nil
}

// PublicPlayerStats 汇总单个用户标识在统计窗口内的公开请求指标。
type PublicPlayerStats struct {
	RawUser                                        string
	Requests, Success                              int64
	Total429, MaxSingle429, MaxWaitMs, TotalWaitMs int64
	MinFirstMs, MaxSuccessMs, TotalSuccessMs       int64
	MostUsedModel, FastestModel                    string
	CostUSD, CostCNY                               float64
	HasCostUSD, HasCostCNY                         bool
	MaxCostUSD, MaxCostCNY                         float64
	HasMaxCostCNY                                  bool
}

// PublicPlayerStatsSince 按用户标识聚合 ts >= since 的公开请求统计。
func (s *UsageStore) PublicPlayerStatsSince(since int64) ([]PublicPlayerStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := s.readDB().QueryContext(ctx, `
	WITH base AS MATERIALIZED (
		SELECT
			COALESCE(NULLIF(useid, ''), NULLIF(api_key_name, ''), 'anonymous') AS user_id,
			model,
			success,
			upstream_ttfb_ms,
			total_ms,
			cost_usd,
			cost_cny,
			CASE
				WHEN status_code = 429 AND rate_limits < 1 THEN 1
				WHEN rate_limits > 0 THEN rate_limits
				ELSE 0
			END AS eff_429
		FROM usage_log
		WHERE is_personal = 0 AND local_intercept = 0 AND ts >= ?
	),
	user_agg AS (
		SELECT
			user_id,
			COUNT(*) AS requests,
			COALESCE(SUM(CASE WHEN success <> 0 THEN 1 ELSE 0 END), 0) AS success_cnt,
			COALESCE(SUM(eff_429), 0) AS total_429,
			COALESCE(MAX(eff_429), 0) AS max_single_429,
			COALESCE(MAX(CASE WHEN upstream_ttfb_ms > 0 THEN upstream_ttfb_ms WHEN total_ms > 0 THEN total_ms ELSE 0 END), 0) AS max_wait_ms,
			COALESCE(SUM(CASE WHEN total_ms > 0 THEN total_ms ELSE 0 END), 0) AS total_wait_ms,
			COALESCE(MIN(CASE WHEN success <> 0 AND upstream_ttfb_ms > 0 THEN upstream_ttfb_ms END), 0) AS min_first_ms,
			COALESCE(MAX(CASE WHEN success <> 0 AND total_ms > 0 THEN total_ms ELSE 0 END), 0) AS max_success_ms,
			COALESCE(SUM(CASE WHEN success <> 0 AND total_ms > 0 THEN total_ms ELSE 0 END), 0) AS total_success_ms,
			COALESCE(SUM(cost_usd), 0) AS cost_usd,
			COUNT(cost_usd) AS cost_usd_cnt,
			COALESCE(SUM(cost_cny), 0) AS cost_cny,
			COUNT(cost_cny) AS cost_cny_cnt,
			MAX(cost_usd) AS max_cost_usd
		FROM base
		GROUP BY user_id
	),
	model_counts AS (
		SELECT
			user_id,
			model,
			ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY COUNT(*) DESC, model ASC) AS rn
		FROM base
		WHERE model <> ''
		GROUP BY user_id, model
	),
	fastest_models AS (
		SELECT
			b.user_id,
			MIN(CASE WHEN b.model <> '' THEN b.model END) AS fastest_model
		FROM base b
		JOIN user_agg u ON u.user_id = b.user_id
		WHERE b.success <> 0 AND b.upstream_ttfb_ms = u.min_first_ms AND u.min_first_ms > 0
		GROUP BY b.user_id
	),
	max_cost_cnys AS (
		SELECT
			b.user_id,
			MAX(b.cost_cny) AS max_cost_cny
		FROM base b
		JOIN user_agg u ON u.user_id = b.user_id
		WHERE u.cost_usd_cnt > 0 AND b.cost_usd = u.max_cost_usd
		GROUP BY b.user_id
	)
	SELECT
		u.user_id,
		u.requests, u.success_cnt,
		u.total_429, u.max_single_429, u.max_wait_ms, u.total_wait_ms,
		u.min_first_ms, u.max_success_ms, u.total_success_ms,
		COALESCE(mc.model, ''),
		COALESCE(fm.fastest_model, ''),
		u.cost_usd, u.cost_usd_cnt, u.cost_cny, u.cost_cny_cnt,
		u.max_cost_usd, mcc.max_cost_cny
	FROM user_agg u
	LEFT JOIN model_counts mc ON mc.user_id = u.user_id AND mc.rn = 1
	LEFT JOIN fastest_models fm ON fm.user_id = u.user_id
	LEFT JOIN max_cost_cnys mcc ON mcc.user_id = u.user_id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PublicPlayerStats, 0)
	for rows.Next() {
		var st PublicPlayerStats
		var costUSDCnt, costCNYCnt int64
		var maxCostUSD, maxCostCNY sql.NullFloat64
		if err := rows.Scan(
			&st.RawUser,
			&st.Requests, &st.Success,
			&st.Total429, &st.MaxSingle429, &st.MaxWaitMs, &st.TotalWaitMs,
			&st.MinFirstMs, &st.MaxSuccessMs, &st.TotalSuccessMs,
			&st.MostUsedModel, &st.FastestModel,
			&st.CostUSD, &costUSDCnt, &st.CostCNY, &costCNYCnt,
			&maxCostUSD, &maxCostCNY,
		); err != nil {
			return nil, err
		}
		st.HasCostUSD = costUSDCnt > 0
		st.HasCostCNY = costCNYCnt > 0
		if st.HasCostUSD && maxCostUSD.Valid {
			st.MaxCostUSD = maxCostUSD.Float64
			if maxCostCNY.Valid {
				st.MaxCostCNY = maxCostCNY.Float64
				st.HasMaxCostCNY = true
			}
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func extractAuditRateLimits(auditRaw string, statusCode int) int64 {
	var rateLimits int64
	if strings.HasPrefix(strings.TrimSpace(auditRaw), "{") {
		var audit struct {
			RateLimits int64 `json:"rate_limits"`
		}
		if json.Unmarshal([]byte(auditRaw), &audit) == nil {
			rateLimits = max(0, audit.RateLimits)
		}
	}
	if statusCode == 429 {
		rateLimits = max(rateLimits, 1)
	}
	return rateLimits
}

// PublicPersonalModelStat 汇总公开页个人查询中单个模型的统计指标。
type PublicPersonalModelStat struct {
	Model         string   `json:"model"`
	Requests      int64    `json:"requests"`
	Success       int64    `json:"success"`
	Errors        int64    `json:"errors"`
	Canceled      int64    `json:"canceled"`
	Intercepted   int64    `json:"intercepted"`
	PromptTokens  int64    `json:"prompt_tokens"`
	OutputTokens  int64    `json:"output_tokens"`
	CachedTokens  int64    `json:"cached_tokens"`
	ThoughtTokens int64    `json:"thought_tokens"`
	Tokens        int64    `json:"tokens"`
	CostUSD       *float64 `json:"cost_usd"`
	CostCNY       *float64 `json:"cost_cny"`
	AvgTotalMs    float64  `json:"avg_total_ms"`
	AvgFirstMs    float64  `json:"avg_first_ms"`
	AvgAttemptMs  float64  `json:"avg_attempt_ms"`
	AvgTPS        *float64 `json:"avg_tps"`
	TPSSamples    int64    `json:"tps_samples"`
	Total429      int64    `json:"total_429"`
}

// PublicPersonalSummary 汇总一个或多个 useid 在公开页中的合并统计。
type PublicPersonalSummary struct {
	PublicWindowSummary
	ThoughtTokens         int64                     `json:"thought_tokens"`
	Total429              int64                     `json:"total_429"`
	MaxSingle429          int64                     `json:"max_single_429"`
	MinFirstMs            int64                     `json:"min_first_ms"`
	FastestModel          string                    `json:"fastest_model"`
	MaxWaitMs             int64                     `json:"max_wait_ms"`
	TotalWaitMs           int64                     `json:"total_wait_ms"`
	MaxSuccessMs          int64                     `json:"max_success_ms"`
	TotalSuccessMs        int64                     `json:"total_success_ms"`
	MostUsedModel         string                    `json:"most_used_model"`
	ContinuationTriggered int64                     `json:"continuation_triggered"`
	ContinuationSegments  int64                     `json:"continuation_segments"`
	AntiTruncateRequests  int64                     `json:"anti_truncate_requests"`
	Models                []PublicPersonalModelStat `json:"models"`
}

func sanitizePersonalUseIDs(useIDs []string) []string {
	if len(useIDs) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(useIDs), 10))
	seen := make(map[string]struct{}, len(useIDs))
	for _, raw := range useIDs {
		id := strings.TrimSpace(raw)
		if id == "" || strings.EqualFold(id, "anonymous") {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func buildUseIDWhereClause(cleanIDs []string, fromTS, toTS int64) (string, []any) {
	placeholders := make([]string, len(cleanIDs))
	args := make([]any, 0, len(cleanIDs)+2)
	for i, id := range cleanIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	clause := "is_personal = 0 AND useid IN (" + strings.Join(placeholders, ",") + ")"
	if fromTS > 0 {
		clause += " AND ts >= ?"
		args = append(args, fromTS)
	}
	if toTS > 0 {
		clause += " AND ts < ?"
		args = append(args, toTS)
	}
	return clause, args
}

// PublicPersonalStats 聚合指定 useid 列表在 ts >= since 范围内的统计指标。
func (s *UsageStore) PublicPersonalStats(useIDs []string, since int64) (PublicPersonalSummary, error) {
	return s.PublicPersonalStatsBetween(useIDs, since, 0)
}

// PublicPersonalStatsBetween 聚合指定 useid 列表在指定时间区间内的统计指标与模型分布；当 toTS > 0 时统计 [fromTS, toTS) 区间。
func (s *UsageStore) PublicPersonalStatsBetween(useIDs []string, fromTS, toTS int64) (PublicPersonalSummary, error) {
	out := PublicPersonalSummary{
		PublicWindowSummary: PublicWindowSummary{Since: fromTS * 1000},
		Models:              []PublicPersonalModelStat{},
	}
	cleanIDs := sanitizePersonalUseIDs(useIDs)
	if len(cleanIDs) == 0 {
		return out, nil
	}

	whereClause, args := buildUseIDWhereClause(cleanIDs, fromTS, toTS)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	q := `
	WITH scoped AS (
		SELECT
			model,
			local_intercept,
			success,
			status_code,
			prompt_tokens,
			candidates_tokens,
			total_tokens,
			cached_tokens,
			thought_tokens,
			upstream_ttfb_ms,
			attempt_ttfb_ms,
			total_ms,
			anti_truncate,
			continuation_triggered,
			continuation_segments,
			cost_usd,
			cost_cny,
			CASE
				WHEN local_intercept <> 0 THEN 0
				WHEN status_code = 429 AND rate_limits < 1 THEN 1
				WHEN rate_limits > 0 THEN rate_limits
				ELSE 0
			END AS eff_429,
			CASE
				WHEN local_intercept = 0 AND success <> 0 AND candidates_tokens > 0 THEN
					CASE
						WHEN response_mode = '增量' AND output_ms > 0 THEN output_ms
						WHEN upstream_ttfb_ms > 0 AND total_ms > upstream_ttfb_ms THEN total_ms - upstream_ttfb_ms
						ELSE 0
					END
				ELSE 0
			END AS tps_dur_ms
		FROM usage_log
		WHERE ` + whereClause + `
	)
	SELECT
		model,
		COALESCE(SUM(CASE WHEN local_intercept = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND success <> 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND success = 0 AND status_code = 499 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept <> 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND prompt_tokens > 0 THEN prompt_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND candidates_tokens > 0 THEN candidates_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND total_tokens > 0 THEN total_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND cached_tokens > 0 THEN cached_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND thought_tokens > 0 THEN thought_tokens ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND anti_truncate <> 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND continuation_triggered <> 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND continuation_segments > 0 THEN continuation_segments ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND total_ms > 0 THEN total_ms ELSE 0 END), 0),
		COALESCE(MAX(CASE WHEN local_intercept = 0 THEN CASE WHEN upstream_ttfb_ms > 0 THEN upstream_ttfb_ms WHEN total_ms > 0 THEN total_ms ELSE 0 END ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND upstream_ttfb_ms > 0 THEN upstream_ttfb_ms ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND upstream_ttfb_ms > 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND attempt_ttfb_ms > 0 THEN attempt_ttfb_ms ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND attempt_ttfb_ms > 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(eff_429), 0),
		COALESCE(MAX(eff_429), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 THEN cost_usd END), 0),
		COUNT(CASE WHEN local_intercept = 0 THEN cost_usd END),
		COALESCE(SUM(CASE WHEN local_intercept = 0 THEN cost_cny END), 0),
		COUNT(CASE WHEN local_intercept = 0 THEN cost_cny END),
		COALESCE(MAX(CASE WHEN local_intercept = 0 AND success <> 0 AND total_ms > 0 THEN total_ms ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN local_intercept = 0 AND success <> 0 AND total_ms > 0 THEN total_ms ELSE 0 END), 0),
		COALESCE(MIN(CASE WHEN local_intercept = 0 AND success <> 0 AND upstream_ttfb_ms > 0 THEN upstream_ttfb_ms END), 0),
		COALESCE(SUM(CASE WHEN tps_dur_ms > 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN tps_dur_ms > 0 THEN candidates_tokens ELSE 0 END), 0),
		COALESCE(SUM(tps_dur_ms), 0)
	FROM scoped
	GROUP BY model`
	rows, err := s.readDB().QueryContext(ctx, q, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type modelAgg struct {
		stat           PublicPersonalModelStat
		totalMsSum     int64
		firstMsSum     int64
		firstSamples   int64
		attemptMsSum   int64
		attemptSamples int64
		tpsTokSum      int64
		tpsMsSum       int64
		costUSDSum     float64
		hasCostUSD     bool
		costCNYSum     float64
		hasCostCNY     bool
	}

	byModel := make(map[string]*modelAgg)
	var totalMsSum, firstMsSum, firstSamples, attemptMsSum, attemptSamples int64
	var tpsTokSum, tpsMsSum int64
	var costUSDSum, costCNYSum float64
	var hasCostUSD, hasCostCNY bool
	var mostUsedCount int64

	for rows.Next() {
		var model string
		var reqs, succ, errs, canceled, intercepted int64
		var promptTok, candTok, totalTok, cachedTok, thoughtTok int64
		var antiTrunc, contTrig, contSegs int64
		var mTotalMs, mMaxWaitMs, mFirstMs, mFirstSamples, mAttemptMs, mAttemptSamples int64
		var mTotal429, mMaxSingle429 int64
		var mCostUSD, mCostCNY float64
		var mCostUSDCnt, mCostCNYCnt int64
		var mMaxSuccessMs, mTotalSuccessMs, mMinFirstMs int64
		var mTPSSamples, mTPSTok, mTPSMs int64
		if err := rows.Scan(
			&model,
			&reqs, &succ, &errs, &canceled, &intercepted,
			&promptTok, &candTok, &totalTok, &cachedTok, &thoughtTok,
			&antiTrunc, &contTrig, &contSegs,
			&mTotalMs, &mMaxWaitMs, &mFirstMs, &mFirstSamples, &mAttemptMs, &mAttemptSamples,
			&mTotal429, &mMaxSingle429,
			&mCostUSD, &mCostUSDCnt, &mCostCNY, &mCostCNYCnt,
			&mMaxSuccessMs, &mTotalSuccessMs, &mMinFirstMs,
			&mTPSSamples, &mTPSTok, &mTPSMs,
		); err != nil {
			return out, err
		}

		out.Requests += reqs
		out.Success += succ
		out.Errors += errs
		out.Canceled += canceled
		out.Intercepted += intercepted
		out.PromptTokens += promptTok
		out.OutputTokens += candTok
		out.Tokens += totalTok
		out.CachedTokens += cachedTok
		out.ThoughtTokens += thoughtTok
		out.AntiTruncateRequests += antiTrunc
		out.ContinuationTriggered += contTrig
		out.ContinuationSegments += contSegs

		totalMsSum += mTotalMs
		out.TotalWaitMs += mTotalMs
		out.MaxWaitMs = max(out.MaxWaitMs, mMaxWaitMs)
		firstMsSum += mFirstMs
		firstSamples += mFirstSamples
		attemptMsSum += mAttemptMs
		attemptSamples += mAttemptSamples
		out.Total429 += mTotal429
		out.MaxSingle429 = max(out.MaxSingle429, mMaxSingle429)
		out.MaxSuccessMs = max(out.MaxSuccessMs, mMaxSuccessMs)
		out.TotalSuccessMs += mTotalSuccessMs
		out.TPSSamples += mTPSSamples
		tpsTokSum += mTPSTok
		tpsMsSum += mTPSMs

		if mCostUSDCnt > 0 {
			costUSDSum += mCostUSD
			hasCostUSD = true
		}
		if mCostCNYCnt > 0 {
			costCNYSum += mCostCNY
			hasCostCNY = true
		}
		if mMinFirstMs > 0 && (out.MinFirstMs == 0 || mMinFirstMs < out.MinFirstMs ||
			(mMinFirstMs == out.MinFirstMs && model != "" && (out.FastestModel == "" || model < out.FastestModel))) {
			out.MinFirstMs = mMinFirstMs
			out.FastestModel = model
		}
		if model != "" && reqs > 0 && (reqs > mostUsedCount || (reqs == mostUsedCount && model < out.MostUsedModel)) {
			mostUsedCount = reqs
			out.MostUsedModel = model
		}

		mKey := model
		if mKey == "" {
			mKey = "unknown"
		}
		m := byModel[mKey]
		if m == nil {
			m = &modelAgg{stat: PublicPersonalModelStat{Model: mKey}}
			byModel[mKey] = m
		}
		m.stat.Requests += reqs
		m.stat.Success += succ
		m.stat.Errors += errs
		m.stat.Canceled += canceled
		m.stat.Intercepted += intercepted
		m.stat.PromptTokens += promptTok
		m.stat.OutputTokens += candTok
		m.stat.Tokens += totalTok
		m.stat.CachedTokens += cachedTok
		m.stat.ThoughtTokens += thoughtTok
		m.stat.Total429 += mTotal429
		m.stat.TPSSamples += mTPSSamples
		m.totalMsSum += mTotalMs
		m.firstMsSum += mFirstMs
		m.firstSamples += mFirstSamples
		m.attemptMsSum += mAttemptMs
		m.attemptSamples += mAttemptSamples
		m.tpsTokSum += mTPSTok
		m.tpsMsSum += mTPSMs
		if mCostUSDCnt > 0 {
			m.costUSDSum += mCostUSD
			m.hasCostUSD = true
		}
		if mCostCNYCnt > 0 {
			m.costCNYSum += mCostCNY
			m.hasCostCNY = true
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	if out.Requests > 0 {
		out.AvgTotalMs = float64(totalMsSum) / float64(out.Requests)
	}
	if firstSamples > 0 {
		out.AvgFirstMs = float64(firstMsSum) / float64(firstSamples)
	}
	if attemptSamples > 0 {
		out.AvgAttemptMs = float64(attemptMsSum) / float64(attemptSamples)
	}
	if tpsMsSum > 0 {
		tps := float64(tpsTokSum) * 1000 / float64(tpsMsSum)
		out.AvgTPS = &tps
	}
	if hasCostUSD {
		v := costUSDSum
		out.CostUSD = &v
	}
	if hasCostCNY {
		v := costCNYSum
		out.CostCNY = &v
	}

	models := make([]PublicPersonalModelStat, 0, len(byModel))
	for _, m := range byModel {
		st := m.stat
		if st.Requests > 0 {
			st.AvgTotalMs = float64(m.totalMsSum) / float64(st.Requests)
		}
		if m.firstSamples > 0 {
			st.AvgFirstMs = float64(m.firstMsSum) / float64(m.firstSamples)
		}
		if m.attemptSamples > 0 {
			st.AvgAttemptMs = float64(m.attemptMsSum) / float64(m.attemptSamples)
		}
		if m.tpsMsSum > 0 {
			tps := float64(m.tpsTokSum) * 1000 / float64(m.tpsMsSum)
			st.AvgTPS = &tps
		}
		if m.hasCostUSD {
			v := m.costUSDSum
			st.CostUSD = &v
		}
		if m.hasCostCNY {
			v := m.costCNYSum
			st.CostCNY = &v
		}
		models = append(models, st)
	}
	slices.SortFunc(models, func(a, b PublicPersonalModelStat) int {
		if c := cmp.Compare(b.Requests, a.Requests); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Intercepted, a.Intercepted); c != 0 {
			return c
		}
		return cmp.Compare(a.Model, b.Model)
	})
	out.Models = models
	return out, nil
}

// PublicPersonalRecentPage 分页读取指定 useid 列表在 ts >= since 范围内的公开请求记录。
func (s *UsageStore) PublicPersonalRecentPage(useIDs []string, fields []string, since int64, page, limit int) ([]map[string]any, int64, error) {
	return s.PublicPersonalRecentPageBetween(useIDs, fields, since, 0, page, limit)
}

// PublicPersonalRecentPageBetween 分页读取指定 useid 列表在指定时间区间内的公开请求记录；当 toTS > 0 时限制 ts < toTS。
func (s *UsageStore) PublicPersonalRecentPageBetween(useIDs []string, fields []string, fromTS, toTS int64, page, limit int) ([]map[string]any, int64, error) {
	out := []map[string]any{}
	cleanIDs := sanitizePersonalUseIDs(useIDs)
	if len(cleanIDs) == 0 || len(fields) == 0 {
		return out, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	expressions, err := resolvePublicHistoryExpressions(fields)
	if err != nil {
		return nil, 0, err
	}

	whereClause, baseArgs := buildUseIDWhereClause(cleanIDs, fromTS, toTS)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var total int64
	if err := s.readDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_log WHERE "+whereClause, baseArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return out, 0, nil
	}
	maxPage := int((total + int64(limit) - 1) / int64(limit))
	if page > maxPage {
		page = maxPage
	}
	offset := (page - 1) * limit
	queryArgs := append(append([]any(nil), baseArgs...), limit, offset)
	rows, err := s.readDB().QueryContext(
		ctx,
		"SELECT "+strings.Join(expressions, ",")+" FROM usage_log WHERE "+whereClause+" ORDER BY ts DESC,id DESC LIMIT ? OFFSET ?",
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, err = scanPublicHistoryRows(rows, fields)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
