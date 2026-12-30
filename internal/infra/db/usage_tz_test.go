package db

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestDailySeriesInLocation_HalfHourAndDST(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	// 1. 半小时偏移时区：Asia/Kolkata (UTC+5:30)
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-06-10 00:00:00 IST = 2026-06-09 18:30:00 UTC
	kDay1Start := time.Date(2026, 6, 10, 0, 0, 0, 0, kolkata)
	kDay2Start := time.Date(2026, 6, 11, 0, 0, 0, 0, kolkata)
	kDay3Start := time.Date(2026, 6, 12, 0, 0, 0, 0, kolkata)

	usd1, usd2 := 1.25, 2.75
	cny1 := 9.0
	if err := s.InsertBatch([]UsageRecord{
		// IST 6/10 00:15 (UTC 6/09 18:45) -> 应归入 IST 6/10 桶
		{
			TS: kDay1Start.Add(15 * time.Minute).Unix(), ReqID: "k1", Model: "m", Success: true,
			TotalTokens: 100, UpstreamTTFBMs: 200, UsageAccounting: UsageAccounting{CostUSD: &usd1, CostCNY: &cny1},
		},
		// IST 6/10 23:45 (UTC 6/10 18:15) -> 仍属 IST 6/10 桶
		{
			TS: kDay1Start.Add(23*time.Hour + 45*time.Minute).Unix(), ReqID: "k2", Model: "m", Success: false,
			TotalTokens: 50, UpstreamTTFBMs: 400, UsageAccounting: UsageAccounting{CostUSD: &usd2},
		},
		// IST 6/11 00:05 (UTC 6/10 18:35) -> 归入 IST 6/11 桶
		{
			TS: kDay2Start.Add(5 * time.Minute).Unix(), ReqID: "k3", Model: "m", Success: true,
			TotalTokens: 80, UpstreamTTFBMs: 300,
		},
	}); err != nil {
		t.Fatalf("InsertBatch kolkata: %v", err)
	}

	pts, err := s.DailySeriesInLocation(kDay1Start.Unix(), kDay3Start.Unix(), 86400, kolkata)
	if err != nil {
		t.Fatalf("DailySeriesInLocation kolkata: %v", err)
	}
	if len(pts) != 2 {
		t.Fatalf("kolkata len=%d, want 2: %+v", len(pts), pts)
	}
	if pts[0].Ts != kDay1Start.Unix() || pts[0].Requests != 2 || pts[0].Success != 1 || pts[0].Errors != 1 ||
		pts[0].TotalTokens != 150 || math.Abs(pts[0].AvgUpstreamTTFBMs-300) > 1e-6 {
		t.Fatalf("kolkata day1 mismatch: %+v", pts[0])
	}
	if pts[0].CostUSD == nil || math.Abs(*pts[0].CostUSD-4.0) > 1e-6 || pts[0].CostCNY == nil || math.Abs(*pts[0].CostCNY-9.0) > 1e-6 {
		t.Fatalf("kolkata day1 cost mismatch: usd=%v cny=%v", pts[0].CostUSD, pts[0].CostCNY)
	}
	if pts[1].Ts != kDay2Start.Unix() || pts[1].Requests != 1 || pts[1].CostUSD != nil {
		t.Fatalf("kolkata day2 mismatch: %+v", pts[1])
	}

	// 2. 夏令时 23 小时日：America/New_York 2026-03-08 (02:00 EST -> 03:00 EDT)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	nyDay1 := time.Date(2026, 3, 8, 0, 0, 0, 0, ny) // 23 小时自然日
	nyDay2 := time.Date(2026, 3, 9, 0, 0, 0, 0, ny)
	nyDay3 := time.Date(2026, 3, 10, 0, 0, 0, 0, ny)
	if nyDay2.Unix()-nyDay1.Unix() != 23*3600 {
		t.Fatalf("expected 23h DST day in America/New_York, got %ds", nyDay2.Unix()-nyDay1.Unix())
	}

	if err := s.InsertBatch([]UsageRecord{
		// 2026-03-08 01:30 EST
		{TS: nyDay1.Add(90 * time.Minute).Unix(), ReqID: "ny1", Model: "m", Success: true, UpstreamTTFBMs: 100},
		// 2026-03-08 22:30 EDT (距 nyDay1 仅 21.5 小时)
		{TS: nyDay1.Add(21*time.Hour + 30*time.Minute).Unix(), ReqID: "ny2", Model: "m", Success: true, UpstreamTTFBMs: 500},
		// 2026-03-09 00:30 EDT
		{TS: nyDay2.Add(30 * time.Minute).Unix(), ReqID: "ny3", Model: "m", Success: true, UpstreamTTFBMs: 250},
	}); err != nil {
		t.Fatalf("InsertBatch ny: %v", err)
	}

	nyPts, err := s.DailySeriesInLocation(nyDay1.Unix(), nyDay3.Unix(), 86400, ny)
	if err != nil {
		t.Fatalf("DailySeriesInLocation ny: %v", err)
	}
	if len(nyPts) != 2 {
		t.Fatalf("ny len=%d, want 2: %+v", len(nyPts), nyPts)
	}
	if nyPts[0].Ts != nyDay1.Unix() || nyPts[0].Requests != 2 || math.Abs(nyPts[0].AvgUpstreamTTFBMs-300) > 1e-6 {
		t.Fatalf("ny DST day1 mismatch: %+v (want Ts=%d)", nyPts[0], nyDay1.Unix())
	}
	if nyPts[1].Ts != nyDay2.Unix() || nyPts[1].Requests != 1 {
		t.Fatalf("ny DST day2 mismatch: %+v (want Ts=%d)", nyPts[1], nyDay2.Unix())
	}

	// 3. 按小时 (3600) 与 loc == nil 保持与原有 DailySeries 一致。
	hourlyA, err := s.DailySeriesInLocation(nyDay1.Unix(), nyDay3.Unix(), 3600, ny)
	if err != nil {
		t.Fatal(err)
	}
	hourlyB, err := s.DailySeries(nyDay1.Unix(), nyDay3.Unix(), 3600)
	if err != nil {
		t.Fatal(err)
	}
	if len(hourlyA) != len(hourlyB) || len(hourlyA) != 3 {
		t.Fatalf("hourly fallback mismatch: A=%+v B=%+v", hourlyA, hourlyB)
	}
	nilLocA, err := s.DailySeriesInLocation(kDay1Start.Unix(), kDay3Start.Unix(), 86400, nil)
	if err != nil {
		t.Fatal(err)
	}
	nilLocB, err := s.DailySeries(kDay1Start.Unix(), kDay3Start.Unix(), 86400)
	if err != nil {
		t.Fatal(err)
	}
	if len(nilLocA) != len(nilLocB) {
		t.Fatalf("nil loc fallback mismatch: A=%+v B=%+v", nilLocA, nilLocB)
	}
}
