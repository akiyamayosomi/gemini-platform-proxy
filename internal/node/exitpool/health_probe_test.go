package exitpool

import (
	"path/filepath"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestHealthProbeRejectsStaleManualChanges(t *testing.T) {
	for _, edit := range []string{"manual-disable", "enable-disable", "delete-reimport", "newer-probe"} {
		t.Run(edit, func(t *testing.T) {
			m := newMemMgr(nil, Hooks{})
			m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
			m.DisableByHealth([]string{"node"})
			probe, ok := m.BeginNodeProbe("node")
			if !ok {
				t.Fatal("missing node probe")
			}
			switch edit {
			case "manual-disable":
				m.BatchUpdateNodesDisabled([]string{"node"}, true)
			case "enable-disable":
				m.EnableNode("node")
				m.DisableByHealth([]string{"node"})
			case "delete-reimport":
				m.DeleteNode("node")
				m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
				m.DisableByHealth([]string{"node"})
			case "newer-probe":
				m.BeginNodeProbe("node")
			}
			applied, _, _ := m.FinishNodeProbe(probe, true, 10, "", false)
			if applied || !m.LoadNodes()[0].Disabled {
				t.Fatal("stale success revived a node")
			}
		})
	}
}

func TestHealthProbeOnlyCurrentSuccessRecovers(t *testing.T) {
	m := newMemMgr(nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
	m.DisableByHealth([]string{"node"})
	probe, ok := m.BeginNodeProbe("node")
	if !ok {
		t.Fatal("missing health probe")
	}
	applied, recovered, _ := m.FinishNodeProbe(probe, true, 10, "", false)
	if !applied || !recovered || m.LoadNodes()[0].Disabled || len(m.HealthAutoDisabledURIs()) != 0 {
		t.Fatal("fresh success did not recover")
	}
	if applied, _, _ := m.FinishNodeProbe(probe, false, 0, "dial tcp refused", false); applied {
		t.Fatal("probe claim reused")
	}
}

func TestBatchProbeFailureIsManualDisable(t *testing.T) {
	m := newMemMgr(nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
	probe, _ := m.BeginNodeProbe("node")
	applied, recovered, _ := m.FinishNodeProbe(probe, false, 15, "dial tcp: connection refused", true)
	if !applied || recovered || !m.LoadNodes()[0].Disabled || len(m.HealthAutoDisabledURIs()) != 0 {
		t.Fatal("batch failure was not manually disabled")
	}
	m.RecordTest("node", true, 10, "")
	if !m.LoadNodes()[0].Disabled {
		t.Fatal("manual disable recovered automatically")
	}
	m.EnableNode("node")
	if len(m.HealthAutoDisabledURIs()) != 0 || m.LoadHealth()["node"].NetworkFailureStreak != 0 {
		t.Fatal("manual enable retained health-disable state")
	}
}

func TestNetworkDisableThresholdDoesNotCountBusinessErrors(t *testing.T) {
	m := newMemMgr(nil, Hooks{})
	m.healthThreshold = func() int { return 2 }
	m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
	for _, err := range []string{"HTTP 500", "model not found", "dial tcp: connection refused"} {
		m.RecordTest("node", false, 1, err)
	}
	if m.LoadNodes()[0].Disabled {
		t.Fatal("business failures inflated network streak")
	}
	m.RecordTest("node", false, 1, "dial tcp: connection refused")
	if !m.LoadNodes()[0].Disabled {
		t.Fatal("consecutive network failures failed to disable")
	}
}

func TestCanceledProbeDoesNotDisable(t *testing.T) {
	m := newMemMgr(nil, Hooks{})
	m.MergeNodes([]Node{{RawURI: "node", Name: "node"}})
	probe, _ := m.BeginNodeProbe("node")
	m.FinishNodeProbe(probe, false, 0, "dial tcp: context canceled", true)
	if m.LoadNodes()[0].Disabled || m.LoadHealth()["node"].FailCount != 0 {
		t.Fatal("cancellation counted as failure")
	}
}

func TestBatchManualDisablePersistsAndFailedEditsPreserveRecovery(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "health.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	m := NewManager(database, nil, Hooks{}, nil)
	m.MergeNodes([]Node{{RawURI: "batch", Name: "batch"}, {RawURI: "auto", Name: "auto"}})
	m.DisableByHealth([]string{"batch", "auto"})
	probe, _ := m.BeginNodeProbe("batch")
	m.FinishNodeProbe(probe, false, 10, "dial tcp: connection refused", true)
	reloaded := NewManager(database, nil, Hooks{}, nil)
	if !reloaded.IsDisabled("batch") || reloaded.HealthAutoDisabledURIs()["batch"] {
		t.Fatal("manual provenance did not survive reload")
	}
	database.Close()
	m.BatchUpdateNodesDisabled([]string{"auto"}, true)
	if !m.HealthAutoDisabledURIs()["auto"] {
		t.Fatal("failed disable discarded recovery provenance")
	}
	if m.EnableNode("auto") || !m.IsDisabled("auto") || !m.HealthAutoDisabledURIs()["auto"] {
		t.Fatal("failed enable changed memory state")
	}
}
