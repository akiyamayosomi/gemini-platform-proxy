package stats

import (
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

// TestRecordAndSnapshot 验证 Record 更新实时计数器、Init 幂等、Close 后取节点返回空。
func TestRecordAndSnapshot(t *testing.T) {
	s, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	Init(s)
	Init(s) // 幂等

	Record(db.UsageRecord{Success: true, PromptTokens: 10, CandidatesTokens: 5, TotalTokens: 15})
	Record(db.UsageRecord{Success: false, TotalTokens: 0})

	snap := Snapshot()
	if snap["requests"] != int64(2) || snap["success"] != int64(1) || snap["errors"] != int64(1) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap["prompt_tokens"] != int64(10) || snap["total_tokens"] != int64(15) {
		t.Fatalf("unexpected token counters: %+v", snap)
	}

	RecordNode("req-1", "node-a", "uri-a")
	if name, uri := TakeNodeInfo("req-1"); name != "node-a" || uri != "uri-a" {
		t.Fatalf("TakeNodeInfo got (%q,%q), want (node-a,uri-a)", name, uri)
	}
	if name, _ := TakeNodeInfo("req-1"); name != "" {
		t.Fatalf("second TakeNodeInfo should be empty, got %q", name)
	}

	Close()
	// Close 后再取节点应返回空
	if name, _ := TakeNodeInfo("req-2"); name != "" {
		t.Fatalf("TakeNodeInfo after Close should be empty, got %q", name)
	}
}

// TestRecordNode_ActiveAndOrphan 验证在途请求与未调用 StartReq 时的节点信息存取。
func TestRecordNode_ActiveAndOrphan(t *testing.T) {
	s, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	Init(s)
	defer Close()

	StartReq("active-req", "gemini-pro", "u1", "k1", true)
	RecordNode("active-req", "node-active", "vless://active")
	if name, uri := TakeNodeInfo("active-req"); name != "node-active" || uri != "vless://active" {
		t.Fatalf("active TakeNodeInfo got (%q, %q)", name, uri)
	}
	if name, uri := TakeNodeInfo("active-req"); name != "" || uri != "" {
		t.Fatalf("second active TakeNodeInfo should be empty, got (%q, %q)", name, uri)
	}
	StopReq("active-req")

	// 未调用 StartReq 时通过 orphanNodes 暂存节点信息
	RecordNode("orphan-req", "node-y", "uri-y")
	if name, uri := TakeNodeInfo("orphan-req"); name != "node-y" || uri != "uri-y" {
		t.Fatalf("orphan TakeNodeInfo got (%q, %q)", name, uri)
	}
}

// TestActiveRequests 验证在途请求注册表的登记/更新/移除与快照。
func TestActiveRequests(t *testing.T) {
	s, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	Init(s)

	StartReq("req-1", "model-a", "alice", "alice", true)
	StartReq("req-2", "model-b", "", "bob", false)
	UpdateReq("req-2", func(a *ActiveRequest) {
		a.UseID = "bob-2"
		a.TotalTok = 42
		a.TTFBMs = 300
	})

	active := ActiveRequests()
	if len(active) != 2 {
		t.Fatalf("expected 2 active requests, got %d", len(active))
	}
	// 按开始时间倒序：req-2 后开始应排在前
	if active[0].ReqID != "req-2" {
		t.Fatalf("expected req-2 first (newest), got %+v", active[0])
	}
	if active[0].UseID != "bob-2" || active[0].TotalTok != 42 || active[0].TTFBMs != 300 {
		t.Fatalf("UpdateReq 未生效: %+v", active[0])
	}
	if active[1].Streaming != true || active[1].UseID != "alice" {
		t.Fatalf("StartReq 字段未生效: %+v", active[1])
	}

	StopReq("req-1")
	active = ActiveRequests()
	if len(active) != 1 || active[0].ReqID != "req-2" {
		t.Fatalf("StopReq 未移除: %+v", active)
	}

	Close()
}

// TestSetRetentionDays 验证保留天数可配置且默认 90。
func TestSetRetentionDays(t *testing.T) {
	s, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	Init(s)

	if RetentionDays() != 90 {
		t.Fatalf("default retention should be 90, got %d", RetentionDays())
	}
	SetRetentionDays(30)
	if RetentionDays() != 30 {
		t.Fatalf("SetRetentionDays(30) failed, got %d", RetentionDays())
	}
	SetRetentionDays(0)
	if RetentionDays() != 30 {
		t.Fatalf("SetRetentionDays(0) should be ignored, got %d", RetentionDays())
	}

	Close()
}

// TestInitCloseCycleRebindable 验证 Init 与 Close 可重复成对调用并重新绑定新仓储。
func TestInitCloseCycleRebindable(t *testing.T) {
	first, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = first.Close() }()

	Init(first)
	Record(db.UsageRecord{Success: true, TotalTokens: 1})
	Close()

	// 第二次 Init 应能重新绑定到新 store。
	second, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = second.Close() }()

	Init(second)
	Record(db.UsageRecord{Success: true, TotalTokens: 7})
	Close() // 必须真正停机，否则第二次 Init 的 flushLoop 会泄漏

	// Close 后应回到未启用态（否则后续 Init 不生效、flushLoop 泄漏）。
	if Enabled() {
		t.Error("Close 后 Enabled 应为 false")
	}

	// 第一条记录只应落在 first，第二条只应落在 second。
	n1, err := first.Aggregate(0, time.Now().Unix()+1)
	if err != nil {
		t.Fatalf("Aggregate(first): %v", err)
	}
	n2, err := second.Aggregate(0, time.Now().Unix()+1)
	if err != nil {
		t.Fatalf("Aggregate(second): %v", err)
	}
	if n1.TotalTokens != 1 || n1.Requests != 1 {
		t.Errorf("first store 应收 1 条, got requests=%d tokens=%d", n1.Requests, n1.TotalTokens)
	}
	if n2.TotalTokens != 7 || n2.Requests != 1 {
		t.Errorf("second store 应收 1 条, got requests=%d tokens=%d", n2.Requests, n2.TotalTokens)
	}
}

func TestTakeNodeInfoSurvivesNodeTTLExpiryForActiveRequest(t *testing.T) {
	s, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	Init(s)
	defer Close()

	StartReq("long-req", "gemini-pro", "user-1", "key-1", true)
	RecordNode("long-req", "node-long", "vless://long-exit")
	RecordNode("other-req", "node-other", "vless://other")

	// 在途请求始终保存在 activeReqs 上，不受其他请求写入影响。
	name, uri := TakeNodeInfo("long-req")
	if name != "node-long" || uri != "vless://long-exit" {
		t.Fatalf("TakeNodeInfo fallback got (%q, %q), want (node-long, vless://long-exit)", name, uri)
	}
	if name2, uri2 := TakeNodeInfo("long-req"); name2 != "" || uri2 != "" {
		t.Fatalf("second TakeNodeInfo should be empty, got (%q, %q)", name2, uri2)
	}

	Record(db.UsageRecord{
		ReqID:                 "long-req",
		UseID:                 "user-1",
		Model:                 "gemini-pro",
		Success:               true,
		StatusCode:            200,
		ContinuationTriggered: true,
		ContinuationSegments:  2,
	})
	StopReq("long-req")

	pub := PublicRequests()
	var found *ActiveRequest
	for i := range pub {
		if pub[i].ReqID == "long-req" {
			found = &pub[i]
			break
		}
	}
	if found == nil {
		t.Fatal("completed public request not retained")
	}
	if !found.ContinuationTriggered || found.ContinuationSegments != 2 {
		t.Fatalf("retained public completion lost continuation fields: %+v", *found)
	}
}

func TestRecordLocalInterceptAndRetentionPruneGatewayBlocks(t *testing.T) {
	Close()
	t.Cleanup(func() {
		SetRetentionEnabled(true)
		Close()
	})

	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := Init(store); err != nil {
		t.Fatal(err)
	}

	// 1. Record LocalIntercept=true 仅递增 Intercepted，不计入 Requests/Errors，公开保留文案为「请求非法」。
	StartReq("li-req", "gemini-4", "u1", "k1", false)
	Record(db.UsageRecord{
		TS:             time.Now().Unix(),
		ReqID:          "li-req",
		UseID:          "u1",
		Model:          "gemini-4",
		Success:        false,
		StatusCode:     400,
		LocalIntercept: true,
		TotalTokens:    123,
	})
	StopReq("li-req")
	if err := FlushNow(); err != nil {
		t.Fatalf("FlushNow: %v", err)
	}

	snap := Snapshot()
	if snap["requests"] != int64(0) || snap["errors"] != int64(0) || snap["intercepted"] != int64(1) || snap["total_tokens"] != int64(0) {
		t.Fatalf("realtime Snapshot polluted by LocalIntercept: %+v", snap)
	}
	runSnap := RunSnapshot()
	if runSnap.Requests != 0 || runSnap.Errors != 0 || runSnap.Intercepted != 1 {
		t.Fatalf("RunSnapshot polluted by LocalIntercept: %+v", runSnap)
	}
	var pubStatus string
	for _, a := range PublicRequests() {
		if a.ReqID == "li-req" {
			pubStatus = a.Status
		}
	}
	if pubStatus != "请求非法" {
		t.Fatalf("public retained status for LocalIntercept = %q, want 请求非法", pubStatus)
	}

	// 2. runRetentionPrune 同步按 http_log_retention_days 与 failure_diagnostic_retention_days 清理 gateway_block_events。
	now := time.Now().Unix()
	SetHTTPLogRetentionDays(10)
	SetFailureDiagnosticRetentionDays(2)
	ctx := t.Context()
	for _, ev := range []db.GatewayBlockEvent{
		{TS: now - 11*86400, LastTS: now - 11*86400, Category: db.GatewayBlockCatAuth, ErrorCode: "old_auth", StatusCode: 401, Path: "/express", ClientIP: "198.51.100.1"},
		{TS: now - 5*86400, LastTS: now - 5*86400, Category: db.GatewayBlockCatAuth, ErrorCode: "keep_auth", StatusCode: 401, Path: "/express", ClientIP: "198.51.100.2"},
		{TS: now - 3*86400, LastTS: now - 3*86400, Category: db.GatewayBlockCatNoise, ErrorCode: "old_noise", StatusCode: 404, Path: "/favicon.ico", ClientIP: "198.51.100.3"},
		{TS: now - 1*86400, LastTS: now - 1*86400, Category: db.GatewayBlockCatNoise, ErrorCode: "keep_noise", StatusCode: 404, Path: "/robots.txt", ClientIP: "198.51.100.4"},
	} {
		if err := store.UpsertGatewayBlockEvent(ctx, ev, 60); err != nil {
			t.Fatal(err)
		}
	}

	// retentionDisabled=true 时不清理。
	SetRetentionEnabled(false)
	runRetentionPrune(store, now)
	before, err := store.ListGatewayBlockEvents(ctx, db.GatewayBlockQuery{IncludeNoise: true})
	if err != nil || before.Total != 4 {
		t.Fatalf("retentionDisabled should skip pruning: total=%d err=%v", before.Total, err)
	}

	// 恢复后按各自保留天数精确清理。
	SetRetentionEnabled(true)
	runRetentionPrune(store, now)
	after, err := store.ListGatewayBlockEvents(ctx, db.GatewayBlockQuery{IncludeNoise: true})
	if err != nil || after.Total != 2 {
		t.Fatalf("expected 2 remaining gateway blocks after prune, got total=%d items=%+v err=%v", after.Total, after.Items, err)
	}
	if after.Counts[db.GatewayBlockCatAuth] != 1 || after.Counts[db.GatewayBlockCatNoise] != 1 {
		t.Fatalf("unexpected category counts after prune: %+v", after.Counts)
	}
}
