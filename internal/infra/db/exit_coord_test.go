package db

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOpenSetsBusyTimeoutAndCreatesCoordTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coord.db")
	database, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	var journalMode string
	if err := database.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var busyTimeout int
	if err := database.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout != 10000 {
		t.Fatalf("busy_timeout = %d, want 10000", busyTimeout)
	}

	for _, table := range []string{"exit_leases", "exit_cooldowns"} {
		var name string
		if err := database.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil || name != table {
			t.Fatalf("table %s missing: name=%q err=%v", table, name, err)
		}
	}
}

func TestExitCoordStore_LeaseExclusivityRenewAndExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.db")
	dbA, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbA: %v", err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbB: %v", err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := NewExitCoordStore(dbA)
	storeB := NewExitCoordStore(dbB)

	const (
		uri   = "vless://exit-1"
		nowMs = int64(100_000)
		ttlMs = int64(60_000)
	)

	// Blue 成功抢占
	ok, err := storeA.TryAcquireLease(uri, "blue", "lease-1", nowMs, ttlMs)
	if err != nil || !ok {
		t.Fatalf("blue initial acquire = (%v, %v), want (true, nil)", ok, err)
	}

	// Green 抢占同一节点必须失败
	ok, err = storeB.TryAcquireLease(uri, "green", "lease-2", nowMs+1000, ttlMs)
	if err != nil || ok {
		t.Fatalf("green conflicting acquire = (%v, %v), want (false, nil)", ok, err)
	}

	// 同 owner 不同 leaseID 也必须互斥
	ok, err = storeA.TryAcquireLease(uri, "blue", "lease-other", nowMs+1000, ttlMs)
	if err != nil || ok {
		t.Fatalf("same owner different leaseID = (%v, %v), want (false, nil)", ok, err)
	}

	// 同 owner 同 leaseID 允许重入续期
	ok, err = storeA.TryAcquireLease(uri, "blue", "lease-1", nowMs+5000, ttlMs)
	if err != nil || !ok {
		t.Fatalf("same owner same leaseID reacquire = (%v, %v), want (true, nil)", ok, err)
	}

	// ActiveOccupiedURIs 过滤 excludeOwner
	occupiedForGreen, err := storeB.ActiveOccupiedURIs("green", nowMs+10_000)
	if err != nil {
		t.Fatalf("ActiveOccupiedURIs(green): %v", err)
	}
	if !occupiedForGreen[uri] || len(occupiedForGreen) != 1 {
		t.Fatalf("occupiedForGreen = %+v, want {%s: true}", occupiedForGreen, uri)
	}
	occupiedForBlue, err := storeA.ActiveOccupiedURIs("blue", nowMs+10_000)
	if err != nil {
		t.Fatalf("ActiveOccupiedURIs(blue): %v", err)
	}
	if len(occupiedForBlue) != 0 {
		t.Fatalf("occupiedForBlue = %+v, want empty", occupiedForBlue)
	}

	// 续期未过期租约（从 165_000 延长到 180_000）
	if err := storeA.RenewOwnerLeases("blue", nowMs+20_000, ttlMs); err != nil {
		t.Fatalf("RenewOwnerLeases: %v", err)
	}
	// 原过期点 165_000 时由于已续期到 180_000，Green 依然不能抢占
	ok, err = storeB.TryAcquireLease(uri, "green", "lease-3", nowMs+65_000, ttlMs)
	if err != nil || ok {
		t.Fatalf("green acquire before renewed expiry = (%v, %v), want (false, nil)", ok, err)
	}

	// 到达精确过期点 180_000 时（expires_at_ms > nowMs 不成立），RenewOwnerLeases 不应复活过期租约
	if err := storeA.RenewOwnerLeases("blue", nowMs+80_000, ttlMs); err != nil {
		t.Fatalf("RenewOwnerLeases after expiry: %v", err)
	}
	// Green 自动回收过期租约并抢占成功
	ok, err = storeB.TryAcquireLease(uri, "green", "lease-3", nowMs+80_000, ttlMs)
	if err != nil || !ok {
		t.Fatalf("green acquire after expiry = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestExitCoordStore_ConcurrentTwoConnContention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contention.db")
	dbA, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbA: %v", err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbB: %v", err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := NewExitCoordStore(dbA)
	storeB := NewExitCoordStore(dbB)

	const (
		rounds          = 25
		workersPerOwner = 6
		ttlMs           = int64(30_000)
	)

	for round := 0; round < rounds; round++ {
		uri := fmt.Sprintf("vless://hot-node-%d", round)
		nowMs := int64(1_000_000 + round*1000)
		start := make(chan struct{})
		var wins atomic.Int64
		var errs atomic.Int64
		var wg sync.WaitGroup

		launch := func(store *ExitCoordStore, owner string) {
			for w := 0; w < workersPerOwner; w++ {
				wg.Add(1)
				leaseID := fmt.Sprintf("%s-r%d-w%d", owner, round, w)
				go func() {
					defer wg.Done()
					<-start
					ok, err := store.TryAcquireLease(uri, owner, leaseID, nowMs, ttlMs)
					if err != nil {
						errs.Add(1)
						t.Errorf("round %d owner %s TryAcquireLease err: %v", round, owner, err)
						return
					}
					if ok {
						wins.Add(1)
					}
				}()
			}
		}

		launch(storeA, "blue")
		launch(storeB, "green")
		close(start)
		wg.Wait()

		if errs.Load() != 0 {
			t.Fatalf("round %d had %d unexpected errors", round, errs.Load())
		}
		if wins.Load() != 1 {
			t.Fatalf("round %d winners = %d, want strictly 1", round, wins.Load())
		}
	}
}

func TestExitCoordStore_ReleaseCooldownMaxAndOwnerCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cooldown.db")
	dbA, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbA: %v", err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbB: %v", err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := NewExitCoordStore(dbA)
	storeB := NewExitCoordStore(dbB)

	const (
		uri1  = "vless://exit-a"
		uri2  = "vless://exit-b"
		uri3  = "vless://exit-c"
		nowMs = int64(500_000)
		ttlMs = int64(60_000)
	)

	if ok, err := storeA.TryAcquireLease(uri1, "blue", "l1", nowMs, ttlMs); err != nil || !ok {
		t.Fatalf("acquire uri1: (%v, %v)", ok, err)
	}
	if ok, err := storeA.TryAcquireLease(uri2, "blue", "l2", nowMs, ttlMs); err != nil || !ok {
		t.Fatalf("acquire uri2: (%v, %v)", ok, err)
	}
	if ok, err := storeB.TryAcquireLease(uri3, "green", "l3", nowMs, ttlMs); err != nil || !ok {
		t.Fatalf("acquire uri3: (%v, %v)", ok, err)
	}

	// 错误的 leaseID 不应误删他人租约
	if err := storeB.ReleaseLease(uri1, "blue", "wrong-lease", 0); err != nil {
		t.Fatalf("ReleaseLease wrong leaseID: %v", err)
	}
	if ok, err := storeB.TryAcquireLease(uri1, "green", "g1", nowMs+1000, ttlMs); err != nil || ok {
		t.Fatalf("uri1 should still be held by blue, got (%v, %v)", ok, err)
	}

	// 正确释放 uri1 并写入冷却 2000ns
	if err := storeA.ReleaseLease(uri1, "blue", "l1", 2000); err != nil {
		t.Fatalf("ReleaseLease uri1: %v", err)
	}
	// 租约释放后 Green 可立即抢占
	if ok, err := storeB.TryAcquireLease(uri1, "green", "g1", nowMs+2000, ttlMs); err != nil || !ok {
		t.Fatalf("green acquire after release = (%v, %v), want (true, nil)", ok, err)
	}

	// 写入更短冷却 1500ns 不得缩短已有 2000ns；再写入 3500ns 应延长为 3500ns
	if err := storeB.ReleaseLease(uri1, "green", "g1", 1500); err != nil {
		t.Fatalf("ReleaseLease shorter cooldown: %v", err)
	}
	cds, err := storeA.LoadActiveCooldowns(1000)
	if err != nil {
		t.Fatalf("LoadActiveCooldowns(1000): %v", err)
	}
	if cds[uri1] != 2000 {
		t.Fatalf("cooldown shortened: got %d, want 2000", cds[uri1])
	}

	if err := storeB.ReleaseLease(uri1, "green", "g1", 3500); err != nil {
		t.Fatalf("ReleaseLease longer cooldown: %v", err)
	}
	// 同时再写入一条已过期的冷却（500ns）
	if err := storeA.ReleaseLease("vless://expired", "blue", "none", 500); err != nil {
		t.Fatalf("ReleaseLease expired cooldown: %v", err)
	}

	cds, err = storeB.LoadActiveCooldowns(1000)
	if err != nil {
		t.Fatalf("LoadActiveCooldowns(1000) second: %v", err)
	}
	if len(cds) != 1 || cds[uri1] != 3500 {
		t.Fatalf("active cooldowns = %+v, want {%s: 3500}", cds, uri1)
	}
	// 验证过期冷却已被惰性清理出表
	var totalRows int
	if err := dbA.QueryRow("SELECT COUNT(*) FROM exit_cooldowns").Scan(&totalRows); err != nil {
		t.Fatalf("count exit_cooldowns: %v", err)
	}
	if totalRows != 1 {
		t.Fatalf("expired cooldown not pruned, remaining rows = %d, want 1", totalRows)
	}

	// ReleaseOwnerLeases 仅清理 blue 的租约，不影响 green 的 uri3
	if err := storeA.ReleaseOwnerLeases("blue"); err != nil {
		t.Fatalf("ReleaseOwnerLeases(blue): %v", err)
	}
	occupied, err := storeA.ActiveOccupiedURIs("", nowMs+5000)
	if err != nil {
		t.Fatalf("ActiveOccupiedURIs: %v", err)
	}
	if len(occupied) != 1 || !occupied[uri3] {
		t.Fatalf("occupied after ReleaseOwnerLeases(blue) = %+v, want only %s", occupied, uri3)
	}
}

func TestUsageStore_UpdateRunSummaryTx_ConcurrentTwoConns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run_summary_tx.db")
	dbA, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbA: %v", err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := Open(path)
	if err != nil {
		t.Fatalf("Open dbB: %v", err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := NewUsageStore(dbA)
	storeB := NewUsageStore(dbB)

	type counterPayload struct {
		Count int `json:"count"`
	}

	const perConn = 25
	var wg sync.WaitGroup
	runWorker := func(store *UsageStore) {
		defer wg.Done()
		for i := 0; i < perConn; i++ {
			err := store.UpdateRunSummaryTx(func(current []byte) ([]byte, bool, error) {
				var p counterPayload
				if len(current) > 0 {
					if err := json.Unmarshal(current, &p); err != nil {
						return nil, false, err
					}
				}
				p.Count++
				next, err := json.Marshal(p)
				return next, true, err
			})
			if err != nil {
				t.Errorf("UpdateRunSummaryTx: %v", err)
			}
		}
	}

	wg.Add(2)
	go runWorker(storeA)
	go runWorker(storeB)
	wg.Wait()

	// write=false 不应覆盖已有数据
	if err := storeA.UpdateRunSummaryTx(func(current []byte) ([]byte, bool, error) {
		return []byte(`{"count":9999}`), false, nil
	}); err != nil {
		t.Fatalf("no-op UpdateRunSummaryTx: %v", err)
	}

	raw, err := storeB.LoadRunSummary()
	if err != nil {
		t.Fatalf("LoadRunSummary: %v", err)
	}
	var got counterPayload
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.Count != perConn*2 {
		t.Fatalf("final count = %d, want %d", got.Count, perConn*2)
	}
}
