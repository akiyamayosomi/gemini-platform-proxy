package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSubscriptionSourcesPersistenceRevisionAndStaleFetch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subscriptions.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewUsageStore(database)
	id, err := s.SaveSubscription(SubscriptionSource{Name: "local", URL: "https://example.test/sub?token=sample", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.Subscriptions()
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatal(rows, err)
	}
	old := rows[0]
	if !s.SubscriptionCurrent(old) {
		t.Fatal("new source not current")
	}
	if _, err = s.SaveSubscription(SubscriptionSource{Name: "duplicate", URL: old.URL, Enabled: true}); err == nil {
		t.Fatal("duplicate URL accepted")
	}
	changed := old
	changed.Enabled = false
	if _, err = s.SaveSubscription(changed); err != nil {
		t.Fatal(err)
	}
	if s.SubscriptionCurrent(old) {
		t.Fatal("stale source still current")
	}
	if err = s.RecordSubscriptionFetch(old, 99, ""); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.Subscriptions()
	if rows[0].NodeCount != 0 || rows[0].LastSuccess != 0 {
		t.Fatal("stale fetch overwritten source", rows)
	}
	changed = rows[0]
	changed.Enabled = true
	changed.URL = "https://example.test/new"
	if _, err = s.SaveSubscription(changed); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.Subscriptions()
	if err = s.RecordSubscriptionFetch(rows[0], 3, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishSubscriptionSchedule(rows[0]); err != nil {
		t.Fatal(err)
	}
	if err = database.Close(); err != nil {
		t.Fatal(err)
	}
	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	rows, err = NewUsageStore(database).Subscriptions()
	if err != nil || len(rows) != 1 || rows[0].NodeCount != 3 || rows[0].LastSuccess == 0 || time.Since(time.Unix(rows[0].LastAttempt, 0)) > 5*time.Second {
		t.Fatal(rows, err)
	}
}
func TestProbeMeasurementsModesPersistenceAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "probes.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewUsageStore(database)
	for _, ok := range []bool{false, true, false} {
		candidates, err := s.RecordProbeMeasurements([]ProbeMeasurement{{Identity: "one", OK: ok}}, 2, "consecutive")
		if err != nil || len(candidates) != 0 {
			t.Fatal(candidates, err)
		}
	}
	counts, _ := s.ProbeCounts()
	if counts["one"].Failures != 2 || counts["one"].Consecutive != 1 || counts["one"].Total != 3 {
		t.Fatal(counts)
	}
	candidates, err := s.RecordProbeMeasurements([]ProbeMeasurement{{Identity: "one", OK: false}}, 3, "total")
	if err != nil || !candidates["one"] {
		t.Fatal(candidates, err)
	}
	if err = s.RetireProbeIdentities([]string{"one"}); err != nil {
		t.Fatal(err)
	}
	if err = database.Close(); err != nil {
		t.Fatal(err)
	}
	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	s = NewUsageStore(database)
	counts, err = s.ProbeCounts()
	if err != nil || !counts["one"].Retired || counts["one"].Failures != 3 {
		t.Fatal(counts, err)
	}
	if err = s.ResetProbeCounts(); err != nil {
		t.Fatal(err)
	}
	counts, _ = s.ProbeCounts()
	if len(counts) != 0 {
		t.Fatal(counts)
	}
}
func TestProbeMeasurementBatchIsAtomic(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.db.Exec(`CREATE TRIGGER reject_bad_probe BEFORE INSERT ON node_probe_history WHEN NEW.identity='reject' BEGIN SELECT RAISE(ABORT,'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordProbeMeasurements([]ProbeMeasurement{{Identity: "good", OK: false}, {Identity: "reject", OK: false}}, 1, "total"); err == nil {
		t.Fatal("failure not propagated")
	}
	counts, _ := s.ProbeCounts()
	if len(counts) != 0 {
		t.Fatal("partial batch committed", counts)
	}
}

func TestManuallyRecoveredProbeClearsRetiredMarkerButKeepsFailureHistory(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.RecordProbeMeasurements([]ProbeMeasurement{{Identity: "recover", OK: false}}, 1, "total")
	s.RetireProbeIdentities([]string{"recover"})
	if _, err := s.RecordProbeMeasurements([]ProbeMeasurement{{Identity: "recover", OK: true}}, 1, "total"); err != nil {
		t.Fatal(err)
	}
	counts, _ := s.ProbeCounts()
	if counts["recover"].Retired || counts["recover"].Failures != 1 || counts["recover"].Consecutive != 0 {
		t.Fatal(counts)
	}
}
