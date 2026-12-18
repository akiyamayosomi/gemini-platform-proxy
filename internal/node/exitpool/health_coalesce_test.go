package exitpool

import (
	"testing"
	"time"
)

func TestHealthCoalescesCumulativeUpdatesAndDrains(t *testing.T) {
	m, database := setupDBMgr(t, nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "a", Name: "A"}})
	for i := 0; i < 1000; i++ {
		m.RecordTest("a", true, float64(i), "")
	}
	m.mu.Lock()
	pending := len(m.healthDirty)
	m.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pending=%d, want one latest snapshot", pending)
	}
	m.StartHealthWorker()
	m.StopHealthWorker()
	var count int
	var ms float64
	if err := database.QueryRow("SELECT success_count,last_test_ms FROM node_health WHERE raw_uri='a'").Scan(&count, &ms); err != nil {
		t.Fatal(err)
	}
	if count != 1000 || ms != 999 || m.healthWriteBatches != 1 {
		t.Fatalf("count=%d ms=%f batches=%d", count, ms, m.healthWriteBatches)
	}
}

func TestHealthQueuedSnapshotCannotContaminateReimport(t *testing.T) {
	m, database := setupDBMgr(t, nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "a"}})
	m.RecordTest("a", true, 123, "")
	m.DeleteNode("a")
	m.MergeNodes([]Node{{RawURI: "a", Name: "new"}})
	m.StartHealthWorker()
	m.StopHealthWorker()
	var count int
	if err := database.QueryRow("SELECT count(*) FROM node_health WHERE raw_uri='a'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("old snapshot attached to new node")
	}
}

func TestHealthDatabaseFailureRetainsLatestAndStops(t *testing.T) {
	m, database := setupDBMgr(t, nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "a"}})
	_ = database.Close()
	m.RecordTest("a", true, 11, "")
	if m.flushHealthDirty(false) {
		t.Fatal("closed DB reported successful flush")
	}
	if len(m.healthDirty) != 1 {
		t.Fatal("failed write lost dirty state")
	}
	m.StartHealthWorker()
	done := make(chan struct{})
	go func() { m.StopHealthWorker(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown retries forever on broken DB")
	}
}
