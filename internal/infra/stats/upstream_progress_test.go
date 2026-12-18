package stats

import (
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func setupUpstreamProgress(t *testing.T) {
	t.Helper()
	Close()
	SetPublicTrackingEnabled(true)
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(store); err != nil {
		t.Fatal(err)
	}
	for _, a := range ActiveRequests() {
		StopReq(a.ReqID)
	}
	t.Cleanup(func() {
		for _, a := range ActiveRequests() {
			StopReq(a.ReqID)
		}
		Close()
		_ = store.Close()
	})
}

func TestUpstreamProgressLifecycleAndRequestIsolation(t *testing.T) {
	setupUpstreamProgress(t)
	StartReq("a", "model", "", "", true)
	StartReq("b", "model", "", "", true)
	a := BeginUpstreamAttempt("a", UpstreamExpress)
	b := BeginUpstreamAttempt("a", UpstreamExpress)
	c := BeginUpstreamAttempt("b", UpstreamExpress)
	a.MarkFirstData()
	a.MarkFirstData()
	p := UpstreamProgressFor("a")
	if !p.Tracking || p.Active != 2 || p.FirstData != 1 || p.Waiting != 1 || p.ExpressFirstData != 1 {
		t.Fatal(p)
	}
	if p := UpstreamProgressFor("b"); p.Active != 1 || p.FirstData != 0 {
		t.Fatal(p)
	}
	b.Close()
	b.Close()
	b.MarkFirstData()
	if p := UpstreamProgressFor("a"); p.Active != 1 || p.FirstData != 1 || p.Waiting != 0 {
		t.Fatal(p)
	}
	_, _ = ResetRunChecked()
	if p := UpstreamProgressFor("a"); p.Active != 1 || p.FirstData != 1 {
		t.Fatal("run reset changed live progress", p)
	}
	a.Close()
	c.Close()
	if p := UpstreamProgressFor("a"); p.Active != 0 || p.FirstData != 0 || p.Waiting != 0 {
		t.Fatal(p)
	}
}

func TestUpstreamProgress512ConcurrentAndConsistentSnapshots(t *testing.T) {
	setupUpstreamProgress(t)
	StartReq("many", "model", "", "", true)
	var wg sync.WaitGroup
	readied := make(chan struct{}, 512)
	release := make(chan struct{})
	for range 512 {
		a := BeginUpstreamAttempt("many", UpstreamExpress)
		wg.Go(func() {
			a.MarkFirstData()
			a.MarkFirstData()
			readied <- struct{}{}
			<-release
			a.Close()
			a.MarkFirstData()
			a.Close()
		})
	}
	for range 512 {
		<-readied
	}
	if p := UpstreamProgressFor("many"); p.Active != 512 || p.FirstData != 512 || p.ExpressFirstData != 512 {
		t.Fatal(p)
	}
	close(release)
	for range 500 {
		p := UpstreamProgressFor("many")
		if p.Active < 0 || p.FirstData < 0 || p.FirstData > p.Active || p.Waiting != p.Active-p.FirstData || p.ExpressFirstData != p.FirstData {
			t.Fatal(p)
		}
	}
	wg.Wait()
	if p := UpstreamProgressFor("many"); p.Active != 0 || p.FirstData != 0 {
		t.Fatal(p)
	}
}

func TestUpstreamProgressLateCleanupCannotAffectNewRequest(t *testing.T) {
	setupUpstreamProgress(t)
	StartReq("same", "model", "", "", true)
	old := BeginUpstreamAttempt("same", UpstreamExpress)
	old.MarkFirstData()
	StopReq("same")
	if BeginUpstreamAttempt("same", UpstreamExpress) != nil {
		t.Fatal("attempt registered after request ended")
	}
	StartReq("same", "model", "", "", true)
	fresh := BeginUpstreamAttempt("same", UpstreamExpress)
	fresh.MarkFirstData()
	old.Close()
	old.MarkFirstData()
	if p := UpstreamProgressFor("same"); p.Active != 1 || p.FirstData != 1 || p.ExpressActive != 1 {
		t.Fatal(p)
	}
	list := ActiveRequests()
	if len(list) != 1 || list[0].UpstreamProgress.FirstData != 1 || list[0].upstreams != nil {
		t.Fatal(list)
	}
	fresh.Close()
	StopReq("same")
	if p := UpstreamProgressFor("same"); p.Tracking || p.Active != 0 {
		t.Fatal(p)
	}
	var noAttempt *UpstreamAttempt
	noAttempt.MarkFirstData()
	noAttempt.Close()
}

func TestRequestAttemptCountsWaitResetAndSameUserIsolation(t *testing.T) {
	setupUpstreamProgress(t)
	StartReq("attempt-one", "model", "same-user", "same-key", true)
	StartReq("attempt-two", "model", "same-user", "same-key", true)
	first := BeginUpstreamAttempt("attempt-one", UpstreamExpress, "node-a")
	first.owner.mu.Lock()
	first.owner.live[first] = time.Now().Add(-2 * time.Second)
	first.owner.mu.Unlock()
	p := UpstreamProgressFor("attempt-one")
	if p.Attempts != 1 || p.TriedNodes != 1 || p.CurrentWaitMs == nil || *p.CurrentWaitMs < 1900 {
		t.Fatal(p)
	}
	first.MarkFirstData()
	if UpstreamProgressFor("attempt-one").CurrentWaitMs != nil {
		t.Fatal("wait timer remained after first data")
	}
	first.Close()
	if UpstreamProgressFor("attempt-one").CurrentWaitMs != nil {
		t.Fatal("retry delay counted as upstream waiting")
	}
	again := BeginUpstreamAttempt("attempt-one", UpstreamExpress, "node-a")
	again.Close()
	third := BeginUpstreamAttempt("attempt-one", UpstreamExpress, "node-b")
	p = UpstreamProgressFor("attempt-one")
	if p.Attempts != 3 || p.TriedNodes != 2 || p.CurrentWaitMs == nil || *p.CurrentWaitMs >= 1000 {
		t.Fatal(p)
	}
	isolated := BeginUpstreamAttempt("attempt-two", UpstreamExpress, "node-a")
	defer isolated.Close()
	other := UpstreamProgressFor("attempt-two")
	if other.Attempts != 1 || other.TriedNodes != 1 {
		t.Fatal("same user's requests shared counts", other)
	}
	third.Close()
	recordPublicCompletion(db.UsageRecord{ReqID: "attempt-one", UseID: "same-user", Success: false, StatusCode: 502})
	if p := UpstreamProgressFor("attempt-one"); p.Attempts != 3 || p.TriedNodes != 2 || p.CurrentWaitMs != nil {
		t.Fatal(p)
	}
}

func TestNodeVisitsCountSwitchesAndReturnVisitsNot429Retries(t *testing.T) {
	setupUpstreamProgress(t)
	StartReq("visits", "model", "user", "key", true)
	for _, node := range []string{"A", "A", "B", "A"} {
		a := BeginUpstreamAttempt("visits", UpstreamExpress, node)
		a.Close()
	}
	p := UpstreamProgressFor("visits")
	if p.Attempts != 4 || p.TriedNodes != 3 {
		t.Fatal(p)
	}
	RecordRequest429("visits")
	RecordRequest429("visits")
	if p := UpstreamProgressFor("visits"); p.RateLimits != 2 || p.TriedNodes != 3 || p.Attempts != 4 {
		t.Fatal(p)
	}
	StartReq("other-visits", "model", "user", "key", true)
	a := BeginUpstreamAttempt("other-visits", UpstreamExpress, "A")
	defer a.Close()
	if p := UpstreamProgressFor("other-visits"); p.RateLimits != 0 || p.TriedNodes != 1 {
		t.Fatal("counters leaked between requests", p)
	}
}
