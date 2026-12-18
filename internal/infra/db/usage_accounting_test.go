package db

import (
	"math"
	"testing"
	"time"
)

func TestUsageAccountingRoundTripAndNullableCostSummary(t *testing.T) {
	s := memStore(t)
	now := time.Now().Unix()
	usd, cny, fx := .0045, .0315, 7.0
	rows := []UsageRecord{
		{TS: now, ReqID: "official", Success: true, UsageAccounting: UsageAccounting{Channel: "express", UsageSource: "upstream", CachedTokens: 400, ThoughtTokens: 200, ToolInputTokens: 50, UsageMetadata: `{"futureCounter":42}`, CostUSD: &usd, CostCNY: &cny, ExchangeRate: &fx, CostDetails: `{"price":{"model":"test"}}`}},
		{TS: now, ReqID: "canceled", StatusCode: 499, UsageAccounting: UsageAccounting{Channel: "express", UsageSource: "unavailable"}},
		{TS: now, ReqID: "other_failure", StatusCode: 504},
	}
	if err := s.InsertBatch(rows); err != nil {
		t.Fatal(err)
	}
	page, err := s.History(1, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range page.Items {
		if row.ReqID == "official" {
			if row.CostUSD == nil || *row.CostUSD != usd || row.CostCNY == nil || *row.CostCNY != cny || row.CachedTokens != 400 || row.ThoughtTokens != 200 || row.ToolInputTokens != 50 || row.UsageMetadata != rows[0].UsageMetadata {
				t.Fatalf("round trip %+v", row)
			}
		} else if row.CostUSD != nil || row.CostCNY != nil {
			t.Fatal("missing price became zero", row)
		}
	}
	summary, err := s.Aggregate(now-1, now+1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Canceled != 1 || summary.CostUSD == nil || math.Abs(*summary.CostUSD-usd) > 1e-12 || summary.CostCNY == nil || *summary.CostCNY != cny || summary.PricedRequests != 1 || summary.UnpricedExpressRequests != 1 {
		t.Fatalf("aggregate %+v", summary)
	}
	if _, err := s.ResetAll(); err != nil {
		t.Fatal(err)
	}
	empty, err := s.Aggregate(now-1, now+1)
	if err != nil || empty.CostUSD != nil || empty.CostCNY != nil {
		t.Fatal(empty, err)
	}
}

func TestRecentExpressExitSuccesses(t *testing.T) {
	store := memStore(t)
	express := UsageAccounting{Channel: "express"}
	if err := store.InsertBatch([]UsageRecord{
		{TS: 10, NodeURI: "a", Success: true, UsageAccounting: express},
		{TS: 11, NodeURI: "a", Success: true, UsageAccounting: express},
		{TS: 12, NodeURI: "a", Success: true, UsageAccounting: express},
		{TS: 13, NodeURI: "a", UsageAccounting: express},
		{TS: 14, NodeURI: "a", Success: true},
		{TS: 11, NodeURI: "b", Success: true, UsageAccounting: express},
		{TS: 9, NodeURI: "expired", Success: true, UsageAccounting: express},
		{TS: 11, Success: true, UsageAccounting: express},
	}); err != nil {
		t.Fatal(err)
	}
	history, err := store.RecentExpressExitSuccesses(10)
	if err != nil {
		t.Fatal(err)
	}
	a, b := history["a"], history["b"]
	if len(history) != 2 || len(a) != 3 || a[0] != 12 || a[1] != 11 || a[2] != 10 || len(b) != 1 || b[0] != 11 {
		t.Fatalf("unexpected exit history: %v", history)
	}
}
