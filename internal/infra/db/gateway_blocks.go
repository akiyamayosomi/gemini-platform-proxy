package db

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"strings"
	"time"
)

const (
	GatewayBlockCatAuth        = "auth"
	GatewayBlockCatDiscord     = "discord"
	GatewayBlockCatIPBlacklist = "ip_blacklist"
	GatewayBlockCatProbe       = "probe"
	GatewayBlockCatRateLimit   = "rate_limit"
	GatewayBlockCatNoise       = "noise"

	gatewayBlockMaxMainRows  = 20000
	gatewayBlockMaxNoiseRows = 5000
)

// GatewayBlockEvent 表示 gateway_block_events 表中的一条门外拦截事件（支持短窗折叠）。
type GatewayBlockEvent struct {
	ID         int64  `json:"id"`
	TS         int64  `json:"ts"`
	LastTS     int64  `json:"last_ts"`
	Category   string `json:"category"`
	ErrorCode  string `json:"error_code"`
	StatusCode int    `json:"status_code"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	ClientIP   string `json:"client_ip"`
	Summary    string `json:"summary"`
	HitCount   int64  `json:"hit_count"`
}

// GatewayBlockQuery 定义门外拦截事件列表的筛选与分页条件。
type GatewayBlockQuery struct {
	Category     string
	IncludeNoise bool
	IP           string
	ClientCIDR   string
	Keyword      string
	FromTS       int64
	ToTS         int64
	Limit        int
	Offset       int
}

// GatewayBlockListResult 是门外拦截事件分页查询的返回载体。
type GatewayBlockListResult struct {
	Items  []GatewayBlockEvent `json:"items"`
	Total  int                 `json:"total"`
	Counts map[string]int64    `json:"counts"`
}

func truncateGatewayBlockText(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes]
}

func normalizeGatewayBlockCategory(raw string) string {
	cat := strings.ToLower(strings.TrimSpace(raw))
	switch cat {
	case GatewayBlockCatAuth,
		GatewayBlockCatDiscord,
		GatewayBlockCatIPBlacklist,
		GatewayBlockCatProbe,
		GatewayBlockCatRateLimit,
		GatewayBlockCatNoise:
		return cat
	default:
		if cat == "" {
			return GatewayBlockCatNoise
		}
		return truncateGatewayBlockText(cat, 32)
	}
}

// UpsertGatewayBlockEvent 写入一条门外拦截事件：
// - 同 (client_ip, category, error_code, path) 在 foldWindowSec 秒内原地累加 hit_count 与推进 last_ts；
// - 插入新行后维护双分区硬上限：非 noise 最多 20000 条，noise 最多 5000 条，超限按最旧清理。
func (s *UsageStore) UpsertGatewayBlockEvent(ctx context.Context, ev GatewayBlockEvent, foldWindowSec int64) error {
	now := time.Now().Unix()
	ts := ev.TS
	if ts <= 0 {
		ts = now
	}
	lastTS := ev.LastTS
	if lastTS <= 0 {
		lastTS = ts
	}
	if lastTS < ts {
		lastTS = ts
	}
	hitDelta := ev.HitCount
	if hitDelta <= 0 {
		hitDelta = 1
	}

	category := normalizeGatewayBlockCategory(ev.Category)
	errorCode := truncateGatewayBlockText(ev.ErrorCode, 128)
	method := truncateGatewayBlockText(strings.ToUpper(strings.TrimSpace(ev.Method)), 16)
	path := truncateGatewayBlockText(ev.Path, 512)
	clientIP := truncateGatewayBlockText(ev.ClientIP, 64)
	summary := truncateGatewayBlockText(ev.Summary, 512)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if foldWindowSec > 0 {
		var existingID int64
		err = tx.QueryRowContext(ctx, `
			SELECT id FROM gateway_block_events
			WHERE client_ip = ? AND category = ? AND error_code = ? AND path = ?
				AND last_ts >= ? AND last_ts <= ?
			ORDER BY last_ts DESC, id DESC
			LIMIT 1`,
			clientIP, category, errorCode, path,
			lastTS-foldWindowSec, lastTS+foldWindowSec,
		).Scan(&existingID)
		if err == nil {
			if _, err = tx.ExecContext(ctx, `
				UPDATE gateway_block_events
				SET hit_count = hit_count + ?,
					last_ts = MAX(last_ts, ?),
					ts = MIN(ts, ?),
					status_code = CASE WHEN ? > 0 THEN ? ELSE status_code END,
					method = CASE WHEN ? <> '' THEN ? ELSE method END,
					summary = CASE WHEN ? <> '' THEN ? ELSE summary END
				WHERE id = ?`,
				hitDelta, lastTS, ts,
				ev.StatusCode, ev.StatusCode,
				method, method,
				summary, summary,
				existingID,
			); err != nil {
				return err
			}
			return tx.Commit()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO gateway_block_events (
			ts, last_ts, category, error_code, status_code, method, path, client_ip, summary, hit_count
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts, lastTS, category, errorCode, ev.StatusCode, method, path, clientIP, summary, hitDelta,
	); err != nil {
		return err
	}

	if category == GatewayBlockCatNoise {
		if err := enforceGatewayBlockCapTx(ctx, tx, true, gatewayBlockMaxNoiseRows); err != nil {
			return err
		}
	} else {
		if err := enforceGatewayBlockCapTx(ctx, tx, false, gatewayBlockMaxMainRows); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func enforceGatewayBlockCapTx(ctx context.Context, tx *sql.Tx, isNoise bool, maxRows int) error {
	cmpOp := "<>"
	if isNoise {
		cmpOp = "="
	}
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM gateway_block_events WHERE category "+cmpOp+" ?",
		GatewayBlockCatNoise,
	).Scan(&count); err != nil {
		return err
	}
	if count <= maxRows {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		DELETE FROM gateway_block_events
		WHERE category `+cmpOp+` ?
			AND id NOT IN (
				SELECT id FROM gateway_block_events
				WHERE category `+cmpOp+` ?
				ORDER BY last_ts DESC, id DESC
				LIMIT ?
			)`,
		GatewayBlockCatNoise, GatewayBlockCatNoise, maxRows,
	)
	return err
}

func newEmptyGatewayBlockCounts() map[string]int64 {
	return map[string]int64{
		GatewayBlockCatAuth:        0,
		GatewayBlockCatDiscord:     0,
		GatewayBlockCatIPBlacklist: 0,
		GatewayBlockCatProbe:       0,
		GatewayBlockCatRateLimit:   0,
		GatewayBlockCatNoise:       0,
	}
}

func appendGatewayBlockNonCategoryConds(q GatewayBlockQuery, includeIP bool) ([]string, []any) {
	var conds []string
	var args []any
	if includeIP {
		if ip := strings.TrimSpace(q.IP); ip != "" {
			if _, ok := ParseClientIP(ip); ok {
				ipCond, ipArgs := buildClientIPExactSQLCond("client_ip", ip)
				conds = append(conds, ipCond)
				args = append(args, ipArgs...)
			} else {
				conds = append(conds, `LOWER(client_ip) LIKE ? ESCAPE '\'`)
				args = append(args, "%"+escapeSQLiteLike(strings.ToLower(ip))+"%")
			}
		}
	}
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		pat := "%" + escapeSQLiteLike(strings.ToLower(kw)) + "%"
		conds = append(conds, `(
			LOWER(client_ip) LIKE ? ESCAPE '\'
			OR LOWER(path) LIKE ? ESCAPE '\'
			OR LOWER(error_code) LIKE ? ESCAPE '\'
			OR LOWER(summary) LIKE ? ESCAPE '\'
			OR LOWER(category) LIKE ? ESCAPE '\'
		)`)
		args = append(args, pat, pat, pat, pat, pat)
	}
	if q.FromTS > 0 {
		conds = append(conds, "last_ts >= ?")
		args = append(args, q.FromTS)
	}
	if q.ToTS > 0 {
		conds = append(conds, "last_ts <= ?")
		args = append(args, q.ToTS)
	}
	return conds, args
}

// ListGatewayBlockEvents 分页查询门外拦截事件，支持时间窗、单 IP 与 CIDR 网段精准过滤，并返回各分类事件计数。
func (s *UsageStore) ListGatewayBlockEvents(ctx context.Context, q GatewayBlockQuery) (GatewayBlockListResult, error) {
	counts := newEmptyGatewayBlockCounts()
	if q.FromTS > 0 && q.ToTS > 0 && q.ToTS < q.FromTS {
		return GatewayBlockListResult{Items: []GatewayBlockEvent{}, Total: 0, Counts: counts}, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	if rawCIDR := strings.TrimSpace(q.ClientCIDR); rawCIDR != "" {
		prefix, err := parseCIDRPrefix(rawCIDR)
		if err != nil {
			return GatewayBlockListResult{}, err
		}
		return s.listGatewayBlockEventsByCIDR(ctx, q, prefix, limit, offset)
	}

	baseConds, baseArgs := appendGatewayBlockNonCategoryConds(q, true)
	baseWhere := ""
	if len(baseConds) > 0 {
		baseWhere = " WHERE " + strings.Join(baseConds, " AND ")
	}

	cntRows, err := s.readDB().QueryContext(ctx,
		"SELECT category, COUNT(*) FROM gateway_block_events"+baseWhere+" GROUP BY category", baseArgs...)
	if err != nil {
		return GatewayBlockListResult{}, err
	}
	for cntRows.Next() {
		var cat string
		var cnt int64
		if scanErr := cntRows.Scan(&cat, &cnt); scanErr != nil {
			_ = cntRows.Close()
			return GatewayBlockListResult{}, scanErr
		}
		counts[cat] = cnt
	}
	if err := cntRows.Err(); err != nil {
		_ = cntRows.Close()
		return GatewayBlockListResult{}, err
	}
	_ = cntRows.Close()

	conds := append([]string(nil), baseConds...)
	args := append([]any(nil), baseArgs...)
	cat := strings.ToLower(strings.TrimSpace(q.Category))
	if cat != "" && cat != "all" {
		conds = append(conds, "category = ?")
		args = append(args, cat)
	} else if !q.IncludeNoise {
		conds = append(conds, "category <> ?")
		args = append(args, GatewayBlockCatNoise)
	}

	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.readDB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM gateway_block_events"+whereSQL, args...).Scan(&total); err != nil {
		return GatewayBlockListResult{}, err
	}
	res := GatewayBlockListResult{
		Items:  []GatewayBlockEvent{},
		Total:  total,
		Counts: counts,
	}
	if total == 0 || offset >= total {
		return res, nil
	}

	listArgs := make([]any, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, limit, offset)
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, ts, last_ts, category, error_code, status_code, method, path, client_ip, summary, hit_count
		FROM gateway_block_events`+whereSQL+`
		ORDER BY last_ts DESC, id DESC
		LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return GatewayBlockListResult{}, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]GatewayBlockEvent, 0, min(limit, total-offset))
	for rows.Next() {
		var ev GatewayBlockEvent
		if err := rows.Scan(
			&ev.ID, &ev.TS, &ev.LastTS, &ev.Category, &ev.ErrorCode,
			&ev.StatusCode, &ev.Method, &ev.Path, &ev.ClientIP, &ev.Summary, &ev.HitCount,
		); err != nil {
			return GatewayBlockListResult{}, err
		}
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return GatewayBlockListResult{}, err
	}
	res.Items = items
	return res, nil
}

func (s *UsageStore) listGatewayBlockEventsByCIDR(
	ctx context.Context,
	q GatewayBlockQuery,
	prefix netip.Prefix,
	limit, offset int,
) (GatewayBlockListResult, error) {
	counts := newEmptyGatewayBlockCounts()
	conds, args := appendGatewayBlockNonCategoryConds(q, true)
	conds = append(conds, "client_ip <> ''")
	whereSQL := " WHERE " + strings.Join(conds, " AND ")

	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, ts, last_ts, category, error_code, status_code, method, path, client_ip, summary, hit_count
		FROM gateway_block_events`+whereSQL+`
		ORDER BY last_ts DESC, id DESC`, args...)
	if err != nil {
		return GatewayBlockListResult{}, err
	}
	defer func() { _ = rows.Close() }()

	catFilter := strings.ToLower(strings.TrimSpace(q.Category))
	items := make([]GatewayBlockEvent, 0, limit)
	total := 0
	for rows.Next() {
		var ev GatewayBlockEvent
		if err := rows.Scan(
			&ev.ID, &ev.TS, &ev.LastTS, &ev.Category, &ev.ErrorCode,
			&ev.StatusCode, &ev.Method, &ev.Path, &ev.ClientIP, &ev.Summary, &ev.HitCount,
		); err != nil {
			return GatewayBlockListResult{}, err
		}
		addr, ok := ParseClientIP(ev.ClientIP)
		if !ok || !prefix.Contains(addr) {
			continue
		}
		counts[ev.Category]++

		if catFilter != "" && catFilter != "all" {
			if ev.Category != catFilter {
				continue
			}
		} else if !q.IncludeNoise && ev.Category == GatewayBlockCatNoise {
			continue
		}

		if total >= offset && len(items) < limit {
			items = append(items, ev)
		}
		total++
	}
	if err := rows.Err(); err != nil {
		return GatewayBlockListResult{}, err
	}
	return GatewayBlockListResult{
		Items:  items,
		Total:  total,
		Counts: counts,
	}, nil
}

// PruneGatewayBlockEvents 按保留截止时间戳清理过期门外拦截事件：
// 非 noise 分类使用 mainCutoffTS，noise 分类使用 noiseCutoffTS（<=0 表示跳过该分区清理）。
func (s *UsageStore) PruneGatewayBlockEvents(ctx context.Context, mainCutoffTS, noiseCutoffTS int64) (int64, error) {
	var totalDeleted int64
	if mainCutoffTS > 0 {
		res, err := s.db.ExecContext(ctx,
			"DELETE FROM gateway_block_events WHERE category <> ? AND last_ts < ?",
			GatewayBlockCatNoise, mainCutoffTS)
		if err != nil {
			return totalDeleted, err
		}
		if n, err := res.RowsAffected(); err == nil {
			totalDeleted += n
		}
	}
	if noiseCutoffTS > 0 {
		res, err := s.db.ExecContext(ctx,
			"DELETE FROM gateway_block_events WHERE category = ? AND last_ts < ?",
			GatewayBlockCatNoise, noiseCutoffTS)
		if err != nil {
			return totalDeleted, err
		}
		if n, err := res.RowsAffected(); err == nil {
			totalDeleted += n
		}
	}
	return totalDeleted, nil
}

// ClearGatewayBlockEvents 按分类清空门外拦截事件；category 为空或 "all" 时清空全表。
func (s *UsageStore) ClearGatewayBlockEvents(ctx context.Context, category string) (int64, error) {
	cat := strings.ToLower(strings.TrimSpace(category))
	var (
		res sql.Result
		err error
	)
	if cat == "" || cat == "all" {
		res, err = s.db.ExecContext(ctx, "DELETE FROM gateway_block_events")
	} else {
		res, err = s.db.ExecContext(ctx, "DELETE FROM gateway_block_events WHERE category = ?", cat)
	}
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}
