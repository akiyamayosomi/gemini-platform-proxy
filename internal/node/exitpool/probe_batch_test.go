package exitpool

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestBatchProbesPersistManualDisableRecoveryAndRejectStaleClaims(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	m := NewManager(database, nil, Hooks{}, nil)
	m.MergeNodes([]Node{{RawURI: "bad"}, {RawURI: "recover"}, {RawURI: "manual", Disabled: true}, {RawURI: "locked", Locked: true}, {RawURI: "edited"}, {RawURI: "deleted"}, {RawURI: "canceled"}})
	m.DisableByHealth([]string{"recover"})
	results := []NodeProbeResult{}
	for _, uri := range []string{"bad", "recover", "manual", "locked", "edited", "deleted", "canceled"} {
		probe, _ := m.BeginNodeProbe(uri)
		results = append(results, NodeProbeResult{Probe: probe, OK: uri == "recover" || uri == "manual", ElapsedMS: 12, Error: "connection refused"})
	}
	results[len(results)-1].Error = "context canceled"
	m.BatchUpdateNodesDisabled([]string{"edited"}, true)
	m.DeleteNode("deleted")
	m.MergeNodes([]Node{{RawURI: "deleted", Name: "reimported"}})
	out, err := m.FinishBatchNodeProbes(results)
	if err != nil {
		t.Fatal(err)
	}
	if !out[0].Applied || !out[0].Disabled || !out[1].Recovered || out[1].Disabled || !out[2].Disabled || out[3].Disabled {
		t.Fatal(out)
	}
	for _, i := range []int{4, 5, 6} {
		if out[i].Applied {
			t.Fatal("stale/canceled result applied", i)
		}
	}
	m.flushHealthDirty(true)
	reloaded := NewManager(database, nil, Hooks{}, nil)
	if !reloaded.IsDisabled("bad") || reloaded.IsDisabled("recover") || !reloaded.IsDisabled("manual") || reloaded.IsDisabled("locked") || reloaded.IsDisabled("deleted") {
		t.Fatal("persisted state mismatch")
	}
	if reloaded.HealthAutoDisabledURIs()["bad"] {
		t.Fatal("batch failure entered auto recovery")
	}
	if m.HasEnabledNode("bad") || m.HasEnabledNode("manual") {
		t.Fatal("disabled node remained enabled")
	}
}

func TestBatchProbeTransactionFailureChangesNoMemory(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(database, nil, Hooks{}, nil)
	m.MergeNodes([]Node{{RawURI: "bad"}, {RawURI: "auto"}})
	m.DisableByHealth([]string{"auto"})
	bad, _ := m.BeginNodeProbe("bad")
	auto, _ := m.BeginNodeProbe("auto")
	database.Close()
	out, err := m.FinishBatchNodeProbes([]NodeProbeResult{{Probe: bad, Error: "connection refused"}, {Probe: auto, OK: true}})
	if err == nil || out[0].Applied || out[1].Applied || m.IsDisabled("bad") || !m.HealthAutoDisabledURIs()["auto"] {
		t.Fatal("failed transaction mutated memory", err, out)
	}
	if m.LoadHealth()["bad"].FailCount != 0 || m.LoadHealth()["auto"].SuccessCount != 0 {
		t.Fatal("failed transaction changed health")
	}
}

func TestManualEditInvalidatesPendingProbe(t *testing.T) {
	m := NewManager(nil, nil, Hooks{}, nil)
	m.MergeNodes([]Node{{RawURI: "node"}, {RawURI: "other"}})
	probe, _ := m.BeginNodeProbe("node")
	m.BatchUpdateNodesDisabled([]string{"node"}, true)
	results, _ := m.FinishBatchNodeProbes([]NodeProbeResult{{Probe: probe, OK: true}})
	if results[0].Applied || !m.IsDisabled("node") {
		t.Fatal("pending success undid manual disable")
	}
}

func BenchmarkBatchProbeCommit(b *testing.B) {
	m := NewManager(nil, nil, Hooks{}, nil)
	nodes := make([]Node, 5000)
	for i := range nodes {
		nodes[i] = Node{RawURI: fmt.Sprintf("uri%d", i)}
	}
	m.MergeNodes(nodes)
	results := make([]NodeProbeResult, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		for i := range results {
			m.EnableNode(nodes[i].RawURI)
			probe, _ := m.BeginNodeProbe(nodes[i].RawURI)
			results[i] = NodeProbeResult{Probe: probe, Error: "connection refused"}
		}
		b.StartTimer()
		_, _ = m.FinishBatchNodeProbes(results)
	}
}
