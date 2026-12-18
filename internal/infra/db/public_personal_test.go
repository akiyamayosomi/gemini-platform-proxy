package db

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestPublicPersonalStatsIndexMergeWindowAndSanitization(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "personal.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer database.Close()

	var indexCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_usage_log_useid_ts'`).Scan(&indexCount); err != nil {
		t.Fatalf("check index: %v", err)
	}
	if indexCount != 1 {
		t.Fatalf("expected idx_usage_log_useid_ts index to exist, got count=%d", indexCount)
	}

	store := NewUsageStore(database)
	now := time.Now().Unix()
	usd1, usd2, usd3 := 0.25, 0.75, 99.0
	cny1, cny2 := 1.80, 5.40

	records := []UsageRecord{
		// User proj-a: streaming 增量 success on gemini-4-argon
		{
			TS: now - 10, ReqID: "r1", UseID: "proj-a", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, ResponseMode: "增量",
			PromptTokens: 100, CandidatesTokens: 200, TotalTokens: 350,
			UpstreamTTFBMs: 300, AttemptTTFBMs: 250, OutputMs: 1000, TotalMs: 1300,
			AntiTruncate: true, ContinuationTriggered: true, ContinuationSegments: 2,
			ToolTransportAudit: `{"rate_limits":2}`,
			UsageAccounting:    UsageAccounting{CachedTokens: 40, ThoughtTokens: 50, CostUSD: &usd1, CostCNY: &cny1},
		},
		// User proj-b: aggregate success on gemini-3.8-flash
		{
			TS: now - 20, ReqID: "r2", UseID: "proj-b", Model: "gemini-3.8-flash",
			Success: true, StatusCode: 200, ResponseMode: "聚合",
			PromptTokens: 50, CandidatesTokens: 100, TotalTokens: 150,
			UpstreamTTFBMs: 500, AttemptTTFBMs: 400, TotalMs: 1500, // 100 tok / 1.0s => 100 TPS
			UsageAccounting: UsageAccounting{CostUSD: &usd2, CostCNY: &cny2},
		},
		// User proj-b: canceled + 429 failure on gemini-4-argon
		{
			TS: now - 30, ReqID: "r3", UseID: "proj-b", Model: "gemini-4-argon",
			Success: false, StatusCode: 499,
			TotalMs: 5000, ToolTransportAudit: `{"rate_limits":5}`,
		},
		// Old record for proj-a outside 7d window
		{
			TS: now - 10*86400, ReqID: "r-old", UseID: "proj-a", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 10, CandidatesTokens: 20, TotalTokens: 30,
			UpstreamTTFBMs: 100, TotalMs: 200,
		},
		// Unrelated & anonymous records that must never leak
		{
			TS: now - 5, ReqID: "r-other", UseID: "stranger-proj", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, UsageAccounting: UsageAccounting{CostUSD: &usd3},
		},
		{
			TS: now - 5, ReqID: "r-anon", UseID: "anonymous", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, UsageAccounting: UsageAccounting{CostUSD: &usd3},
		},
		{
			TS: now - 5, ReqID: "r-empty", UseID: "", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, UsageAccounting: UsageAccounting{CostUSD: &usd3},
		},
	}
	for _, r := range records {
		if err := store.Insert(r); err != nil {
			t.Fatalf("Insert %s: %v", r.ReqID, err)
		}
	}

	// Sanitized empty/anonymous query must return empty summary without scanning other rows
	emptySum, err := store.PublicPersonalStats([]string{"", "anonymous", "  Anonymous  "}, 0)
	if err != nil {
		t.Fatalf("PublicPersonalStats empty: %v", err)
	}
	if emptySum.Requests != 0 || emptySum.CostUSD != nil {
		t.Fatalf("expected zero summary for empty/anonymous query, got %+v", emptySum)
	}

	// 7-day merged query for proj-a + proj-b
	sum7d, err := store.PublicPersonalStats([]string{" proj-a ", "proj-b", "proj-a"}, now-7*86400)
	if err != nil {
		t.Fatalf("PublicPersonalStats 7d: %v", err)
	}
	if sum7d.Requests != 3 || sum7d.Success != 2 || sum7d.Errors != 1 || sum7d.Canceled != 1 {
		t.Fatalf("unexpected counts: %+v", sum7d)
	}
	if sum7d.PromptTokens != 150 || sum7d.OutputTokens != 300 || sum7d.Tokens != 500 || sum7d.CachedTokens != 40 || sum7d.ThoughtTokens != 50 {
		t.Fatalf("unexpected token totals: %+v", sum7d)
	}
	if sum7d.Total429 != 7 || sum7d.MaxSingle429 != 5 || sum7d.MinFirstMs != 300 || sum7d.FastestModel != "gemini-4-argon" {
		t.Fatalf("unexpected pvp stats: %+v", sum7d)
	}
	if sum7d.MaxWaitMs != 5000 || sum7d.TotalWaitMs != 7800 || sum7d.MaxSuccessMs != 1500 || sum7d.TotalSuccessMs != 2800 {
		t.Fatalf("unexpected wait stats: %+v", sum7d)
	}
	if sum7d.AntiTruncateRequests != 1 || sum7d.ContinuationTriggered != 1 || sum7d.ContinuationSegments != 2 {
		t.Fatalf("unexpected anti-truncate/continuation stats: %+v", sum7d)
	}
	if sum7d.MostUsedModel != "gemini-4-argon" {
		t.Fatalf("unexpected MostUsedModel=%q", sum7d.MostUsedModel)
	}
	if sum7d.CostUSD == nil || *sum7d.CostUSD != 1.0 || sum7d.CostCNY == nil || *sum7d.CostCNY != 7.2 {
		t.Fatalf("unexpected costs: usd=%v cny=%v", sum7d.CostUSD, sum7d.CostCNY)
	}
	// Weighted TPS: (200 + 100) * 1000 / (1000 + 1000) = 150.0
	if sum7d.TPSSamples != 2 || sum7d.AvgTPS == nil || *sum7d.AvgTPS != 150 {
		t.Fatalf("unexpected weighted TPS: samples=%d val=%v", sum7d.TPSSamples, sum7d.AvgTPS)
	}
	if len(sum7d.Models) != 2 || sum7d.Models[0].Model != "gemini-4-argon" || sum7d.Models[0].Requests != 2 || sum7d.Models[1].Model != "gemini-3.8-flash" {
		t.Fatalf("unexpected per-model breakdown: %+v", sum7d.Models)
	}

	// All-time query must include r-old
	sumAll, err := store.PublicPersonalStats([]string{"proj-a", "proj-b"}, 0)
	if err != nil {
		t.Fatalf("PublicPersonalStats all: %v", err)
	}
	if sumAll.Requests != 4 || sumAll.Since != 0 {
		t.Fatalf("expected 4 requests all-time with Since=0, got %+v", sumAll)
	}

	// Personal recent page with pagination & time filter
	rows, total, err := store.PublicPersonalRecentPage([]string{"proj-a", "proj-b"}, []string{"request_id", "username", "model", "success"}, now-7*86400, 1, 2)
	if err != nil {
		t.Fatalf("PublicPersonalRecentPage: %v", err)
	}
	if total != 3 || len(rows) != 2 || rows[0]["request_id"] != "r1" || rows[1]["request_id"] != "r2" {
		t.Fatalf("unexpected page 1 rows (total=%d): %+v", total, rows)
	}
	if rows[0]["success"] != true {
		t.Fatalf("expected boolean conversion on success: %+v", rows[0])
	}
}

func TestPublicPlayerStatsSinceEdgeCases(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	now := time.Now().Unix()
	usd5, usd4 := 5.0, 4.0
	cny30, cny36, cny37 := 30.0, 36.0, 37.0
	records := []UsageRecord{
		// player-tie: max_cost_usd=5.0 出现三次，分别 nil / 36 / 37 -> MaxCostCNY 应为 37 且 HasMaxCostCNY=true
		{TS: now, UseID: "player-tie", Model: "gemini-b", Success: true, UpstreamTTFBMs: 200, TotalMs: 1000, UsageAccounting: UsageAccounting{CostUSD: &usd5}},
		{TS: now, UseID: "player-tie", Model: "gemini-a", Success: true, UpstreamTTFBMs: 200, TotalMs: 1500, UsageAccounting: UsageAccounting{CostUSD: &usd5, CostCNY: &cny36}},
		{TS: now, UseID: "player-tie", Model: "", Success: true, UpstreamTTFBMs: 200, TotalMs: 900, UsageAccounting: UsageAccounting{CostUSD: &usd5, CostCNY: &cny37}},
		// player-nocny: max_cost_usd=5.0 但该行无 cost_cny，另一行 cost_usd=4.0 有 cost_cny=30 -> HasCostCNY=true 但 HasMaxCostCNY=false
		{TS: now, UseID: "player-nocny", Model: "gemini-z", Success: true, UpstreamTTFBMs: 300, TotalMs: 1200, UsageAccounting: UsageAccounting{CostUSD: &usd4, CostCNY: &cny30}},
		{TS: now, UseID: "player-nocny", Model: "gemini-z", Success: false, StatusCode: 429, TotalMs: 3000, UsageAccounting: UsageAccounting{CostUSD: &usd5}},
		// fallback identity: useid="" -> api_key_name -> anonymous
		{TS: now, APIKeyName: "key-only", Model: "gemini-k", Success: true, UpstreamTTFBMs: 100, TotalMs: 500},
		{TS: now, Model: "", Success: false, StatusCode: 429, TotalMs: 400},
	}
	if err := s.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	players, err := s.PublicPlayerStatsSince(now - 60)
	if err != nil {
		t.Fatalf("PublicPlayerStatsSince: %v", err)
	}
	byUser := make(map[string]PublicPlayerStats, len(players))
	for _, p := range players {
		byUser[p.RawUser] = p
	}

	tie := byUser["player-tie"]
	if tie.FastestModel != "gemini-a" || tie.MostUsedModel != "gemini-a" || tie.MinFirstMs != 200 {
		t.Fatalf("tie-breaker mismatch: %+v", tie)
	}
	if !tie.HasCostUSD || !tie.HasMaxCostCNY || tie.MaxCostUSD != 5.0 || tie.MaxCostCNY != 37.0 || tie.CostUSD != 15.0 || tie.CostCNY != 73.0 {
		t.Fatalf("tie cost mismatch: %+v", tie)
	}

	nocny := byUser["player-nocny"]
	if !nocny.HasCostUSD || !nocny.HasCostCNY || nocny.HasMaxCostCNY || nocny.MaxCostUSD != 5.0 || nocny.MaxCostCNY != 0 {
		t.Fatalf("nocny max cost mismatch: %+v", nocny)
	}
	if nocny.Total429 != 1 || nocny.MaxSingle429 != 1 || nocny.MaxWaitMs != 3000 {
		t.Fatalf("nocny 429/wait mismatch: %+v", nocny)
	}

	if _, ok := byUser["key-only"]; !ok {
		t.Fatalf("missing api_key_name fallback identity: %+v", byUser)
	}
	anon, ok := byUser["anonymous"]
	if !ok || anon.Total429 != 1 || anon.MostUsedModel != "" || anon.FastestModel != "" {
		t.Fatalf("unexpected anonymous stats: %+v", anon)
	}
}

func TestUsageLogPersonalDirectMigrationAndPublicIsolation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy_upgrade.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// 创建不含 is_personal 列的初始 usage_log 并预置 1 条公开记录。
	if _, err := rawDB.Exec(`
		CREATE TABLE usage_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts INTEGER NOT NULL,
			model TEXT NOT NULL DEFAULT '',
			family TEXT NOT NULL DEFAULT '',
			api_key_name TEXT NOT NULL DEFAULT '',
			node_name TEXT NOT NULL DEFAULT '',
			success INTEGER NOT NULL DEFAULT 0,
			status_code INTEGER NOT NULL DEFAULT 0,
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			candidates_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			total_ms INTEGER NOT NULL DEFAULT 0,
			ttfb_ms INTEGER NOT NULL DEFAULT 0,
			output_ms INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO usage_log (ts, model, api_key_name, success, status_code, total_tokens, total_ms)
		VALUES (1700003600, 'gemini-legacy', 'legacy-pub', 1, 200, 42, 800);
	`); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	_ = rawDB.Close()

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated db: %v", err)
	}
	defer database.Close()

	var pubIdxCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_usage_log_public_ts'`).Scan(&pubIdxCount); err != nil || pubIdxCount != 1 {
		t.Fatalf("expected idx_usage_log_public_ts index after migration, count=%d err=%v", pubIdxCount, err)
	}

	store := NewUsageStore(database)
	usd := 9.9
	if err := store.Insert(UsageRecord{
		TS:               1700003610,
		ReqID:            "pers-1",
		UseID:            "my-personal-id",
		APIKeyName:       "my-sk",
		Model:            "gemini-4-argon",
		Success:          true,
		StatusCode:       200,
		PromptTokens:     500,
		CandidatesTokens: 500,
		TotalTokens:      1000,
		TotalMs:          2000,
		UpstreamTTFBMs:   300,
		PersonalDirect:   true,
		UsageAccounting:  UsageAccounting{CostUSD: &usd},
	}); err != nil {
		t.Fatalf("Insert personal record: %v", err)
	}

	// 1. 管理员后台 History() 与 Aggregate() 均完整可见（共 2 条，1 条 PersonalDirect=true，1 条默认 false）
	hist, err := store.History(1, 10)
	if err != nil || hist.Total != 2 || len(hist.Items) != 2 || !hist.Items[0].PersonalDirect || hist.Items[1].PersonalDirect {
		t.Fatalf("admin History mismatch: %+v err=%v", hist, err)
	}
	agg, err := store.Aggregate(1700000000, 1700010000)
	if err != nil || agg.Requests != 2 || agg.TotalTokens != 1042 {
		t.Fatalf("admin Aggregate mismatch: %+v err=%v", agg, err)
	}

	// 2. 全部公开查询 SQL 100% 过滤掉 is_personal=1，仅保留存量 is_personal=0 记录
	pubRows, pubTotal, err := store.PublicRecentPage([]string{"model", "total_tokens"}, 1700000000, 1, 10)
	if err != nil || pubTotal != 1 || len(pubRows) != 1 || pubRows[0]["model"] != "gemini-legacy" {
		t.Fatalf("PublicRecentPage leaked personal row: total=%d rows=%+v err=%v", pubTotal, pubRows, err)
	}
	hourly, err := store.PublicHourlySuccessWindow(1700003600, 1)
	if err != nil || len(hourly) != 1 || hourly[0].Requests != 1 || hourly[0].Success != 1 {
		t.Fatalf("PublicHourlySuccessWindow leaked personal row: %+v err=%v", hourly, err)
	}
	pubSum, err := store.PublicSummarySince(1700000000)
	if err != nil || pubSum.Requests != 1 || pubSum.Tokens != 42 || pubSum.CostUSD != nil {
		t.Fatalf("PublicSummarySince leaked personal row: %+v err=%v", pubSum, err)
	}
	players, err := store.PublicPlayerStatsSince(1700000000)
	if err != nil || len(players) != 1 || players[0].RawUser != "legacy-pub" {
		t.Fatalf("PublicPlayerStatsSince leaked personal player: %+v err=%v", players, err)
	}
	pStats, err := store.PublicPersonalStats([]string{"my-personal-id"}, 0)
	if err != nil || pStats.Requests != 0 {
		t.Fatalf("PublicPersonalStats leaked personal row: %+v err=%v", pStats, err)
	}
	pPage, pTot, err := store.PublicPersonalRecentPage([]string{"my-personal-id"}, []string{"model"}, 0, 1, 10)
	if err != nil || pTot != 0 || len(pPage) != 0 {
		t.Fatalf("PublicPersonalRecentPage leaked personal row: tot=%d rows=%+v err=%v", pTot, pPage, err)
	}
}

func TestPublicYesterdayWindowSummaryAndPersonalUpperBound(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	const dayStart int64 = 1_760_000_000
	yesterdayStart := dayStart - 86400
	usdY1, cnyY1 := 1.25, 9.0
	usdToday, usdOlder, usdPersonal := 8.0, 4.0, 99.0

	records := []UsageRecord{
		// 前日记录（ts == yesterdayStart - 1）：不得计入昨日
		{
			TS: yesterdayStart - 1, ReqID: "before-y", UseID: "proj-y", Model: "gemini-old",
			Success: true, StatusCode: 200, PromptTokens: 11, CandidatesTokens: 22, TotalTokens: 33,
			UpstreamTTFBMs: 100, TotalMs: 600, UsageAccounting: UsageAccounting{CostUSD: &usdOlder},
		},
		// 昨日左边界记录（ts == yesterdayStart）：必须计入昨日
		{
			TS: yesterdayStart, ReqID: "y-open", UseID: "proj-y", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, ResponseMode: "聚合",
			PromptTokens: 100, CandidatesTokens: 200, TotalTokens: 300,
			UpstreamTTFBMs: 400, AttemptTTFBMs: 300, TotalMs: 1400,
			UsageAccounting: UsageAccounting{CachedTokens: 20, ThoughtTokens: 30, CostUSD: &usdY1, CostCNY: &cnyY1},
		},
		// 昨日右边界前 1 秒取消记录（ts == dayStart - 1）：必须计入昨日
		{
			TS: dayStart - 1, ReqID: "y-cancel", UseID: "proj-y", Model: "gemini-3.8-flash",
			Success: false, StatusCode: 499, TotalMs: 600,
			ToolTransportAudit: `{"rate_limits":3}`,
		},
		// 昨日个人直连记录（is_personal = 1）：绝不混入任何公开/个人大厅统计
		{
			TS: dayStart - 500, ReqID: "y-personal", UseID: "proj-y", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 999, CandidatesTokens: 999, TotalTokens: 1998,
			TotalMs: 1000, PersonalDirect: true, UsageAccounting: UsageAccounting{CostUSD: &usdPersonal},
		},
		// 今日左边界记录（ts == dayStart）：只属今日，绝不计入昨日
		{
			TS: dayStart, ReqID: "today-open", UseID: "proj-y", Model: "gemini-today",
			Success: true, StatusCode: 200, PromptTokens: 50, CandidatesTokens: 60, TotalTokens: 110,
			UpstreamTTFBMs: 200, TotalMs: 700, UsageAccounting: UsageAccounting{CostUSD: &usdToday},
		},
	}
	if err := store.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	ySum, err := store.PublicSummaryBetween(yesterdayStart, dayStart)
	if err != nil {
		t.Fatalf("PublicSummaryBetween: %v", err)
	}
	if ySum.Since != yesterdayStart*1000 || ySum.Requests != 2 || ySum.Success != 1 || ySum.Errors != 1 || ySum.Canceled != 1 {
		t.Fatalf("unexpected yesterday public summary counts: %+v", ySum)
	}
	if ySum.PromptTokens != 100 || ySum.OutputTokens != 200 || ySum.Tokens != 300 || ySum.CachedTokens != 20 {
		t.Fatalf("unexpected yesterday token totals: %+v", ySum)
	}
	if ySum.CostUSD == nil || *ySum.CostUSD != 1.25 || ySum.CostCNY == nil || *ySum.CostCNY != 9.0 {
		t.Fatalf("unexpected yesterday cost totals: usd=%v cny=%v", ySum.CostUSD, ySum.CostCNY)
	}
	if ySum.TPSSamples != 1 || ySum.AvgTPS == nil || *ySum.AvgTPS != 200 {
		t.Fatalf("unexpected yesterday TPS: samples=%d avg=%v", ySum.TPSSamples, ySum.AvgTPS)
	}

	pYesterday, err := store.PublicPersonalStatsBetween([]string{"proj-y"}, yesterdayStart, dayStart)
	if err != nil {
		t.Fatalf("PublicPersonalStatsBetween: %v", err)
	}
	if pYesterday.Since != yesterdayStart*1000 || pYesterday.Requests != 2 || pYesterday.Success != 1 || pYesterday.Canceled != 1 || pYesterday.Total429 != 3 {
		t.Fatalf("unexpected personal yesterday summary: %+v", pYesterday)
	}
	if len(pYesterday.Models) != 2 || pYesterday.Models[0].Model != "gemini-3.8-flash" || pYesterday.Models[1].Model != "gemini-4-argon" {
		t.Fatalf("unexpected personal yesterday models: %+v", pYesterday.Models)
	}

	rows, total, err := store.PublicPersonalRecentPageBetween([]string{"proj-y"}, []string{"request_id", "model"}, yesterdayStart, dayStart, 1, 10)
	if err != nil {
		t.Fatalf("PublicPersonalRecentPageBetween: %v", err)
	}
	if total != 2 || len(rows) != 2 || rows[0]["request_id"] != "y-cancel" || rows[1]["request_id"] != "y-open" {
		t.Fatalf("unexpected personal yesterday rows (total=%d): %+v", total, rows)
	}
}
