package db

import (
	"context"
	"fmt"
	"time"
)

type SubscriptionSource struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Enabled     bool   `json:"enabled"`
	Revision    int64  `json:"revision"`
	LastAttempt int64  `json:"last_attempt"`
	LastSuccess int64  `json:"last_success"`
	LastError   string `json:"last_error"`
	NodeCount   int    `json:"node_count"`
}

func (s *UsageStore) Subscriptions() ([]SubscriptionSource, error) {
	out := []SubscriptionSource{}
	rows, err := s.readDB().Query(`SELECT id,name,url,enabled,revision,last_attempt,last_success,last_error,node_count FROM subscription_sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row SubscriptionSource
		if err := rows.Scan(&row.ID, &row.Name, &row.URL, &row.Enabled, &row.Revision, &row.LastAttempt, &row.LastSuccess, &row.LastError, &row.NodeCount); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
func (s *UsageStore) SaveSubscription(row SubscriptionSource) (int64, error) {
	if row.ID == 0 {
		res, err := s.db.Exec(`INSERT INTO subscription_sources(name,url,enabled) VALUES(?,?,?)`, row.Name, row.URL, row.Enabled)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	res, err := s.db.Exec(`UPDATE subscription_sources SET name=?,url=?,enabled=?,revision=revision+1,last_attempt=CASE WHEN url<>? THEN 0 ELSE last_attempt END WHERE id=?`, row.Name, row.URL, row.Enabled, row.URL, row.ID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, fmt.Errorf("subscription not found")
	}
	return row.ID, nil
}
func (s *UsageStore) DeleteSubscription(id int64) error {
	_, err := s.db.Exec(`DELETE FROM subscription_sources WHERE id=?`, id)
	return err
}
func (s *UsageStore) SubscriptionCurrent(row SubscriptionSource) bool {
	var n int
	err := s.readDB().QueryRow(`SELECT COUNT(*) FROM subscription_sources WHERE id=? AND revision=? AND enabled<>0`, row.ID, row.Revision).Scan(&n)
	return err == nil && n == 1
}
func (s *UsageStore) RecordSubscriptionFetch(row SubscriptionSource, count int, message string) error {
	now := time.Now().Unix()
	success := int64(0)
	if message == "" {
		success = now
	}
	_, err := s.db.Exec(`UPDATE subscription_sources SET last_attempt=?,last_success=CASE WHEN ?>0 THEN ? ELSE last_success END,last_error=?,node_count=CASE WHEN ?='' THEN ? ELSE node_count END WHERE id=? AND revision=?`, now, success, success, message, message, count, row.ID, row.Revision)
	return err
}

type ProbeCount struct {
	Total       int   `json:"probe_total"`
	Failures    int   `json:"probe_failures"`
	Consecutive int   `json:"probe_consecutive"`
	LastTest    int64 `json:"probe_last_test"`
	Retired     bool  `json:"probe_retired"`
}
type ProbeMeasurement struct {
	Identity string
	OK       bool
}

func (s *UsageStore) ProbeCounts() (map[string]ProbeCount, error) {
	rows, err := s.readDB().Query(`SELECT identity,total,failures,consecutive,last_test,retired FROM node_probe_history`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProbeCount{}
	for rows.Next() {
		var key string
		var c ProbeCount
		if err := rows.Scan(&key, &c.Total, &c.Failures, &c.Consecutive, &c.LastTest, &c.Retired); err != nil {
			return nil, err
		}
		out[key] = c
	}
	return out, rows.Err()
}

// RecordProbeMeasurements 在单事务内累加节点探测统计，并返回达到自动删除阈值的节点标识集合。
func (s *UsageStore) RecordProbeMeasurements(items []ProbeMeasurement, threshold int, mode string) (map[string]bool, error) {
	candidates := map[string]bool{}
	if len(items) == 0 {
		return candidates, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO node_probe_history(identity,total,failures,consecutive,last_test) VALUES(?,1,?,?,?) ON CONFLICT(identity) DO UPDATE SET total=total+1,failures=failures+excluded.failures,consecutive=CASE WHEN excluded.failures=0 THEN 0 ELSE consecutive+1 END,last_test=excluded.last_test,retired=CASE WHEN excluded.failures=0 THEN 0 ELSE retired END RETURNING failures,consecutive`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, item := range items {
		failed := 0
		if !item.OK {
			failed = 1
		}
		var total, streak int
		if err := stmt.QueryRowContext(ctx, item.Identity, failed, failed, time.Now().Unix()).Scan(&total, &streak); err != nil {
			return nil, err
		}
		value := streak
		if mode == "total" {
			value = total
		}
		if !item.OK && threshold > 0 && value >= threshold {
			candidates[item.Identity] = true
		} else {
			delete(candidates, item.Identity)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return candidates, nil
}
func (s *UsageStore) RetireProbeIdentities(keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, key := range keys {
		if _, err = tx.Exec(`UPDATE node_probe_history SET retired=1 WHERE identity=?`, key); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *UsageStore) ResetProbeCounts() error {
	_, err := s.db.Exec(`DELETE FROM node_probe_history`)
	return err
}

func (s *UsageStore) FinishSubscriptionSchedule(row SubscriptionSource) error {
	_, err := s.db.Exec(`UPDATE subscription_sources SET last_attempt=? WHERE id=? AND revision=?`, time.Now().Unix(), row.ID, row.Revision)
	return err
}
