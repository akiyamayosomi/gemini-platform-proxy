package express

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func openSharedSQLiteCoords(t *testing.T) (*db.ExitCoordStore, *db.ExitCoordStore) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "coord.db")
	dbA, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open dbA: %v", err)
	}
	t.Cleanup(func() { _ = dbA.Close() })
	dbB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open dbB: %v", err)
	}
	t.Cleanup(func() { _ = dbB.Close() })
	return db.NewExitCoordStore(dbA), db.NewExitCoordStore(dbB)
}

func makeNodesFn(uris ...string) func() []Node {
	return func() []Node {
		nodes := make([]Node, 0, len(uris))
		for _, uri := range uris {
			nodes = append(nodes, Node{URI: uri, Name: "N-" + uri})
		}
		return nodes
	}
}

func TestCoordinatorExclusiveAcrossTwoSQLitePools(t *testing.T) {
	coordA, coordB := openSharedSQLiteCoords(t)
	nodesFn := makeNodesFn("node-a", "node-b", "node-c")

	poolA := NewPublicPool(Options{
		Nodes:            nodesFn,
		Coordinator:      coordA,
		CoordinatorOwner: "slot-blue",
	}, "")
	t.Cleanup(poolA.Close)

	// Intentionally leave CoordinatorOwner empty to verify unique auto-generated owner ID.
	poolB := NewPublicPool(Options{
		Nodes:       nodesFn,
		Coordinator: coordB,
	}, "")
	t.Cleanup(poolB.Close)

	if poolB.coord.owner == "" || poolB.coord.owner == poolA.coord.owner {
		t.Fatalf("expected unique auto-generated owner, got A=%q B=%q", poolA.coord.owner, poolB.coord.owner)
	}

	var (
		mu         sync.Mutex
		heldBy     = map[string]string{}
		collisions int
		acquiredA  atomic.Int64
		acquiredB  atomic.Int64
	)

	worker := func(name string, pool *PublicPool, counter *atomic.Int64, wg *sync.WaitGroup) {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			reqID := fmt.Sprintf("%s-%d", name, i)
			route := pool.NewRequestRoute(reqID, "user")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			node, _, err := route.acquire(ctx)
			cancel()
			if err != nil {
				route.Close()
				t.Errorf("%s acquire failed: %v", reqID, err)
				return
			}
			counter.Add(1)
			mu.Lock()
			if prev, exists := heldBy[node.URI]; exists {
				collisions++
				t.Errorf("exit %s concurrently held by %s and %s", node.URI, prev, reqID)
			}
			heldBy[node.URI] = reqID
			mu.Unlock()

			time.Sleep(8 * time.Millisecond)

			mu.Lock()
			delete(heldBy, node.URI)
			mu.Unlock()
			route.Close()
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(2)
		go worker(fmt.Sprintf("A-w%d", g), poolA, &acquiredA, &wg)
		go worker(fmt.Sprintf("B-w%d", g), poolB, &acquiredB, &wg)
	}
	wg.Wait()

	if collisions != 0 {
		t.Fatalf("detected %d cross-pool exit collisions", collisions)
	}
	if acquiredA.Load() == 0 || acquiredB.Load() == 0 {
		t.Fatalf("both pools must acquire exits: A=%d B=%d", acquiredA.Load(), acquiredB.Load())
	}
}

func TestCoordinatorCooldownPropagatesAcrossPools(t *testing.T) {
	t.Run("fresh peer immediately avoids exit cooled by first pool", func(t *testing.T) {
		coordA, coordB := openSharedSQLiteCoords(t)
		nodesFn := makeNodesFn("top", "backup")
		now := time.Now()

		poolA := NewPublicPool(Options{Nodes: nodesFn, Coordinator: coordA, CoordinatorOwner: "blue"}, "")
		t.Cleanup(poolA.Close)
		poolB := NewPublicPool(Options{Nodes: nodesFn, Coordinator: coordB, CoordinatorOwner: "green"}, "")
		t.Cleanup(poolB.Close)

		// Seed "top" with rank 3 history in both pools (without incrementing exploration
		// completions) so both pools deterministically prefer "top" when uncooled.
		topHist := make([]int64, 10)
		for i := range topHist {
			topHist[i] = now.Unix()
		}
		poolA.SeedExitSuccesses(map[string][]int64{"top": topHist})
		poolB.SeedExitSuccesses(map[string][]int64{"top": topHist})

		routeA := poolA.NewRequestRoute("rA", "u")
		nodeA, _, err := routeA.acquire(context.Background())
		if err != nil || nodeA.URI != "top" {
			t.Fatalf("poolA expected top exit, got %v err=%v", nodeA, err)
		}
		// Mark exit as used so releasing puts it into cooldown and persists cooldown to SQLite.
		routeA.observe(nodeA)
		routeA.Close()

		// poolB immediately acquires and must pick "backup" because "top" is cooling in SQLite.
		routeB := poolB.NewRequestRoute("rB", "u")
		defer routeB.Close()
		nodeB, _, err := routeB.acquire(context.Background())
		if err != nil || nodeB.URI != "backup" {
			t.Fatalf("poolB did not avoid remotely cooled exit: got %v err=%v", nodeB, err)
		}
	})

	t.Run("peer immediately notices cooldown of previously contended exit within throttle window", func(t *testing.T) {
		coordA, coordB := openSharedSQLiteCoords(t)
		nodesFn := makeNodesFn("top", "mid", "fresh")
		now := time.Now()

		poolA := NewPublicPool(Options{Nodes: nodesFn, Coordinator: coordA, CoordinatorOwner: "blue"}, "")
		t.Cleanup(poolA.Close)
		poolB := NewPublicPool(Options{Nodes: nodesFn, Coordinator: coordB, CoordinatorOwner: "green"}, "")
		t.Cleanup(poolB.Close)

		topHist := make([]int64, 10)
		for i := range topHist {
			topHist[i] = now.Unix()
		}
		midHist := []int64{now.Unix(), now.Unix(), now.Unix()}
		poolA.SeedExitSuccesses(map[string][]int64{"top": topHist, "mid": midHist})
		poolB.SeedExitSuccesses(map[string][]int64{"top": topHist, "mid": midHist})

		// poolA holds "top".
		routeA := poolA.NewRequestRoute("rA", "u")
		nodeA, _, err := routeA.acquire(context.Background())
		if err != nil || nodeA.URI != "top" {
			t.Fatalf("poolA expected top, got %v err=%v", nodeA, err)
		}

		// poolB requests an exit, collides on "top", records peer occupancy hint, and gets "mid".
		routeB1 := poolB.NewRequestRoute("rB1", "u")
		defer routeB1.Close()
		nodeB1, _, err := routeB1.acquire(context.Background())
		if err != nil || nodeB1.URI != "mid" {
			t.Fatalf("poolB first request expected mid, got %v err=%v", nodeB1, err)
		}

		// poolA uses and releases "top" into cooldown.
		routeA.observe(nodeA)
		routeA.Close()

		// Immediately (well within the 1s sync throttle window), poolB makes a second request.
		// Because "top" was observed occupied by a peer, poolB refreshes cooldowns and picks "fresh".
		routeB2 := poolB.NewRequestRoute("rB2", "u")
		defer routeB2.Close()
		nodeB2, _, err := routeB2.acquire(context.Background())
		if err != nil || nodeB2.URI != "fresh" {
			t.Fatalf("poolB second request expected uncooled fresh exit, got %v err=%v", nodeB2, err)
		}
	})
}

func TestCoordinatorLeaseRenewalAndCloseImmediateTakeover(t *testing.T) {
	coordA, coordB := openSharedSQLiteCoords(t)
	nodesFn := makeNodesFn("only-node")

	// Short TTL (200ms) with 50ms renewal interval to prove background renewal keeps lease alive.
	poolA := newPublicPoolWithCoordTiming(Options{
		Nodes:            nodesFn,
		Coordinator:      coordA,
		CoordinatorOwner: "blue",
	}, "", 200*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)
	defer poolA.Close()

	poolB := newPublicPoolWithCoordTiming(Options{
		Nodes:            nodesFn,
		Coordinator:      coordB,
		CoordinatorOwner: "green",
	}, "", 200*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)
	defer poolB.Close()

	routeA := poolA.NewRequestRoute("rA", "u")
	nodeA, _, err := routeA.acquire(context.Background())
	if err != nil || nodeA.URI != "only-node" {
		t.Fatalf("poolA failed to acquire only-node: %v %v", nodeA, err)
	}

	// Wait longer than the initial 200ms TTL; background renewer must keep lease valid.
	time.Sleep(320 * time.Millisecond)

	routeB := poolB.NewRequestRoute("rB", "u")
	defer routeB.Close()
	if node, _, wait := routeB.poll(); node.URI != "" || wait == nil {
		t.Fatalf("poolB stole actively renewed lease: node=%v wait=%v", node, wait)
	}

	// Start blocking acquire on poolB, then close poolA without closing routeA first.
	// poolA.Close() must stop renewal and call ReleaseOwnerLeases so poolB takes over promptly.
	gotCh := make(chan Node, 1)
	errCh := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		n, _, acquireErr := routeB.acquire(ctx)
		if acquireErr != nil {
			errCh <- acquireErr
			return
		}
		gotCh <- n
	}()

	time.Sleep(30 * time.Millisecond)
	poolA.Close()
	// Idempotent second Close must not panic.
	poolA.Close()

	select {
	case err := <-errCh:
		t.Fatalf("poolB failed to take over after poolA.Close(): %v", err)
	case n := <-gotCh:
		if n.URI != "only-node" {
			t.Fatalf("poolB got unexpected node %v", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("poolB timed out waiting to take over released lease")
	}

	// Verify immediate takeover on a fresh route after poolB releases too.
	routeB.Close()
	poolC := NewPublicPool(Options{Nodes: nodesFn, Coordinator: coordB, CoordinatorOwner: "canary"}, "")
	defer poolC.Close()
	routeC := poolC.NewRequestRoute("rC", "u")
	defer routeC.Close()
	nodeC, _, wait := routeC.poll()
	if nodeC.URI != "only-node" || wait != nil {
		t.Fatalf("fresh pool did not immediately take over released node: node=%v wait=%v", nodeC, wait)
	}
}

type blockingCoordinator struct {
	mu              sync.Mutex
	acquireEntered  chan struct{}
	acquireRelease  chan struct{}
	releaseEntered  chan struct{}
	releaseRelease  chan struct{}
	blockAcquire    bool
	blockRelease    bool
	acquireSignaled bool
	releaseSignaled bool
}

func (b *blockingCoordinator) TryAcquireLease(uri, owner, leaseID string, nowMs, ttlMs int64) (bool, error) {
	b.mu.Lock()
	shouldBlock := b.blockAcquire
	if shouldBlock && !b.acquireSignaled {
		b.acquireSignaled = true
		close(b.acquireEntered)
	}
	b.mu.Unlock()
	if shouldBlock {
		<-b.acquireRelease
	}
	return true, nil
}

func (b *blockingCoordinator) RenewOwnerLeases(owner string, nowMs, ttlMs int64) error { return nil }

func (b *blockingCoordinator) ReleaseLease(uri, owner, leaseID string, cooldownUntilNs int64) error {
	b.mu.Lock()
	shouldBlock := b.blockRelease
	if shouldBlock && !b.releaseSignaled {
		b.releaseSignaled = true
		close(b.releaseEntered)
	}
	b.mu.Unlock()
	if shouldBlock {
		<-b.releaseRelease
	}
	return nil
}

func (b *blockingCoordinator) ReleaseOwnerLeases(owner string) error { return nil }
func (b *blockingCoordinator) ActiveOccupiedURIs(excludeOwner string, nowMs int64) (map[string]bool, error) {
	return nil, nil
}
func (b *blockingCoordinator) LoadActiveCooldowns(nowNs int64) (map[string]int64, error) {
	return nil, nil
}

func TestCoordinatorDoesNotHoldPoolMutexDuringIO(t *testing.T) {
	bc := &blockingCoordinator{
		acquireEntered: make(chan struct{}),
		acquireRelease: make(chan struct{}),
		releaseEntered: make(chan struct{}),
		releaseRelease: make(chan struct{}),
		blockAcquire:   true,
		blockRelease:   true,
	}
	pool := NewPublicPool(Options{
		Nodes:            makeNodesFn("a", "b"),
		Coordinator:      bc,
		CoordinatorOwner: "owner-1",
	}, "")
	defer pool.Close()

	route := pool.NewRequestRoute("r1", "u1")
	acquired := make(chan Node, 1)
	go func() {
		n, _, err := route.acquire(context.Background())
		if err != nil {
			t.Errorf("acquire failed: %v", err)
			return
		}
		acquired <- n
	}()

	select {
	case <-bc.acquireEntered:
	case <-time.After(time.Second):
		t.Fatal("TryAcquireLease was not called")
	}

	// Pool mutex must remain completely unblocked while TryAcquireLease is in flight.
	doneCheck := make(chan struct{})
	go func() {
		_ = pool.AvailableCount()
		_ = pool.Projects()
		pool.RecordExitSuccess("b", time.Now().Unix())
		close(doneCheck)
	}()
	select {
	case <-doneCheck:
	case <-time.After(300 * time.Millisecond):
		close(bc.acquireRelease)
		t.Fatal("PublicPool.mu was held across TryAcquireLease I/O")
	}
	close(bc.acquireRelease)

	var node Node
	select {
	case node = <-acquired:
	case <-time.After(time.Second):
		t.Fatal("acquire did not complete after releasing I/O block")
	}
	if node.URI == "" {
		t.Fatal("expected acquired node")
	}

	// Verify ReleaseLease also never holds PublicPool.mu.
	released := make(chan struct{})
	go func() {
		route.Close()
		close(released)
	}()
	select {
	case <-bc.releaseEntered:
	case <-time.After(time.Second):
		t.Fatal("ReleaseLease was not called")
	}

	doneReleaseCheck := make(chan struct{})
	go func() {
		_ = pool.AvailableCount()
		_ = pool.Projects()
		close(doneReleaseCheck)
	}()
	select {
	case <-doneReleaseCheck:
	case <-time.After(300 * time.Millisecond):
		close(bc.releaseRelease)
		t.Fatal("PublicPool.mu was held across ReleaseLease I/O")
	}
	close(bc.releaseRelease)

	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("route.Close() did not complete")
	}
}

func TestPersistenceFreezeReloadAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "public-project-routes.json")
	nodesFn := makeNodesFn("a", "b", "c")
	settingsFn := func() config.ExpressSettings { return config.DefaultExpressSettings() }
	coordA, coordB := openSharedSQLiteCoords(t)

	// 1. Active pool A writes initial snapshot.
	poolA := NewPublicPool(Options{
		Settings:         settingsFn,
		Nodes:            nodesFn,
		Coordinator:      coordA,
		CoordinatorOwner: "blue",
	}, stateFile)
	defer poolA.Close()

	// 2. Standby pool B starts with persistence disabled so it cannot overwrite pool A's file.
	poolB := NewPublicPool(Options{
		Settings:         settingsFn,
		Nodes:            nodesFn,
		Coordinator:      coordB,
		CoordinatorOwner: "green",
	}, stateFile)
	defer poolB.Close()
	poolB.SetPersistenceEnabled(false)

	// Pool A updates bindings, completions, successes, and cooldowns, then flushes.
	poolA.mu.Lock()
	poolA.bindings["proj-active"] = "a"
	poolA.mu.Unlock()
	now := time.Now()
	poolA.RecordExitSuccess("b", now.Unix())
	poolA.RecordExitSuccess("b", now.Unix())
	poolA.RecordExitSuccess("b", now.Unix())
	routeA := poolA.NewRequestRoute("rA", "u")
	nA, _, err := routeA.acquire(context.Background())
	if err != nil {
		t.Fatalf("poolA acquire failed: %v", err)
	}
	routeA.observe(nA)
	routeA.Close()
	poolA.FlushDispatch()

	activeBytesBefore, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read active snapshot: %v", err)
	}

	// Standby pool B does mutations, attempts FlushDispatch, and must NOT overwrite stateFile.
	poolB.RecordExitSuccess("c", now.Unix())
	routeB := poolB.NewRequestRoute("rB", "u")
	if nB, _, err := routeB.acquire(context.Background()); err == nil {
		routeB.observe(nB)
	}
	routeB.Close()
	poolB.FlushDispatch()

	activeBytesAfterStandby, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read snapshot after standby flush: %v", err)
	}
	if string(activeBytesAfterStandby) != string(activeBytesBefore) {
		t.Fatalf("standby pool overwrote active snapshot:\nbefore=%s\nafter=%s", activeBytesBefore, activeBytesAfterStandby)
	}

	// 3. Handover: freeze pool A (draining), promote pool B (reload persisted state, then enable persistence).
	poolA.SetPersistenceEnabled(false)
	if err := poolB.ReloadPersistedState(); err != nil {
		t.Fatalf("ReloadPersistedState failed: %v", err)
	}
	poolB.SetPersistenceEnabled(true)

	poolB.mu.Lock()
	gotBinding := poolB.bindings["proj-active"]
	bSuccesses := len(poolB.successes["b"])
	bHasCooldown := poolB.dispatch.cooldowns[nA.URI] > now.UnixNano()
	poolB.mu.Unlock()
	if gotBinding != "a" {
		t.Fatalf("promoted poolB missed proj-active binding: got %q want a", gotBinding)
	}
	if bSuccesses < 3 {
		t.Fatalf("promoted poolB did not merge success history for b: got %d", bSuccesses)
	}
	if !bHasCooldown {
		t.Fatalf("promoted poolB did not merge cooldown for %s", nA.URI)
	}

	// Pool B writes a new active mutation.
	poolB.RecordExitSuccess("c", now.Unix())
	poolB.FlushDispatch()
	promotedBytes, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read promoted snapshot: %v", err)
	}

	// Draining pool A continues activity, flushes, and closes — must NEVER overwrite pool B's snapshot.
	poolA.RecordExitSuccess("a", now.Unix())
	poolA.FlushDispatch()
	poolA.Close()

	finalBytes, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read final snapshot: %v", err)
	}
	if string(finalBytes) != string(promotedBytes) {
		t.Fatalf("draining poolA overwrote promoted poolB snapshot:\npromoted=%s\nfinal=%s", promotedBytes, finalBytes)
	}

	// Verify final file is valid JSON and no temp files remain in dir.
	var parsed publicPoolState
	if err := json.Unmarshal(finalBytes, &parsed); err != nil {
		t.Fatalf("final snapshot is not valid JSON: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp file found: %s", entry.Name())
		}
	}
}

func TestWriteStateConcurrentUniqueTempFiles(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "public-project-routes.json")
	pool1 := NewPublicPool(Options{}, stateFile)
	pool2 := NewPublicPool(Options{}, stateFile)
	defer pool1.Close()
	defer pool2.Close()

	var wg sync.WaitGroup
	writeLoop := func(p *PublicPool, tag string) {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			st := publicPoolState{
				ExplorationInterval: exitExplorationInterval,
				Bindings:            map[string]string{tag: fmt.Sprintf("node-%d", i)},
				Names:               map[string]string{},
				Used:                map[string]uint64{},
				Activity:            map[string]uint64{},
				Cooldowns:           map[string]int64{},
				Clock:               uint64(i + 1),
			}
			_ = p.writeState(st)
		}
	}

	wg.Add(2)
	go writeLoop(pool1, "p1")
	go writeLoop(pool2, "p2")
	wg.Wait()

	// Ensure final state is always clean, valid JSON with no leftover .tmp files.
	raw, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read stateFile: %v", err)
	}
	var parsed publicPoolState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("corrupted JSON after concurrent atomic writes: %v\nraw=%s", err, raw)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp file after concurrent writes: %s", entry.Name())
		}
	}
}
