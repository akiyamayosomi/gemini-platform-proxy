package exitpool

import "testing"

func TestUpdateNodeTestResult(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	n1 := Node{RawURI: "uri1", Name: "node1"}
	mgr.MergeNodes([]Node{n1})

	mgr.RecordTest("uri1", false, 100, "timeout")
	health := mgr.LoadHealth()
	h1, ok := health["uri1"]
	if !ok || h1.ConsecutiveFailures != 1 {
		t.Errorf("Expected 1 consecutive failure")
	}
	nodes := mgr.LoadNodes()
	if len(nodes) != 1 || nodes[0].Disabled {
		t.Errorf("Expected node1 to NOT be disabled after soft failure")
	}

	mgr.RecordTest("uri1", true, 50, "")
	health = mgr.LoadHealth()
	h2, ok := health["uri1"]
	if !ok || h2.SuccessCount != 1 {
		t.Errorf("Expected 1 success")
	}
	nodes = mgr.LoadNodes()
	if len(nodes) == 0 || nodes[0].Disabled {
		t.Errorf("Expected node1 to be enabled after success")
	}
}

func TestEnableNode(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	n1 := Node{RawURI: "uri1", Name: "node1", Disabled: true}
	mgr.MergeNodes([]Node{n1})

	mgr.RecordTest("uri1", false, 0, "timeout")

	ok := mgr.EnableNode("uri1")
	if !ok {
		t.Errorf("Expected EnableNode to return true")
	}
	nodes := mgr.LoadNodes()
	if len(nodes) != 1 || nodes[0].Disabled {
		t.Errorf("Expected node1 to be enabled")
	}
	health := mgr.LoadHealth()
	if h, hOK := health["uri1"]; hOK && h.CooldownUntil != 0 {
		t.Errorf("Expected cooldown to be cleared")
	}

	ok = mgr.EnableNode("nonexistent")
	if ok {
		t.Errorf("Expected EnableNode to return false for nonexistent node")
	}
}

func TestNetworkFailureAutoDisableAndProbeRecovery(t *testing.T) {
	mgr := NewManager(nil, nil, Hooks{}, func() int { return 3 })

	n1 := Node{RawURI: "uri1", Name: "node1"}
	n2 := Node{RawURI: "uri2", Name: "node2"}
	mgr.MergeNodes([]Node{n1, n2})

	mgr.RecordTest("uri1", false, 0, "dial tcp timeout")
	for _, n := range mgr.LoadNodes() {
		if n.RawURI == "uri1" && n.Disabled {
			t.Fatalf("单次网络类失败不应立即禁用 uri1")
		}
	}

	for i := 0; i < 2; i++ {
		mgr.RecordTest("uri1", false, 0, "dial tcp timeout")
	}

	if !mgr.IsDisabled("uri1") || mgr.HasEnabledNode("uri1") {
		t.Errorf("Expected uri1 Disabled=true after 3 consecutive network failures")
	}

	mgr.RecordTest("uri1", true, 123, "")
	if mgr.IsDisabled("uri1") {
		t.Fatalf("健康触发的禁用应在成功测速后自动解除")
	}

	for i := 0; i < 3; i++ {
		mgr.RecordTest("uri1", false, 0, "dial tcp timeout")
	}
	if !mgr.EnableNode("uri1") {
		t.Fatalf("EnableNode 应能手动恢复")
	}
	for i := 0; i < 3; i++ {
		mgr.RecordTest("uri1", false, 0, "dial tcp timeout")
	}
	mgr.BatchUpdateNodesDisabled([]string{"uri1"}, true)
	mgr.RecordTest("uri1", true, 123, "")
	if !mgr.IsDisabled("uri1") {
		t.Fatalf("人工禁用的节点不得被成功测速自动放开")
	}
}

func TestSortNodesByLatency(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})
	mgr.MergeNodes([]Node{
		{RawURI: "slow", Name: "slow"},
		{RawURI: "fast", Name: "fast"},
		{RawURI: "dis", Name: "dis", Disabled: true},
	})
	mgr.RecordTest("slow", true, 250, "")
	mgr.RecordTest("fast", true, 40, "")

	mgr.SortNodesByLatency()
	asc := mgr.LoadNodes()
	if asc[0].RawURI != "fast" || asc[1].RawURI != "slow" || asc[2].RawURI != "dis" {
		t.Fatalf("unexpected asc order: %+v", asc)
	}

	mgr.SortNodesByLatencyDesc()
	desc := mgr.LoadNodes()
	if desc[0].RawURI != "slow" || desc[1].RawURI != "fast" || desc[2].RawURI != "dis" {
		t.Fatalf("unexpected desc order: %+v", desc)
	}
}
