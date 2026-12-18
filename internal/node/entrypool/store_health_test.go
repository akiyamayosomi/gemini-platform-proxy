package entrypool

import (
	"testing"
)

// TestLockedEntryNodeNotProtectedFromHealthAutoDisable 验证防删锁仅限制删除与批量手动禁用，健康自动禁用仍正常生效。
func TestLockedEntryNodeNotProtectedFromHealthAutoDisable(t *testing.T) {
	mgr := newMemEntryMgr()
	mgr.MergeNodes([]Node{{RawURI: "entry-lock", Name: "locked", Locked: true}}) //nolint:exhaustruct

	// 达到连败阈值时，防删锁节点同样执行健康自动禁用
	mgr.RecordTest("entry-lock", false, 0, "dial tcp: connection refused")

	n := mgr.LoadNodes()[0]
	if !n.Disabled {
		t.Fatal("防删锁节点达到连败阈值后应自动禁用")
	}
	if !n.Locked {
		t.Fatal("自动禁用不应清掉防删锁本身")
	}

	// 恢复通道保持开放：手动启用不受防删限制。
	mgr.BatchUpdateNodesDisabled([]string{"entry-lock"}, false)
	if n := mgr.LoadNodes()[0]; n.Disabled {
		t.Fatal("手动启用后应回到可用")
	}
}

// TestEntryAutoDisableThresholdAndRecovery 连败门槛内不禁用、达门槛禁用、
// 成功测速自动恢复健康触发的禁用（人工禁用不受影响）。注入阈值 3 覆盖
// "门槛内降级 / 达门槛禁用"两条分支。
func TestEntryAutoDisableThresholdAndRecovery(t *testing.T) {
	mgr := NewEntryManager(nil, nil, EntryHooks{}, func() int { return 3 })
	mgr.MergeNodes([]Node{{RawURI: "entry-1", Name: "e1"}}) //nolint:exhaustruct

	// 门槛内：不禁用（进入冷却降级）
	for i := 0; i < 2; i++ {
		mgr.RecordTest("entry-1", false, 0, "dial tcp timeout")
	}
	if n := mgr.LoadNodes()[0]; n.Disabled {
		t.Fatalf("单次/少量网络类失败不应立即禁用")
	}

	// 达门槛：禁用并标记健康触发
	mgr.RecordTest("entry-1", false, 0, "dial tcp timeout")
	if n := mgr.LoadNodes()[0]; !n.Disabled {
		t.Fatalf("连续 3 次网络类失败应禁用")
	}

	// 成功测速：自动解除健康触发的禁用
	mgr.RecordTest("entry-1", true, 100, "")
	if n := mgr.LoadNodes()[0]; n.Disabled {
		t.Fatalf("健康触发的禁用应在成功测速后自动解除")
	}

	// 人工禁用：成功测速不得自动放开
	for i := 0; i < 3; i++ {
		mgr.RecordTest("entry-1", false, 0, "dial tcp timeout")
	}
	mgr.BatchUpdateNodesDisabled([]string{"entry-1"}, true)
	mgr.RecordTest("entry-1", true, 100, "")
	if n := mgr.LoadNodes()[0]; !n.Disabled {
		t.Fatalf("人工禁用的节点不得被成功测速自动放开")
	}
}

// TestEntryAutoDisableDefaultOneFailure 默认（未注入阈值函数）一次网络类失败即禁用。
func TestEntryAutoDisableDefaultOneFailure(t *testing.T) {
	mgr := newMemEntryMgr()
	mgr.MergeNodes([]Node{{RawURI: "entry-2", Name: "e2"}}) //nolint:exhaustruct

	mgr.RecordTest("entry-2", false, 0, "dial tcp: connection refused")
	if n := mgr.LoadNodes()[0]; !n.Disabled {
		t.Fatal("默认阈值 1：一次网络类失败即应禁用")
	}
}
