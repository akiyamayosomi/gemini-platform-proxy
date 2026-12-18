package exitpool

import (
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"path/filepath"
	"testing"
)

func TestSubscriptionAppendPreservesExistingHealthAndCommitsAtomically(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	m := NewManager(database, nil, Hooks{}, nil)
	if _, err = m.MergeSubscriptionNodes([]Node{{RawURI: "existing", Name: "original"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = database.Exec(`INSERT INTO node_health(raw_uri,success_count) VALUES('existing',7)`); err != nil {
		t.Fatal(err)
	}
	if added, err := m.MergeSubscriptionNodes([]Node{{RawURI: "existing", Name: "changed"}, {RawURI: "new"}}); err != nil || added != 1 {
		t.Fatal(added, err)
	}
	var count int
	if err = database.QueryRow(`SELECT success_count FROM node_health WHERE raw_uri='existing'`).Scan(&count); err != nil || count != 7 {
		t.Fatal("existing health lost", count, err)
	}
	if _, err = database.Exec(`CREATE TRIGGER reject_subscription BEFORE INSERT ON nodes WHEN NEW.raw_uri='bad' BEGIN SELECT RAISE(ABORT,'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = m.MergeSubscriptionNodes([]Node{{RawURI: "good"}, {RawURI: "bad"}}); err == nil {
		t.Fatal("write failure hidden")
	}
	if len(m.LoadNodes()) != 2 {
		t.Fatal("failed import mutated memory")
	}
	database.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&count)
	if count != 2 {
		t.Fatal("partial import committed", count)
	}
}
func TestFailedProbeDeletionProtectsManualChangesAndLocks(t *testing.T) {
	for _, mode := range []string{"remove", "reenable", "reimport", "locked"} {
		t.Run(mode, func(t *testing.T) {
			m := newMemMgr(nil, Hooks{})
			m.MergeNodes([]Node{{RawURI: "node", Locked: mode == "locked"}})
			claim, _ := m.BeginNodeProbe("node")
			out, err := m.FinishBatchNodeProbes([]NodeProbeResult{{Probe: claim, OK: false, Error: "timeout"}})
			if err != nil || !out[0].Applied {
				t.Fatal(out, err)
			}
			if mode == "reenable" {
				m.BatchUpdateNodesDisabled([]string{"node"}, false)
			}
			if mode == "reimport" {
				m.DeleteNode("node")
				m.MergeNodes([]Node{{RawURI: "node"}})
			}
			removed := m.DeleteFailedProbes([]NodeProbe{claim})
			if mode == "remove" {
				if len(removed) != 1 || len(m.LoadNodes()) != 0 {
					t.Fatal(removed)
				}
			} else if len(removed) != 0 || len(m.LoadNodes()) != 1 {
				t.Fatal("protected node deleted", removed)
			}
		})
	}
}

func TestSubscriptionMergeDeduplicatesRenamedConnectionsAndCacheSurvivesFailure(t *testing.T) {
	m := newMemMgr(identityByFragment{}, Hooks{})
	if count, err := m.MergeSubscriptionNodes([]Node{{RawURI: "server#old"}, {RawURI: "server#duplicate"}}); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if count, err := m.MergeSubscriptionNodes([]Node{{RawURI: "server#renamed"}}); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	m.DeleteNode("server#old")
	if count, err := m.MergeSubscriptionNodes([]Node{{RawURI: "server#new"}}); err != nil || count != 1 {
		t.Fatal("stale cache blocked deleted identity", count, err)
	}
}
