package db

import (
	"context"
	"fmt"
	"strings"
)

// RaceRecord 记录单次出口节点尝试结果，对应 race_log 表的一行。
// Outcome 取值：win、collect、lost、timeout、ratelimit、error。
type RaceRecord struct {
	TS        int64
	ReqID     string
	NodeName  string
	NodeURI   string
	Outcome   string
	ElapsedMs int64
}

// RaceLogRecord 是 race_log 表的完整查询记录（包含自增主键 ID），供单次请求追踪回溯使用。
type RaceLogRecord struct {
	ID        int64  `json:"id"`
	TS        int64  `json:"ts"`
	ReqID     string `json:"req_id"`
	NodeName  string `json:"node_name"`
	NodeURI   string `json:"node_uri"`
	Outcome   string `json:"outcome"`
	ElapsedMs int64  `json:"elapsed_ms"`
}

// RaceNodeStat 是按节点聚合的尝试统计行。
type RaceNodeStat struct {
	Name     string
	RawURI   string
	Attempts int
	Wins     int
	Lost     int
	Collects int
	Timeouts int
	Errors   int
	// RateLimits 为 HTTP 429 限流次数，独立于 Errors 统计。
	RateLimits int
	AvgMs      float64
}

// RacePoint 是按时间桶聚合的节点尝试统计点。
type RacePoint struct {
	Ts         int64
	Attempts   int
	Wins       int
	Lost       int
	Collects   int
	Timeouts   int
	Errors     int
	RateLimits int
}

const (
	exprRaceWins     = "COALESCE(SUM(CASE WHEN outcome='win' THEN 1 ELSE 0 END), 0)"
	exprRaceLost     = "COALESCE(SUM(CASE WHEN outcome='lost' THEN 1 ELSE 0 END), 0)"
	exprRaceCollects = "COALESCE(SUM(CASE WHEN outcome='collect' THEN 1 ELSE 0 END), 0)"
	exprRaceTimeouts = "COALESCE(SUM(CASE WHEN outcome='timeout' THEN 1 ELSE 0 END), 0)"
	exprRaceErrors   = "COALESCE(SUM(CASE WHEN outcome='error' THEN 1 ELSE 0 END), 0)"
	exprRaceRateLimits = "COALESCE(SUM(CASE WHEN outcome='ratelimit' THEN 1 ELSE 0 END), 0)"
)

const raceInsertSQL = `
	INSERT INTO race_log (ts, req_id, node_name, node_uri, outcome, elapsed_ms)
	VALUES (?, ?, ?, ?, ?, ?)`

// InsertRaceBatch 在单事务内批量写入节点尝试记录。
func (s *UsageStore) InsertRaceBatch(recs []RaceRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(raceInsertSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, rec := range recs {
		if _, err = stmt.Exec(rec.TS, rec.ReqID, rec.NodeName, rec.NodeURI, rec.Outcome, rec.ElapsedMs); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

// RaceByNode 返回 [from, to) 范围内按节点聚合的尝试统计，优先按 node_uri 分组，为空时按 node_name 分组。
func (s *UsageStore) RaceByNode(from, to int64) ([]RaceNodeStat, error) {
	return s.RaceByNodeContext(context.Background(), from, to)
}

func (s *UsageStore) RaceByNodeContext(ctx context.Context, from, to int64) ([]RaceNodeStat, error) {
	return s.raceByNode(ctx, from, to, false)
}

func (s *UsageStore) PoolRaceByNode(ctx context.Context, from, to int64) ([]RaceNodeStat, error) {
	return s.raceByNode(ctx, from, to, true)
}

func (s *UsageStore) raceByNode(ctx context.Context, from, to int64, current bool) ([]RaceNodeStat, error) {
	if to <= from {
		return nil, nil
	}
	source := "race_log"
	if current {
		// 分别通过节点索引匹配当前池内节点的 URI 与无 URI 记录。
		source = `(SELECT * FROM race_log INDEXED BY idx_race_log_node
		WHERE node_uri<>'' AND node_uri IN (SELECT raw_uri FROM nodes)
		UNION ALL SELECT * FROM race_log INDEXED BY idx_race_log_node
		WHERE node_uri='' AND node_name IN (SELECT name FROM nodes))`
	}
	q := fmt.Sprintf(`
	SELECT MAX(node_name), COALESCE(NULLIF(node_uri, ''), node_name) AS k, MAX(node_uri),
		COUNT(*), %s, %s, %s, %s, %s, %s, COALESCE(AVG(elapsed_ms), 0)
	FROM %s WHERE ts >= ? AND ts < ?
	GROUP BY k ORDER BY COUNT(*) DESC`,
		exprRaceWins, exprRaceLost, exprRaceCollects, exprRaceTimeouts, exprRaceErrors, exprRaceRateLimits, source)
	rows, err := s.readDB().QueryContext(ctx, q, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []RaceNodeStat
	for rows.Next() {
		var st RaceNodeStat
		var groupKey string
		if err := rows.Scan(&st.Name, &groupKey, &st.RawURI, &st.Attempts, &st.Wins, &st.Lost,
			&st.Collects, &st.Timeouts, &st.Errors, &st.RateLimits, &st.AvgMs); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RaceSeries 返回 [from, to) 范围内按时间桶（秒）聚合的节点尝试序列。
func (s *UsageStore) RaceSeries(from, to int64, bucketSec int64) ([]RacePoint, error) {
	if to <= from {
		return nil, nil
	}
	if bucketSec <= 0 {
		bucketSec = 3600
	}
	q := fmt.Sprintf(`
	SELECT (ts / ?) * ? AS bucket, COUNT(*), %s, %s, %s, %s, %s, %s
	FROM race_log WHERE ts >= ? AND ts < ?
	GROUP BY bucket ORDER BY bucket ASC`,
		exprRaceWins, exprRaceLost, exprRaceCollects, exprRaceTimeouts, exprRaceErrors, exprRaceRateLimits)
	rows, err := s.readDB().Query(q, bucketSec, bucketSec, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []RacePoint
	for rows.Next() {
		var p RacePoint
		if err := rows.Scan(&p.Ts, &p.Attempts, &p.Wins, &p.Lost, &p.Collects, &p.Timeouts, &p.Errors, &p.RateLimits); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListByReqID 按 req_id 查询该次请求关联的全部竞速候选节点尝试记录，按 ts ASC, id ASC 升序返回。
func (s *UsageStore) ListByReqID(reqID string, limit int) ([]RaceLogRecord, error) {
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		return []RaceLogRecord{}, nil
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.readDB().Query(`
		SELECT id, ts, req_id, node_name, node_uri, outcome, elapsed_ms
		FROM race_log
		WHERE req_id = ?
		ORDER BY ts ASC, id ASC
		LIMIT ?`, reqID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []RaceLogRecord{}
	for rows.Next() {
		var rec RaceLogRecord
		if err := rows.Scan(&rec.ID, &rec.TS, &rec.ReqID, &rec.NodeName, &rec.NodeURI, &rec.Outcome, &rec.ElapsedMs); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ResetRaceOlderThan 删除 ts < cutoff 的节点尝试记录，返回删除行数。
func (s *UsageStore) ResetRaceOlderThan(cutoff int64) (int64, error) {
	return s.reset("DELETE FROM race_log WHERE ts < ?", cutoff)
}

// ResetRaceAll 清空 race_log 全部记录。
func (s *UsageStore) ResetRaceAll() (int64, error) {
	return s.reset("DELETE FROM race_log")
}
