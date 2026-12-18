package exitpool

import (
	"testing"
	"time"
)

func TestExpressTLSHandshakeRequiresThreeConsecutiveFailures(t *testing.T) {
	m := newMemMgr(identityByFragment{}, Hooks{})
	uri := "https://tls.test"
	m.MergeNodes([]Node{{RawURI: uri}})
	for i := 0; i < 2; i++ {
		m.RecordExpressTLSHandshake(uri, false)
	}
	if m.IsDisabled(uri) {
		t.Fatal("disabled after two handshake failures")
	}
	m.RecordExpressTLSHandshake(uri, true)
	for i := 0; i < 3; i++ {
		m.RecordExpressTLSHandshake(uri, false)
		if m.IsDisabled(uri) != (i == 2) {
			t.Fatalf("unexpected disabled state after %d consecutive failures", i+1)
		}
	}
}

func TestGoogleExitRestrictionsPersistAndRequireProbe(t *testing.T) {
	identity := identityByFragment{}
	m, database := setupDBMgr(t, identity, Hooks{})
	if _, err := database.Exec("CREATE TABLE exit_express_quarantine (identity TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	blocked := Node{RawURI: "https://blocked.test#original"}
	temp := Node{RawURI: "https://temporary.test"}
	m.MergeNodes([]Node{blocked, temp})
	m.BlockGoogleExit(blocked.RawURI)
	earliest := time.Now().Add(24 * time.Hour).UnixMilli()
	m.QuarantineExpressExit(temp.RawURI)

	restored := NewManager(database, identity, Hooks{}, nil)
	renamed := Node{RawURI: "https://blocked.test#renamed"}
	restored.MergeNodes([]Node{renamed})
	restored.BatchUpdateNodesDisabled([]string{renamed.RawURI, temp.RawURI}, false)
	for _, node := range []Node{renamed, temp} {
		if !restored.IsDisabled(node.RawURI) || restored.EnableNode(node.RawURI) {
			t.Fatalf("restriction bypassed for %s", node.RawURI)
		}
	}
	if _, ok := restored.BeginNodeProbe(renamed.RawURI); ok {
		t.Fatal("permanently blocked node was probed")
	}
	if got := restored.expressQuarantined[exitURIHash(temp.RawURI)]; got < earliest {
		t.Fatalf("persisted deadline %d precedes minimum %d", got, earliest)
	}
	if _, ok := restored.BeginNodeProbe(temp.RawURI); ok {
		t.Fatal("node was eligible for a probe before its cooldown elapsed")
	}
	restored.RecordTest(temp.RawURI, true, 1, "")
	if !restored.IsDisabled(temp.RawURI) {
		t.Fatal("early successful probe revived node")
	}
	if _, err := database.Exec("UPDATE exit_express_quarantine SET probe_after_ms = ? WHERE identity = ?", time.Now().Add(-time.Second).UnixMilli(), exitURIHash(temp.RawURI)); err != nil {
		t.Fatal(err)
	}
	restored = NewManager(database, identity, Hooks{}, nil)
	if !restored.IsDisabled(temp.RawURI) || restored.EnableNode(temp.RawURI) {
		t.Fatal("expiry restored node without a successful probe")
	}
	for _, success := range []bool{false, true} {
		probe, ok := restored.BeginNodeProbe(temp.RawURI)
		if !ok {
			t.Fatal("temporarily disabled node was excluded from probes")
		}
		if _, err := restored.FinishBatchNodeProbes([]NodeProbeResult{{Probe: probe, OK: success}}); err != nil {
			t.Fatal(err)
		}
		if restored.IsDisabled(temp.RawURI) == success {
			t.Fatal("probe did not leave the expected disabled state")
		}
	}
	if NewManager(database, identity, Hooks{}, nil).IsDisabled(temp.RawURI) {
		t.Fatal("probe recovery did not survive reload")
	}
}

func TestGoogleBlockExitPersistsNodeDisabledAndSurvivesSubscriptionMergeAndReload(t *testing.T) {
	identity := identityByFragment{}
	activeMgr, database := setupDBMgr(t, identity, Hooks{})
	standbyMgr := NewManager(database, identity, Hooks{}, nil)
	standbyMgr.EnsureLoaded()

	blocked := Node{RawURI: "vless://1.2.3.4:443#same-id", Type: "vless", Name: "bad-google"}
	healthy := Node{RawURI: "vless://5.6.7.8:443#good-id", Type: "vless", Name: "good"}
	activeMgr.MergeNodes([]Node{blocked, healthy})
	activeMgr.BlockGoogleExit(blocked.RawURI)

	var dbDisabled int
	if err := database.QueryRow("SELECT disabled FROM nodes WHERE raw_uri = ?", blocked.RawURI).Scan(&dbDisabled); err != nil {
		t.Fatalf("query nodes.disabled: %v", err)
	}
	if dbDisabled != 1 {
		t.Fatalf("BlockGoogleExit did not persist nodes.disabled=1 in DB: got %d", dbDisabled)
	}

	// standby 槽位 promote 时调用 ReloadFromDB() 应立即感知黑名单与最新节点状态。
	if err := standbyMgr.ReloadFromDB(); err != nil {
		t.Fatalf("standby ReloadFromDB: %v", err)
	}
	if !standbyMgr.IsDisabled(blocked.RawURI) || standbyMgr.HasEnabledNode(blocked.RawURI) {
		t.Fatal("standby ReloadFromDB did not load blocked disabled state")
	}

	// 清空禁用节点能够把 Google 黑名单节点从 nodes 表删除。
	if deleted := activeMgr.DeleteDisabled(); deleted != 1 {
		t.Fatalf("DeleteDisabled removed %d nodes, want 1", deleted)
	}

	// 订阅再次拉回同一身份的新 URI 时，必须自动保持 Disabled = true（落盘与内存一致）。
	reimported := Node{RawURI: "vless://1.2.3.4:443#reimported-name", Type: "vless", Name: "bad-google-reimported", Disabled: false}
	added, err := activeMgr.MergeSubscriptionNodes([]Node{reimported})
	if err != nil || added != 1 {
		t.Fatalf("MergeSubscriptionNodes added=%d err=%v", added, err)
	}
	if !activeMgr.IsDisabled(reimported.RawURI) {
		t.Fatal("reimported Google-blocked subscription node was not marked disabled in memory")
	}
	if err := database.QueryRow("SELECT disabled FROM nodes WHERE raw_uri = ?", reimported.RawURI).Scan(&dbDisabled); err != nil || dbDisabled != 1 {
		t.Fatalf("reimported Google-blocked subscription node disabled=%d err=%v, want 1", dbDisabled, err)
	}
}
