package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPoolStatsCurrentURIAndLegacyWindow(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.db.Exec(`INSERT INTO nodes(raw_uri,type,name) VALUES ('current','vless','same'),('other','vless','second')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.InsertBatch([]UsageRecord{
		{TS: 100, NodeURI: "current", NodeName: "same", Success: true},
		{TS: 101, NodeName: "same", Success: false},
		{TS: 102, NodeURI: "deleted", NodeName: "same", Success: true},
		{TS: 1, NodeURI: "current", NodeName: "same", Success: true},
	}); err != nil {
		t.Fatal(err)
	}
	var recs []RaceRecord
	for range 10000 {
		recs = append(recs, RaceRecord{TS: 100, NodeURI: "deleted", NodeName: "same", Outcome: "win"})
	}
	recs = append(recs, RaceRecord{TS: 100, NodeURI: "current", NodeName: "same", Outcome: "ratelimit", ElapsedMs: 20}, RaceRecord{TS: 101, NodeName: "same", Outcome: "win", ElapsedMs: 40}, RaceRecord{TS: 1, NodeURI: "current", Outcome: "error"})
	if err = s.InsertRaceBatch(recs); err != nil {
		t.Fatal(err)
	}
	usage, err := s.PoolUsageByNode(context.Background(), 50, 200)
	if err != nil || len(usage) != 2 {
		t.Fatal(usage, err)
	}
	for _, r := range usage {
		if r.Requests != 1 || r.RawURI == "deleted" {
			t.Fatal(r)
		}
	}
	race, err := s.PoolRaceByNode(context.Background(), 50, 200)
	if err != nil || len(race) != 2 {
		t.Fatal(race, err)
	}
	var attempts, limits, wins int
	for _, r := range race {
		attempts += r.Attempts
		limits += r.RateLimits
		wins += r.Wins
	}
	if attempts != 2 || limits != 1 || wins != 1 {
		t.Fatal(race)
	}
	full, err := s.RaceByNode(50, 200)
	if err != nil || len(full) != 3 {
		t.Fatal(full, err)
	}
	if _, err = s.db.Exec(`DELETE FROM nodes`); err != nil {
		t.Fatal(err)
	}
	empty, err := s.PoolRaceByNode(context.Background(), 50, 200)
	if err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
}

func TestHistoryReaderIsolationReadOnlyAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	r, err := OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	s := NewUsageStoreWithReader(w, r)
	if _, err = r.Exec(`INSERT INTO nodes(raw_uri,type,name) VALUES ('bad','vless','bad')`); err == nil {
		t.Fatal("history reader allowed writes")
	}
	if err = s.InsertRaceBatch([]RaceRecord{{TS: 100, NodeURI: "a", Outcome: "win"}}); err != nil {
		t.Fatal(err)
	}
	// Hold a real read snapshot and occupy the read pool. WAL must still permit
	// a node edit and stats flush on the writer; canceled reads must stop waiting.
	maxConns := max(1, r.Stats().MaxOpenConnections)
	txs := make([]*sql.Tx, 0, maxConns)
	defer func() {
		for _, tx := range txs {
			_ = tx.Rollback()
		}
	}()
	for range maxConns {
		tx, err := r.Begin()
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err = tx.QueryRow(`SELECT count(*) FROM race_log`).Scan(&n); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		txs = append(txs, tx)
	}
	done := make(chan error, 1)
	go func() {
		_, e := w.Exec(`INSERT INTO nodes(raw_uri,type,name) VALUES ('a','vless','a')`)
		if e == nil {
			e = s.InsertRaceBatch([]RaceRecord{{TS: 101, NodeURI: "a", Outcome: "ratelimit"}})
		}
		done <- e
	}()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("node writes blocked by history reader")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = s.PoolRaceByNode(ctx, 0, 200); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("read pool wait ignored deadline", err)
	}
	for _, tx := range txs {
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	txs = nil
	rows, err := s.PoolRaceByNode(context.Background(), 0, 200)
	if err != nil || len(rows) != 1 || rows[0].Attempts != 2 {
		t.Fatal(rows, err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err = s.PoolRaceByNode(ctx, 0, 200); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	revision := s.StatsRevision()
	if _, err = s.ResetRaceAll(); err != nil {
		t.Fatal(err)
	}
	if s.StatsRevision() == revision {
		t.Fatal("reset did not invalidate stats")
	}
	if _, err = OpenReader(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("reader created missing database")
	}
}
