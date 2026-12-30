package stats

import (
	"math"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestRunCounterCancellationAndDualCurrencyCostReset(t *testing.T) {
	var counter runCounter
	_, _ = counter.resetChecked(true)
	usd, cny := .1, .7
	counter.record(db.UsageRecord{Success: true, UsageAccounting: db.UsageAccounting{Channel: "express", CostUSD: &usd, CostCNY: &cny}})
	counter.record(db.UsageRecord{StatusCode: 499, UsageAccounting: db.UsageAccounting{Channel: "express"}})
	counter.record(db.UsageRecord{StatusCode: 504})
	s := counter.snapshot()
	if s.Errors != 2 || s.Canceled != 1 || s.CostUSD == nil || *s.CostUSD != usd || s.CostCNY == nil || *s.CostCNY != cny || s.PricedRequests != 1 || s.UnpricedExpressRequests != 1 {
		t.Fatal(s)
	}
	*s.CostUSD = 99
	if *counter.snapshot().CostUSD != usd {
		t.Fatal("snapshot exposed mutable accumulator")
	}
	s, _ = counter.resetChecked(false)
	if s.CostUSD != nil || s.CostCNY != nil || s.Canceled != 0 || s.PricedRequests != 0 || s.UnpricedExpressRequests != 0 {
		t.Fatal(s)
	}
	zero := 0.0
	counter.record(db.UsageRecord{Success: true, UsageAccounting: db.UsageAccounting{CostUSD: &zero, CostCNY: &zero}})
	s = counter.snapshot()
	if s.CostUSD == nil || *s.CostUSD != 0 || s.CostCNY == nil {
		t.Fatal("configured free rate became unavailable", s)
	}
}

func TestRunCounterResetAndAverages(t *testing.T) {
	var counter runCounter
	initial, _ := counter.resetChecked(true)
	counter.record(db.UsageRecord{Success: true, PromptTokens: 10, CandidatesTokens: 20, TotalTokens: 30, TotalMs: 1000, UpstreamTTFBMs: 200, AttemptTTFBMs: 50})
	counter.record(db.UsageRecord{Success: false, TotalMs: 3000})
	snapshot := counter.snapshot()
	if snapshot.Requests != 2 || snapshot.Success != 1 || snapshot.Errors != 1 || snapshot.TotalTokens != 30 {
		t.Fatalf("incorrect totals: %+v", snapshot)
	}
	if snapshot.AvgTotalMs != 2000 || snapshot.AvgUpstreamTTFBMs != 200 || snapshot.AvgAttemptTTFBMs != 50 {
		t.Fatalf("missing first-byte samples must not dilute the average: %+v", snapshot)
	}
	reset, _ := counter.resetChecked(false)
	if reset.StartedAt != initial.StartedAt || reset.Revision <= snapshot.Revision || reset.Requests != 0 || reset.TotalTokens != 0 {
		t.Fatalf("reset must retain process identity and clear only the window: %+v", reset)
	}
	// A request that was already in flight is counted in the window where it completes.
	counter.record(db.UsageRecord{Success: true, TotalMs: 60, UpstreamTTFBMs: 30})
	after := counter.snapshot()
	if after.Requests != 1 || after.AvgTotalMs != 60 || after.AvgUpstreamTTFBMs != 30 || after.AvgAttemptTTFBMs != 0 {
		t.Fatalf("pre-reset accumulators leaked: %+v", after)
	}
}

func TestRunCounterConcurrentResetAndSnapshot(t *testing.T) {
	var counter runCounter
	_, _ = counter.resetChecked(true)
	var wg sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				counter.record(db.UsageRecord{Success: i%2 == 0, TotalTokens: 3, TotalMs: 10, UpstreamTTFBMs: 5})
			}
		}()
	}
	for i := 0; i < 100; i++ {
		if i%10 == 0 {
			_, _ = counter.resetChecked(false)
		}
		snapshot := counter.snapshot()
		if snapshot.Requests != snapshot.Success+snapshot.Errors || snapshot.TotalTokens != snapshot.Requests*3 {
			t.Fatalf("torn snapshot during concurrent reset: %+v", snapshot)
		}
		if snapshot.Requests > 0 && (snapshot.AvgTotalMs != 10 || snapshot.AvgUpstreamTTFBMs != 5) {
			t.Fatalf("inconsistent average: %+v", snapshot)
		}
	}
	wg.Wait()
}

func TestRunTPSUsesWeightedMatchingSuccessfulSamples(t *testing.T) {
	var c runCounter
	_, _ = c.resetChecked(true)
	c.record(db.UsageRecord{Success: true, CandidatesTokens: 1000, TotalMs: 11000, UpstreamTTFBMs: 1000})
	c.record(db.UsageRecord{Success: true, CandidatesTokens: 1000, TotalMs: 101000, UpstreamTTFBMs: 1000})
	c.record(db.UsageRecord{Success: false, StatusCode: 499, CandidatesTokens: 9000, TotalMs: 2000, UpstreamTTFBMs: 1000})
	c.record(db.UsageRecord{Success: true, CandidatesTokens: 1000, TotalMs: 1000})
	c.record(db.UsageRecord{Success: true, CandidatesTokens: 1000, TotalMs: 500, UpstreamTTFBMs: 1000})
	got := c.snapshot()
	if got.AvgTPS == nil || math.Abs(*got.AvgTPS-2000.0/110) > 1e-8 || got.TPSSamples != 2 || got.TPSOutputTokens != 2000 || got.TPSOutputMs != 110000 {
		t.Fatal(got)
	}
	*got.AvgTPS = 999
	if *c.snapshot().AvgTPS == 999 {
		t.Fatal("TPS snapshot aliases state")
	}
	reset, _ := c.resetChecked(false)
	if reset.AvgTPS != nil || reset.TPSSamples != 0 || c.snapshot().AvgTPS != nil {
		t.Fatal(reset)
	}
}

func TestRunCounterLocalInterceptIsolationAndPersistence(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	var c runCounter
	if err := c.initialize(store); err != nil {
		t.Fatal(err)
	}
	usd := 0.5
	c.record(db.UsageRecord{Success: true, TotalTokens: 100, TotalMs: 1000, UsageAccounting: db.UsageAccounting{CostUSD: &usd}})
	c.record(db.UsageRecord{Success: false, StatusCode: 400, LocalIntercept: true, TotalTokens: 999, TotalMs: 5000, UsageAccounting: db.UsageAccounting{CostUSD: &usd}})
	c.record(db.UsageRecord{Success: false, StatusCode: 403, LocalIntercept: true, PersonalDirect: true})

	tot := c.snapshot()
	if tot.Requests != 1 || tot.Success != 1 || tot.Errors != 0 || tot.Canceled != 0 || tot.Intercepted != 2 || tot.TotalTokens != 100 {
		t.Fatalf("total RunSummary polluted by LocalIntercept: %+v", tot)
	}
	pub := c.publicSnapshot()
	if pub.Requests != 1 || pub.Intercepted != 1 || pub.Errors != 0 {
		t.Fatalf("public RunSummary mismatch: %+v", pub)
	}

	if err := c.persist(); err != nil {
		t.Fatalf("persist: %v", err)
	}
	var restored runCounter
	if err := restored.initialize(store); err != nil {
		t.Fatalf("re-initialize: %v", err)
	}
	if rTot := restored.snapshot(); rTot.Requests != 1 || rTot.Intercepted != 2 {
		t.Fatalf("restored total RunSummary lost Intercepted: %+v", rTot)
	}
	if rPub := restored.publicSnapshot(); rPub.Requests != 1 || rPub.Intercepted != 1 {
		t.Fatalf("restored public RunSummary lost Intercepted isolation: %+v", rPub)
	}
}
