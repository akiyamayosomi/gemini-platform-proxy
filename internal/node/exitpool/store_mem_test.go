package exitpool

import (
	"testing"
	"time"
)

func TestGetNodeName(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	mgr.MergeNodes([]Node{{RawURI: "uri1", Name: "node1"}})
	if name := mgr.NodeName("uri1"); name != "node1" {
		t.Fatalf("expected node1, got %q", name)
	}
	if name := mgr.NodeName("missing"); name != "Unknown" {
		t.Fatalf("expected Unknown for missing uri, got %q", name)
	}
}

func TestURIForName(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	mgr.MergeNodes([]Node{
		{RawURI: "uri1", Name: "node1"},
		{RawURI: "uri2", Name: "node1"},
		{RawURI: "uri3", Name: "node3"},
	})

	t.Run("hit", func(t *testing.T) {
		if got := mgr.URIForName("node1"); got != "uri1" {
			t.Fatalf("expected first matching uri1, got %q", got)
		}
	})

	t.Run("miss_falls_back_to_name", func(t *testing.T) {
		if got := mgr.URIForName("node-missing"); got != "node-missing" {
			t.Fatalf("expected fallback to name itself, got %q", got)
		}
	})

	t.Run("empty_name_returns_empty", func(t *testing.T) {
		if got := mgr.URIForName(""); got != "" {
			t.Fatalf("expected empty for empty name, got %q", got)
		}
	})

	t.Run("uri_as_name_falls_back_to_self", func(t *testing.T) {
		if got := mgr.URIForName("vmess://example.com:443"); got != "vmess://example.com:443" {
			t.Fatalf("expected URI-as-name to fall back to itself, got %q", got)
		}
	})
}

func TestTestProgressLifecycle(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	if mgr.IsTestRunning() {
		t.Fatal("expected not running initially")
	}
	if !mgr.StartTestProgress(5) {
		t.Fatal("expected first start to succeed")
	}
	if !mgr.IsTestRunning() {
		t.Fatal("expected running after start")
	}
	if mgr.StartTestProgress(5) {
		t.Fatal("expected second start to be rejected while running")
	}

	p := mgr.GetTestProgress()
	if p.Total != 5 || p.Done != 0 || p.CurrentNode != "准备中..." {
		t.Fatalf("unexpected initial progress: %+v", p)
	}

	mgr.UpdateTestProgress("nodeA", true)
	mgr.UpdateTestProgress("nodeB", false)
	p = mgr.GetTestProgress()
	if p.Done != 2 || p.OkCount != 1 || p.FailCount != 1 || p.CurrentNode != "nodeB" {
		t.Fatalf("unexpected progress after updates: %+v", p)
	}

	mgr.FinishTestProgress()
	if mgr.IsTestRunning() {
		t.Fatal("expected not running after finish")
	}
	if p := mgr.GetTestProgress(); p.CurrentNode != "测试完成" {
		t.Fatalf("expected 测试完成 marker, got %q", p.CurrentNode)
	}
	if !mgr.CheckTestControl() {
		t.Fatal("expected CheckTestControl true after finish")
	}
}

func TestTestProgressPauseResume(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	if !mgr.StartTestProgress(3) {
		t.Fatal("expected start success")
	}
	mgr.PauseTestProgress()
	if p := mgr.GetTestProgress(); !p.Paused {
		t.Fatal("expected paused state")
	}

	done := make(chan bool, 1)
	go func() {
		done <- mgr.CheckTestControl()
	}()

	time.Sleep(50 * time.Millisecond)
	mgr.ResumeTestProgress()

	select {
	case stopped := <-done:
		if stopped {
			t.Fatal("CheckTestControl should return false while still running after resume")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CheckTestControl did not return after resume")
	}

	mgr.FinishTestProgress()
	if !mgr.CheckTestControl() {
		t.Fatal("expected CheckTestControl true after finish")
	}
}

func TestTestProgressTerminate(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})

	if !mgr.StartTestProgress(3) {
		t.Fatal("expected start success")
	}
	mgr.TerminateTestProgress()
	p := mgr.GetTestProgress()
	if !p.Terminated {
		t.Fatal("expected terminated flag")
	}
	if !mgr.CheckTestControl() {
		t.Fatal("expected CheckTestControl true when terminated")
	}
	mgr.UpdateTestProgress("nodeX", true)
	if p := mgr.GetTestProgress(); p.Done != 0 {
		t.Fatalf("expected Done=0 after terminate, got %d", p.Done)
	}
}

func TestCountByState(t *testing.T) {
	mgr := newMemMgr(nil, Hooks{})
	if total, enabled, disabled := mgr.CountByState(); total != 0 || enabled != 0 || disabled != 0 {
		t.Fatalf("empty pool CountByState=(%d,%d,%d), want (0,0,0)", total, enabled, disabled)
	}
	mgr.MergeNodes([]Node{
		{RawURI: "http://127.0.0.1:1001#n1", Name: "n1", Disabled: false},
		{RawURI: "http://127.0.0.1:1002#n2", Name: "n2", Disabled: true},
		{RawURI: "http://127.0.0.1:1003#n3", Name: "n3", Disabled: false},
	})
	if total, enabled, disabled := mgr.CountByState(); total != 3 || enabled != 2 || disabled != 1 {
		t.Fatalf("merged CountByState=(%d,%d,%d), want (3,2,1)", total, enabled, disabled)
	}
	mgr.BatchUpdateNodesDisabled([]string{"http://127.0.0.1:1001#n1"}, true)
	if total, enabled, disabled := mgr.CountByState(); total != 3 || enabled != 1 || disabled != 2 {
		t.Fatalf("after disable CountByState=(%d,%d,%d), want (3,1,2)", total, enabled, disabled)
	}
	mgr.BatchUpdateNodesDisabled([]string{"http://127.0.0.1:1002#n2"}, false)
	if total, enabled, disabled := mgr.CountByState(); total != 3 || enabled != 2 || disabled != 1 {
		t.Fatalf("after enable CountByState=(%d,%d,%d), want (3,2,1)", total, enabled, disabled)
	}
	mgr.DeleteNode("http://127.0.0.1:1001#n1")
	if total, enabled, disabled := mgr.CountByState(); total != 2 || enabled != 2 || disabled != 0 {
		t.Fatalf("after delete CountByState=(%d,%d,%d), want (2,2,0)", total, enabled, disabled)
	}
}
