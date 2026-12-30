package express

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func dispatchFixture(file string, uris ...string) *PublicPool {
	return NewPublicPool(Options{Nodes: func() []Node {
		nodes := make([]Node, 0, len(uris))
		for _, uri := range uris {
			nodes = append(nodes, Node{URI: uri})
		}
		return nodes
	}}, file)
}

func TestPublicDispatchExplorationCountsOnlyCompletedLeases(t *testing.T) {
	now := time.Now()
	pool := dispatchFixture("", "zero", "low", "high", "higher")
	pool.SeedExitSuccesses(map[string][]int64{"low": {now.Unix()}})
	for i := 0; i < 12; i++ {
		pool.RecordExitSuccess("high", now.Unix())
		pool.RecordExitSuccess("higher", now.Unix())
	}
	pool.dispatch.completions = 4
	node, _ := pool.dispatchLocked(now)
	if node.URI != "high" || pool.dispatch.completions != 4 {
		t.Fatalf("normal selection = %v, completions = %d", node, pool.dispatch.completions)
	}
	pool.releaseDispatchLocked(node.URI, false, false, now)
	node, _ = pool.dispatchLocked(now)
	if node.URI != "higher" {
		t.Fatalf("top tiers should rotate equally, selected %v", node)
	}
	pool.releaseDispatchLocked(node.URI, false, false, now)
	pool.RecordExitSuccess("higher", now.Unix())
	node, _ = pool.dispatchLocked(now)
	if node.URI != "zero" {
		t.Fatalf("fifth completion should unlock an exploration, selected %v", node)
	}
	if len(pool.successes["higher"]) != 13 {
		t.Fatal("top tier must retain all successes")
	}
}

func TestPublicDispatchUsesLowestAvailableTierForExploration(t *testing.T) {
	now := time.Now()
	pool := dispatchFixture("", "low-a", "low-b", "mid")
	pool.SeedExitSuccesses(map[string][]int64{
		"low-a": {now.Unix()}, "low-b": {now.Unix()},
		"mid": {now.Unix(), now.Unix(), now.Unix()},
	})
	seen := make(map[string]bool)
	for i := 0; i < 100; i++ {
		pool.dispatch.completions += 5
		node, _ := pool.dispatchLocked(now)
		seen[node.URI] = true
		pool.releaseDispatchLocked(node.URI, false, false, now)
	}
	if len(seen) != 2 || !seen["low-a"] || !seen["low-b"] {
		t.Fatalf("exploration should randomly cover the lowest available tier: %v", seen)
	}
}

func TestPublicDispatchBorrowDoesNotRefreshCooldown(t *testing.T) {
	now := time.Now()
	defaultCooldown := time.Duration(config.DefaultExpressExitCooldownSeconds) * time.Second
	file := filepath.Join(t.TempDir(), "routes.json")
	pool := dispatchFixture(file, "a")
	node, borrowed := pool.dispatchLocked(now)
	if node.URI != "a" || borrowed {
		t.Fatalf("initial assignment: %v, borrowed %t", node, borrowed)
	}
	pool.releaseDispatchLocked(node.URI, true, borrowed, now)
	pool.FlushDispatch()
	pool = dispatchFixture(file, "a")
	t.Cleanup(pool.FlushDispatch)
	node, borrowed = pool.dispatchLocked(now.Add(time.Second))
	if node.URI != "a" || !borrowed {
		t.Fatalf("fallback did not borrow an available cooling node: %v, borrowed %t", node, borrowed)
	}
	if extra, _ := pool.dispatchLocked(now.Add(2 * time.Second)); extra.URI != "" {
		t.Fatalf("fallback shared an occupied node: %v", extra)
	}
	pool.releaseDispatchLocked(node.URI, true, borrowed, now.Add(defaultCooldown/2))
	if until := pool.dispatch.cooldowns["a"]; until != now.Add(defaultCooldown).UnixNano() {
		t.Fatalf("existing cooldown changed: %s", time.Unix(0, until))
	}
	node, borrowed = pool.dispatchLocked(now.Add(defaultCooldown))
	if node.URI != "a" || borrowed {
		t.Fatalf("node did not return to the regular queue: %v, borrowed %t", node, borrowed)
	}
}

func TestPublicDispatchConfigurableExitCooldown(t *testing.T) {
	now := time.Now()
	current := config.DefaultExpressSettings()
	pool := NewPublicPool(Options{
		Settings: func() config.ExpressSettings { return current },
		Nodes:    func() []Node { return []Node{{URI: "n1"}} },
	}, "")
	defer pool.Close()

	// 1. 默认 60s 冷却
	n, borrowed := pool.dispatchLocked(now)
	if n.URI != "n1" || borrowed {
		t.Fatalf("step1 dispatch: %+v borrowed=%t", n, borrowed)
	}
	pool.releaseDispatchLocked("n1", true, false, now)
	if got := pool.dispatch.cooldowns["n1"]; got != now.Add(60*time.Second).UnixNano() {
		t.Fatalf("default 60s cooldown mismatch: got %d want %d", got, now.Add(60*time.Second).UnixNano())
	}

	// 2. 热更新为 45s
	t1 := now.Add(61 * time.Second)
	current.ExitCooldownSeconds = config.IntPtr(45)
	n, borrowed = pool.dispatchLocked(t1)
	if n.URI != "n1" || borrowed {
		t.Fatalf("step2 dispatch after 60s expiry: %+v borrowed=%t", n, borrowed)
	}
	pool.releaseDispatchLocked("n1", true, false, t1)
	if got := pool.dispatch.cooldowns["n1"]; got != t1.Add(45*time.Second).UnixNano() {
		t.Fatalf("hot-updated 45s cooldown mismatch: got %d want %d", got, t1.Add(45*time.Second).UnixNano())
	}

	// 3. 热更新为 0s（不冷却，释放后立即可从 ready 堆非借用取出）
	t2 := t1.Add(46 * time.Second)
	current.ExitCooldownSeconds = config.IntPtr(0)
	n, borrowed = pool.dispatchLocked(t2)
	if n.URI != "n1" || borrowed {
		t.Fatalf("step3 dispatch: %+v borrowed=%t", n, borrowed)
	}
	pool.releaseDispatchLocked("n1", true, false, t2)
	if _, cooling := pool.dispatch.cooldowns["n1"]; cooling {
		t.Fatal("cooldown=0 should not put exit into cooldowns map")
	}
	n, borrowed = pool.dispatchLocked(t2.Add(time.Millisecond))
	if n.URI != "n1" || borrowed {
		t.Fatalf("cooldown=0 should return exit directly to ready queue without borrowing: %+v borrowed=%t", n, borrowed)
	}
}

func TestPublicDispatchWaitsForExclusiveLeaseAndCanCancel(t *testing.T) {
	pool := dispatchFixture("", "a")
	first := pool.NewRequestRoute("first", "user")
	second := pool.NewRequestRoute("second", "user")
	defer second.Close()
	firstNode, _ := first.current()
	first.observe(firstNode)
	if node, _, wait := second.poll(); node.URI != "" || wait == nil {
		t.Fatalf("second request did not wait for an occupied node: %v", node)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, _, err := second.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting did not stop at timeout: %v", err)
	}
	first.Close()
	if node, _, err := second.acquire(context.Background()); err != nil || node.URI != "a" || !second.borrowed {
		t.Fatalf("available cooling node was not borrowed: %v, %v", node, err)
	}
}

func TestPublicDispatchExpiryAndHistoryMerge(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	file := filepath.Join(t.TempDir(), "routes.json")
	pool := dispatchFixture(file, "a", "b")
	sameSecond := now.Add(-ExitSuccessWindow + time.Minute).Unix()
	pool.RecordExitSuccess("a", sameSecond)
	pool.RecordExitSuccess("a", sameSecond)
	pool.FlushDispatch()
	pool = dispatchFixture(file, "a", "b")
	t.Cleanup(pool.FlushDispatch)
	pool.SeedExitSuccesses(map[string][]int64{"a": {now.Unix(), sameSecond}})
	if got := len(pool.successes["a"]); got != 3 {
		t.Fatalf("history merge counted %d successes, want 3", got)
	}
	node, _ := pool.dispatchLocked(now)
	if node.URI != "a" || pool.dispatch.exits["a"].rank != 2 {
		t.Fatalf("wrong initial rank or choice: %v", node)
	}
	pool.releaseDispatchLocked(node.URI, false, false, now)
	pool.advanceDispatchLocked(now.Add(time.Minute + time.Second))
	if pool.dispatch.exits["a"].rank != 1 || len(pool.successes["a"]) != 1 {
		t.Fatal("successes did not expire and update the rank")
	}
}

func BenchmarkPublicDispatch20K(b *testing.B) {
	uris := make([]string, 20000)
	history := make(map[string][]int64)
	now := time.Now()
	for i := range uris {
		uris[i] = fmt.Sprintf("node-%05d", i)
		if i%5 == 0 {
			history[uris[i]] = []int64{now.Unix(), now.Unix(), now.Unix()}
		}
	}
	pool := dispatchFixture("", uris...)
	pool.SeedExitSuccesses(history)
	pool.refreshDispatchLocked(now)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		node, borrowed := pool.dispatchLocked(now)
		pool.releaseDispatchLocked(node.URI, true, borrowed, now)
		pool.completeExitLocked()
	}
}

func TestPublicDispatchMigratesOldExplorationCadence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "routes.json")
	if err := os.WriteFile(file, []byte(`{"bindings":{},"completions":101,"explored":10}`), 0600); err != nil {
		t.Fatal(err)
	}
	pool := dispatchFixture(file, "a")
	if pool.dispatch.explored != 20 {
		t.Fatal("old cadence created a backlog of exploration slots")
	}
	pool.dispatch.completions = 105
	pool.dispatchLocked(time.Now())
	if pool.dispatch.explored != 21 {
		t.Fatal("fifth completion did not trigger exploration")
	}
	pool.FlushDispatch()
	reloaded := dispatchFixture(file, "a")
	if reloaded.dispatch.explored != 21 {
		t.Fatal("new cadence did not survive restart")
	}
}

func TestPublicDispatchHotUpdateExplorationIntervalDisableAndRebase(t *testing.T) {
	now := time.Now()
	settings := config.DefaultExpressSettings()
	file := filepath.Join(t.TempDir(), "routes.json")
	pool := NewPublicPool(Options{
		Settings: func() config.ExpressSettings { return settings },
		Nodes:    func() []Node { return []Node{{URI: "zero"}, {URI: "high"}} },
	}, file)
	defer pool.Close()

	for i := 0; i < 12; i++ {
		pool.RecordExitSuccess("high", now.Unix())
	}
	pool.dispatch.completions = 100
	pool.dispatch.explored = 20

	// 1. 热更新为 0：禁用主动探索，即使 completions 增加也不再挑低分节点。
	settings.ExitExplorationInterval = config.IntPtr(0)
	pool.dispatch.completions = 150
	for i := 0; i < 5; i++ {
		n, _ := pool.dispatchLocked(now)
		if n.URI != "high" {
			t.Fatalf("exploration=0 must not pick low-rank node, got %s", n.URI)
		}
		pool.releaseDispatchLocked(n.URI, false, false, now)
	}

	// 2. 热更新从 0 改为 2：锁内立刻重基 explored = 150 / 2 = 75，绝不触发探索风暴。
	settings.ExitExplorationInterval = config.IntPtr(2)
	n, _ := pool.dispatchLocked(now)
	if n.URI != "high" || pool.dispatch.explored != 75 {
		t.Fatalf("rebasing 0->2 caused storm or wrong explored: node=%s explored=%d", n.URI, pool.dispatch.explored)
	}
	pool.releaseDispatchLocked(n.URI, false, false, now)
	// completions 涨到 152 后正好触发 1 次探索。
	pool.dispatch.completions = 152
	n, _ = pool.dispatchLocked(now)
	if n.URI != "zero" || pool.dispatch.explored != 76 {
		t.Fatalf("expected single exploration at completions=152: node=%s explored=%d", n.URI, pool.dispatch.explored)
	}
	pool.releaseDispatchLocked(n.URI, false, false, now)

	// 3. 热更新从 2 调大为 10：锁内立刻重基 explored = 152 / 10 = 15，绝不探索假死。
	settings.ExitExplorationInterval = config.IntPtr(10)
	n, _ = pool.dispatchLocked(now)
	if n.URI != "high" || pool.dispatch.explored != 15 {
		t.Fatalf("rebasing 2->10 failed: node=%s explored=%d", n.URI, pool.dispatch.explored)
	}
	pool.releaseDispatchLocked(n.URI, false, false, now)
	pool.dispatch.completions = 160
	n, _ = pool.dispatchLocked(now)
	if n.URI != "zero" || pool.dispatch.explored != 16 {
		t.Fatalf("exploration stalled after 2->10 rebase: node=%s explored=%d", n.URI, pool.dispatch.explored)
	}
	pool.releaseDispatchLocked(n.URI, false, false, now)

	// 4. FlushDispatch 与 ReloadPersistedState 使用当前探索间隔（10）。
	pool.FlushDispatch()
	saved, _, ok, err := readPersistedState(file)
	if err != nil || !ok || saved.ExplorationInterval != 10 {
		t.Fatalf("FlushDispatch did not persist current exploration interval=10: saved=%+v ok=%v err=%v", saved, ok, err)
	}
	peer := NewPublicPool(Options{
		Settings: func() config.ExpressSettings { return settings },
		Nodes:    func() []Node { return []Node{{URI: "zero"}, {URI: "high"}} },
	}, file)
	defer peer.Close()
	if err := peer.ReloadPersistedState(); err != nil {
		t.Fatalf("ReloadPersistedState: %v", err)
	}
	if peer.dispatch.explored != 16 {
		t.Fatalf("ReloadPersistedState explored=%d, want 16", peer.dispatch.explored)
	}
}

func TestPublicDispatchHotUpdateWindowAndRankThresholds(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	settings := config.DefaultExpressSettings()
	file := filepath.Join(t.TempDir(), "window_routes.json")
	pool := NewPublicPool(Options{
		Settings: func() config.ExpressSettings { return settings },
		Nodes:    func() []Node { return []Node{{URI: "a"}, {URI: "b"}} },
	}, file)
	defer pool.Close()

	// a 有 5 次近期成功（10 分钟前）与 5 次较老成功（30 小时前）-> 默认 168h 窗口下共 10 次 (rank 3)。
	// b 有 4 次近期成功（10 分钟前）-> 默认 168h 窗口下共 4 次 (rank 2)。
	for i := 0; i < 5; i++ {
		pool.RecordExitSuccess("a", now.Add(-10*time.Minute).Unix())
		pool.RecordExitSuccess("a", now.Add(-30*time.Hour).Unix())
	}
	for i := 0; i < 4; i++ {
		pool.RecordExitSuccess("b", now.Add(-10*time.Minute).Unix())
	}
	pool.dispatch.completions = 0
	pool.dispatch.explored = 0

	n, _ := pool.dispatchLocked(now)
	if n.URI != "a" || pool.dispatch.exits["a"].rank != 3 || pool.dispatch.exits["b"].rank != 2 {
		t.Fatalf("initial ranks wrong: node=%s rankA=%d rankB=%d", n.URI, pool.dispatch.exits["a"].rank, pool.dispatch.exits["b"].rank)
	}
	pool.releaseDispatchLocked(n.URI, false, false, now)

	// 1. 热更新晋升门槛：rank2=5, rank3=20 -> a 降到 rank 2，b 降到 rank 1。
	settings.ExitRank2Threshold = config.IntPtr(5)
	settings.ExitRank3Threshold = config.IntPtr(20)
	pool.applyDispatchPolicyLocked(now)
	if pool.dispatch.exits["a"].rank != 2 || pool.dispatch.exits["b"].rank != 1 {
		t.Fatalf("rank thresholds hot update did not reorder ranks: rankA=%d rankB=%d", pool.dispatch.exits["a"].rank, pool.dispatch.exits["b"].rank)
	}
	if len(pool.dispatch.ready[3]) != 0 || len(pool.dispatch.ready[2]) != 1 || len(pool.dispatch.ready[1]) != 1 {
		t.Fatalf("ready heaps not rebalanced: r3=%d r2=%d r1=%d", len(pool.dispatch.ready[3]), len(pool.dispatch.ready[2]), len(pool.dispatch.ready[1]))
	}

	// 2. 热缩小窗口为 24 小时且 rank2=5, rank3=6：a 裁掉 30 小时前记录后剩 5 次 (rank 2)，b 仍 4 次 (rank 1)。
	settings.ExitSuccessWindowHours = config.IntPtr(24)
	settings.ExitRank3Threshold = config.IntPtr(6)
	pool.applyDispatchPolicyLocked(now)
	if len(pool.successes["a"]) != 5 || pool.dispatch.exits["a"].rank != 2 {
		t.Fatalf("window shrink did not prune and re-rank a: len=%d rank=%d", len(pool.successes["a"]), pool.dispatch.exits["a"].rank)
	}
	// FlushDispatch 按当前 24h 窗口持久化成功记录。
	pool.FlushDispatch()
	saved, _, ok, err := readPersistedState(file)
	if err != nil || !ok || len(saved.Successes["a"]) != 5 {
		t.Fatalf("FlushDispatch did not apply configured window: ok=%v err=%v len=%d", ok, err, len(saved.Successes["a"]))
	}
}

func TestPublicDispatchDisallowBorrowCoolingWaitsUntilExpiryOrHotToggle(t *testing.T) {
	var settingsMu sync.Mutex
	settings := config.DefaultExpressSettings()
	settings.ExitCooldownSeconds = config.IntPtr(1)
	settings.ExitAllowBorrowCooling = config.BoolPtr(false)

	pool := NewPublicPool(Options{
		Settings: func() config.ExpressSettings {
			settingsMu.Lock()
			defer settingsMu.Unlock()
			return settings
		},
		Nodes: func() []Node { return []Node{{URI: "only"}} },
	}, "")
	defer pool.Close()

	// 1. 释放节点进入短暂冷却（120ms），确认不会借用冷却节点，而是通过定时器在冷却到期时唤醒拿到非借用节点。
	r1 := pool.NewRequestRoute("r1", "u1")
	n1, _, err := r1.acquire(context.Background())
	if err != nil || n1.URI != "only" {
		t.Fatalf("r1 acquire: %+v err=%v", n1, err)
	}
	r1.observe(n1)
	r1.Close()

	// 手动把冷却到期缩短为 120ms 以加速单元测试同时精准验证非 exitRefresh(5s) 唤醒。
	pool.mu.Lock()
	e := pool.dispatch.exits["only"]
	pool.removeExitSlotLocked(e)
	pool.dispatch.cooldowns["only"] = time.Now().Add(120 * time.Millisecond).UnixNano()
	pool.addExitSlotLocked(e)
	pool.mu.Unlock()

	r2 := pool.NewRequestRoute("r2", "u2")
	defer r2.Close()
	if node, _, wait := r2.poll(); node.URI != "" || wait == nil {
		t.Fatalf("allow_borrow_cooling=false should wait instead of borrowing: node=%+v wait=%v", node, wait)
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n2, _, err := r2.acquire(ctx)
	elapsed := time.Since(start)
	if err != nil || n2.URI != "only" || r2.borrowed {
		t.Fatalf("r2 should acquire non-borrowed node after cooldown expiry: node=%+v borrowed=%v err=%v", n2, r2.borrowed, err)
	}
	if elapsed >= 2*time.Second || elapsed < 80*time.Millisecond {
		t.Fatalf("unexpected wait duration for 120ms cooldown: %v", elapsed)
	}

	// 2. 冷却较长（30s）且等待期间热切换 allow_borrow_cooling=true，applyDispatchPolicyLocked 应立即唤醒等待者。
	r2.observe(n2)
	r2.Close()
	pool.mu.Lock()
	e = pool.dispatch.exits["only"]
	pool.removeExitSlotLocked(e)
	pool.dispatch.cooldowns["only"] = time.Now().Add(30 * time.Second).UnixNano()
	pool.addExitSlotLocked(e)
	pool.mu.Unlock()

	r3 := pool.NewRequestRoute("r3", "u3")
	defer r3.Close()
	type acqRes struct {
		node     Node
		borrowed bool
		err      error
	}
	done := make(chan acqRes, 1)
	go func() {
		ctx3, cancel3 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel3()
		node, _, err := r3.acquire(ctx3)
		done <- acqRes{node: node, borrowed: r3.borrowed, err: err}
	}()

	time.Sleep(40 * time.Millisecond)
	settingsMu.Lock()
	settings.ExitAllowBorrowCooling = config.BoolPtr(true)
	settingsMu.Unlock()
	pool.mu.Lock()
	pool.applyDispatchPolicyLocked(time.Now())
	pool.mu.Unlock()

	res := <-done
	if res.err != nil || res.node.URI != "only" || !res.borrowed {
		t.Fatalf("hot-enabling allow_borrow_cooling should wake waiter and borrow node: %+v", res)
	}
}
