package db

import (
	"context"
	"database/sql"
	"time"
)

// LoadRunSummary 读取持久化的运行统计摘要。
func (s *UsageStore) LoadRunSummary() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var payload []byte
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM run_summary WHERE singleton=1").Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return payload, err
}

func (s *UsageStore) SaveRunSummary(payload []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(ctx, "INSERT INTO run_summary(singleton,payload) VALUES(1,?) ON CONFLICT(singleton) DO UPDATE SET payload=excluded.payload", string(payload))
	return err
}

// UpdateRunSummaryTx 在 BEGIN IMMEDIATE 事务中原子读取当前 run_summary（不存在时传 nil），
// 由 fn 基于最新快照合并增量并决定是否写回，避免多进程交接窗口互相覆盖。
func (s *UsageStore) UpdateRunSummaryTx(fn func(current []byte) (next []byte, write bool, err error)) error {
	if s == nil || s.db == nil {
		return sql.ErrConnDone
	}
	if fn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		var current []byte
		err := conn.QueryRowContext(ctx, "SELECT payload FROM run_summary WHERE singleton=1").Scan(&current)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows {
			current = nil
		}
		next, write, err := fn(current)
		if err != nil {
			return err
		}
		if !write {
			return nil
		}
		_, err = conn.ExecContext(ctx,
			"INSERT INTO run_summary(singleton,payload) VALUES(1,?) ON CONFLICT(singleton) DO UPDATE SET payload=excluded.payload",
			string(next),
		)
		return err
	})
}
