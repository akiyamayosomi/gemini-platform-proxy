package express

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
