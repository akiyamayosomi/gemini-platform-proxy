package nodestore

import "testing"

func TestHealthBatchPreservesSnapshotsAndDeletedNodes(t *testing.T) {
	setupDB(t)
	if err := SaveNodes(testDB, "nodes", []NodeRow{{RawURI: "alive", Type: "socks5", Name: "alive"}}); err != nil {
		t.Fatal(err)
	}
	rows := make([]HealthRow, 0, 101)
	for i := 1; i <= 100; i++ {
		rows = append(rows, HealthRow{RawURI: "alive", SuccessCount: i, FailCount: 100 - i})
	}
	rows = append(rows, HealthRow{RawURI: "deleted", SuccessCount: 9})
	if err := UpsertHealthBatch(testDB, "node_health", "nodes", rows); err != nil {
		t.Fatal(err)
	}
	var success, failed int
	if err := testDB.QueryRow("SELECT success_count,fail_count FROM node_health WHERE raw_uri='alive'").Scan(&success, &failed); err != nil {
		t.Fatal(err)
	}
	if success != 100 || failed != 0 {
		t.Fatalf("batch reordered snapshots: %d %d", success, failed)
	}
	var count int
	if err := testDB.QueryRow("SELECT COUNT(*) FROM node_health WHERE raw_uri='deleted'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted node resurrected: %d %v", count, err)
	}
}
