package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

func TestNodeStatsCacheCoalescesFailuresExpiryAndCanceledWaiter(t *testing.T) {
	var c nodeStatsCache
	key := nodeStatsKey{}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	load := func(context.Context) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return []byte("ok"), nil
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			b, e := c.get(context.Background(), key, load)
			if e != nil || string(b) != "ok" {
				t.Error(string(b), e)
			}
		})
	}
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.get(ctx, key, load); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate queries", calls.Load())
	}
	c.mu.Lock()
	c.entries[key].expires = time.Now().Add(-time.Second)
	c.mu.Unlock()
	_, err := c.get(context.Background(), key, func(context.Context) ([]byte, error) { return nil, errors.New("failed") })
	if err == nil {
		t.Fatal("failed refresh hidden")
	}
	b, err := c.get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("retried"), nil })
	if err != nil || string(b) != "retried" {
		t.Fatal(string(b), err)
	}
	for i := int64(1); i < 30; i++ {
		_, err = c.get(context.Background(), nodeStatsKey{days: i}, func(context.Context) ([]byte, error) { return []byte("bounded"), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(c.entries) > 8 {
		t.Fatal("unbounded cache", len(c.entries))
	}
}

func TestNodeStatsCacheDisconnectedOwnerKeepsSingleProducer(t *testing.T) {
	var c nodeStatsCache
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	load := func(context.Context) ([]byte, error) {
		calls.Add(1)
		close(started)
		<-release
		return []byte("done"), nil
	}
	owner := make(chan error, 1)
	go func() { _, e := c.get(ctx, nodeStatsKey{}, load); owner <- e }()
	<-started
	cancel()
	select {
	case err := <-owner:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("disconnected client kept waiting")
	}
	follower := make(chan error, 1)
	go func() {
		b, e := c.get(context.Background(), nodeStatsKey{}, load)
		if string(b) != "done" && e == nil {
			e = errors.New("bad response")
		}
		follower <- e
	}()
	close(release)
	if err := <-follower; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("disconnection started duplicate query", calls.Load())
	}
}

func TestPoolStatsCacheNodeEditsResetLegacyMergeAndWindows(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	mgr := exitpool.NewManager(database, nil, exitpool.Hooks{}, nil)
	mgr.MergeNodes([]exitpool.Node{{RawURI: "uri1", Name: "same"}})
	adm := &AdminHandler{handler: handler{deps: ServerDeps{Stats: store, Exit: mgr}}}
	now := time.Now().Unix()
	if err = store.InsertBatch([]db.UsageRecord{{TS: now - 100, NodeURI: "uri1", NodeName: "same", Success: true}, {TS: now - 100, NodeName: "same", Success: true}}); err != nil {
		t.Fatal(err)
	}
	if err = store.InsertRaceBatch([]db.RaceRecord{{TS: now - 100, NodeURI: "uri1", NodeName: "same", Outcome: "ratelimit", ElapsedMs: 20}, {TS: now - 100, NodeName: "same", Outcome: "win", ElapsedMs: 40}}); err != nil {
		t.Fatal(err)
	}
	fetch := func(path string) map[string]nodePoolStat {
		t.Helper()
		w := httptest.NewRecorder()
		adm.adminGetNodesStatsByURI(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var b struct {
			Stats map[string]nodePoolStat `json:"stats"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &b); e != nil {
			t.Fatal(e)
		}
		return b.Stats
	}
	base := "/api/admin/nodes/stats"
	x := fetch(base)["uri1"]
	if x.Requests != 2 || x.Attempts != 2 || x.RateLimits != 1 || x.Wins != 1 || x.AvgMs != 30 {
		t.Fatal("legacy collision overwrote counts", x)
	}
	if err = store.InsertBatch([]db.UsageRecord{{TS: now - 100, NodeURI: "uri1", Success: true}}); err != nil {
		t.Fatal(err)
	}
	if x = fetch(base)["uri1"]; x.Requests != 2 {
		t.Fatal("cache missed", x)
	}
	if x = fetch(base + "?days=1")["uri1"]; x.Requests != 3 {
		t.Fatal("window caches mixed", x)
	}
	if _, err = store.ResetRaceAll(); err != nil {
		t.Fatal(err)
	}
	if x = fetch(base)["uri1"]; x.Attempts != 0 || x.Requests != 3 {
		t.Fatal("reset cache stale", x)
	}
	// Different current pools must not reuse the same snapshot even inside TTL.
	if x = fetch(base + "?current=1")["uri1"]; x.Requests != 3 || x.Attempts != 0 {
		t.Fatal("current scope lost history", x)
	}
	mgr.MergeNodes([]exitpool.Node{{RawURI: "uri2", Name: "new"}})
	if err = store.InsertBatch([]db.UsageRecord{{TS: now - 100, NodeURI: "uri2", NodeName: "new", Success: true}}); err != nil {
		t.Fatal(err)
	}
	if x = fetch(base + "?current=1")["uri2"]; x.Requests != 1 {
		t.Fatal("node import reused old scope", x)
	}
	if len(adm.nodeStats.entries) != 5 {
		t.Fatal("pool/window/reset cache keys collided", len(adm.nodeStats.entries))
	}
}
