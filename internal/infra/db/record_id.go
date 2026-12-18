package db

import (
	"context"
	"fmt"
	"time"
)

// NextRecordID 从 sqlite_sequence 批量预留编号段，分配单调递增的请求记录编号。
func (s *UsageStore) NextRecordID() (int64, error) {
	s.recordIDMu.Lock()
	defer s.recordIDMu.Unlock()
	if s.nextRecordID >= s.recordIDLimit {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq) SELECT 'usage_log',COALESCE((SELECT MAX(id) FROM usage_log),0) WHERE NOT EXISTS(SELECT 1 FROM sqlite_sequence WHERE name='usage_log')`)
		if err != nil {
			return 0, err
		}
		var base int64
		if err = tx.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name='usage_log'`).Scan(&base); err != nil {
			return 0, err
		}
		if base > 9223372036854775743 {
			return 0, fmt.Errorf("usage record number exhausted")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE sqlite_sequence SET seq=? WHERE name='usage_log'`, base+64); err != nil {
			return 0, err
		}
		if err = tx.Commit(); err != nil {
			return 0, err
		}
		s.nextRecordID = base
		s.recordIDLimit = base + 64
	}
	s.nextRecordID++
	return s.nextRecordID, nil
}
