package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIdentitySearchExpansionAndQueryByIdentity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "identity_trace.db")
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	// 确认两个索引存在。
	for _, idx := range []string{"idx_usage_log_useid_ts", "idx_usage_log_discord_ts"} {
		var cnt int
		if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("missing index %s: count=%d err=%v", idx, cnt, err)
		}
	}

	store := NewUsageStore(database)
	ctx := context.Background()

	// 构造昵称与 Discord 用户及双向关联数据。
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-alpha-01", "星河骑士", "dc-1001"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-beta-02", "Alpha_Tester", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-gamma-03", "夜猫子", "dc-1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: "dc-1001", Username: "star_knight", GlobalName: "StarKnight", GuildNick: "星河大队长", VerifiedAt: 1760000000,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: "dc-2002", Username: "luna_dev", GlobalName: "Luna", GuildNick: "月影", VerifiedAt: 1760000100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchDiscordUserActivity(ctx, "dc-1001", []string{"proj-alpha-01", "proj-used-only"}, 1760000200); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchDiscordUserActivity(ctx, "dc-2002", []string{"proj-alpha-01"}, 1760000250); err != nil {
		t.Fatal(err)
	}

	// 1. SearchProjectNicknames（大小写不敏感 + 空关键词安全 + LIKE 特殊字符转义）。
	if empty, err := store.SearchProjectNicknames(ctx, "   ", 10); err != nil || len(empty) != 0 {
		t.Fatalf("empty keyword expected 0 results: %+v err=%v", empty, err)
	}
	nickHits, err := store.SearchProjectNicknames(ctx, "alpha", 10)
	if err != nil || len(nickHits) != 2 {
		t.Fatalf("SearchProjectNicknames(alpha) = %+v err=%v, want 2", nickHits, err)
	}
	escHits, err := store.SearchProjectNicknames(ctx, "Alpha_T", 10)
	if err != nil || len(escHits) != 1 || escHits[0].ProjectID != "proj-beta-02" {
		t.Fatalf("SearchProjectNicknames(Alpha_T) = %+v err=%v", escHits, err)
	}

	// 2. SearchDiscordUsersByKeyword（覆盖 guild_nick / global_name / username / discord_user_id）。
	for _, kw := range []string{"星河大队长", "starknight", "STAR_KNIGHT", "dc-1001"} {
		users, err := store.SearchDiscordUsersByKeyword(ctx, kw, 10)
		if err != nil || len(users) != 1 || users[0].DiscordUserID != "dc-1001" {
			t.Fatalf("SearchDiscordUsersByKeyword(%q) = %+v err=%v", kw, users, err)
		}
	}

	// 3. ListProjectsByDiscordUserIDs & ListDiscordUsersByProjectIDs 双向展开合并。
	projMap, err := store.ListProjectsByDiscordUserIDs(ctx, []string{"dc-1001", "dc-1001", ""})
	if err != nil {
		t.Fatal(err)
	}
	gotProjs := projMap["dc-1001"]
	slices.Sort(gotProjs)
	if !slices.Equal(gotProjs, []string{"proj-alpha-01", "proj-gamma-03", "proj-used-only"}) {
		t.Fatalf("ListProjectsByDiscordUserIDs(dc-1001) = %v", gotProjs)
	}
	userMap, err := store.ListDiscordUsersByProjectIDs(ctx, []string{"proj-alpha-01", "proj-gamma-03", "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	alphaUsers := userMap["proj-alpha-01"]
	slices.Sort(alphaUsers)
	if !slices.Equal(alphaUsers, []string{"dc-1001", "dc-2002"}) {
		t.Fatalf("ListDiscordUsersByProjectIDs(proj-alpha-01) = %v", alphaUsers)
	}
	if !slices.Equal(userMap["proj-gamma-03"], []string{"dc-1001"}) {
		t.Fatalf("ListDiscordUsersByProjectIDs(proj-gamma-03) = %v", userMap["proj-gamma-03"])
	}

	// 4. QueryByIdentity 空切片安全 + OR 检索 + 指标聚合 + onlyFailed + 分页 + RecentIPs。
	recs, tot, sum, err := store.QueryByIdentity(ctx, nil, []string{"  "}, false, 10, 0)
	if err != nil || tot != 0 || len(recs) != 0 || sum.Total != 0 || sum.RecentIPs == nil {
		t.Fatalf("empty QueryByIdentity mismatch: recs=%v tot=%d sum=%+v err=%v", recs, tot, sum, err)
	}

	const t0 int64 = 1760001000
	batch := []UsageRecord{
		{TS: t0 + 1, ReqID: "id-1", UseID: "proj-alpha-01", Model: "gemini-4", Success: true, StatusCode: 200, ClientIP: "198.51.100.1", RateLimits: 2},
		{TS: t0 + 2, ReqID: "id-2", UseID: "proj-alpha-01", Model: "gemini-4", Success: false, StatusCode: 499, ClientIP: "198.51.100.2"},
		{TS: t0 + 3, ReqID: "id-3", UseID: "proj-other", DiscordUserID: "dc-1001", Model: "gemini-4", Success: false, StatusCode: 502, ClientIP: "198.51.100.1", RateLimits: 3},
		{TS: t0 + 4, ReqID: "id-4", UseID: "proj-alpha-01", DiscordUserID: "dc-1001", Model: "gemini-4", Success: false, StatusCode: 400, ClientIP: "198.51.100.3", LocalIntercept: true, ErrorReason: "请求体格式无效"},
		{TS: t0 + 5, ReqID: "id-stranger", UseID: "proj-stranger", DiscordUserID: "dc-9999", Model: "gemini-4", Success: true, StatusCode: 200, ClientIP: "203.0.113.9"},
	}
	if err := store.InsertBatch(batch); err != nil {
		t.Fatal(err)
	}

	recs, tot, sum, err = store.QueryByIdentity(ctx, []string{"proj-alpha-01"}, []string{"dc-1001"}, false, 2, 0)
	if err != nil {
		t.Fatalf("QueryByIdentity: %v", err)
	}
	if tot != 4 || len(recs) != 2 || recs[0].ReqID != "id-4" || !recs[0].LocalIntercept || recs[1].ReqID != "id-3" {
		t.Fatalf("QueryByIdentity page1 mismatch: tot=%d recs=%+v", tot, recs)
	}
	if sum.Total != 4 || sum.Success != 1 || sum.Errors != 2 || sum.Canceled != 1 || sum.Intercepted != 1 || sum.Total429 != 5 {
		t.Fatalf("QueryByIdentity summary mismatch: %+v", sum)
	}
	// RecentIPs 应按最近时间倒序去重：.3(t0+4), .1(t0+3), .2(t0+2)。
	if !slices.Equal(sum.RecentIPs, []string{"198.51.100.3", "198.51.100.1", "198.51.100.2"}) {
		t.Fatalf("RecentIPs order mismatch: %v", sum.RecentIPs)
	}

	// onlyFailed=true 仅返回失败与拦截记录（3 条），但 summary 仍汇总全部 4 条。
	failRecs, failTot, failSum, err := store.QueryByIdentity(ctx, []string{"proj-alpha-01"}, []string{"dc-1001"}, true, 10, 0)
	if err != nil || failTot != 3 || len(failRecs) != 3 || failSum.Total != 4 || failSum.Success != 1 {
		t.Fatalf("QueryByIdentity onlyFailed mismatch: tot=%d len=%d sum=%+v err=%v", failTot, len(failRecs), failSum, err)
	}
}

func TestLocalInterceptMigrationAndPublicStatsIsolation(t *testing.T) {
	// 1. 验证旧表迁移自动补齐 local_intercept 列并保持存量为 0。
	dbPath := filepath.Join(t.TempDir(), "local_intercept_mig.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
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
		INSERT INTO usage_log (ts, model, success, status_code, total_tokens, total_ms) VALUES (1760003600, 'gemini-old', 1, 200, 100, 1000);
	`); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	_ = rawDB.Close()

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated db: %v", err)
	}
	defer func() { _ = database.Close() }()

	store := NewUsageStore(database)
	const hour0 int64 = 1760004000 // 整点
	usdOK, cnyOK := 1.0, 7.0
	usdBad, cnyBad := 99.0, 700.0
	if err := store.InsertBatch([]UsageRecord{
		{
			TS: hour0 + 10, ReqID: "pub-ok", UseID: "proj-1", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, ResponseMode: "增量",
			PromptTokens: 100, CandidatesTokens: 200, TotalTokens: 300,
			UpstreamTTFBMs: 200, AttemptTTFBMs: 150, OutputMs: 1000, TotalMs: 1200,
			UsageAccounting: UsageAccounting{CachedTokens: 20, CostUSD: &usdOK, CostCNY: &cnyOK},
		},
		{
			TS: hour0 + 20, ReqID: "pub-cancel", UseID: "proj-1", Model: "gemini-4-argon",
			Success: false, StatusCode: 499, TotalMs: 800,
		},
		{
			TS: hour0 + 30, ReqID: "pub-intercept-1", UseID: "proj-1", Model: "gemini-4-argon",
			Success: false, StatusCode: 400, LocalIntercept: true, ErrorReason: "无效参数",
			PromptTokens: 500, CandidatesTokens: 500, TotalTokens: 1000, TotalMs: 5000,
			RateLimits: 9, UsageAccounting: UsageAccounting{CostUSD: &usdBad, CostCNY: &cnyBad},
		},
		{
			TS: hour0 + 40, ReqID: "pub-intercept-only-model", UseID: "proj-1", Model: "gemini-invalid",
			Success: false, StatusCode: 403, LocalIntercept: true, ErrorReason: "项目数超限",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. PublicSummarySince 严格剔除 local_intercept=1，单独统计 Intercepted=2。
	sum, err := store.PublicSummarySince(hour0)
	if err != nil {
		t.Fatalf("PublicSummarySince: %v", err)
	}
	if sum.Requests != 2 || sum.Success != 1 || sum.Errors != 1 || sum.Canceled != 1 || sum.Intercepted != 2 {
		t.Fatalf("PublicSummarySince counts mismatch: %+v", sum)
	}
	if sum.Tokens != 300 || sum.CostUSD == nil || *sum.CostUSD != 1.0 || sum.CostCNY == nil || *sum.CostCNY != 7.0 || sum.AvgTotalMs != 1000 {
		t.Fatalf("local_intercept polluted PublicSummarySince tokens/cost/latency: %+v", sum)
	}

	// 3. PublicHourlySuccessWindow 排除 local_intercept=1，且 JSON 包含 canceled。
	hourly, err := store.PublicHourlySuccessWindow(hour0, 1)
	if err != nil || len(hourly) != 1 {
		t.Fatalf("PublicHourlySuccessWindow: %+v err=%v", hourly, err)
	}
	if hourly[0].Requests != 2 || hourly[0].Success != 1 || hourly[0].Canceled != 1 {
		t.Fatalf("hourly bucket polluted by local_intercept: %+v", hourly[0])
	}
	hb, _ := json.Marshal(hourly[0])
	if !strings.Contains(string(hb), `"canceled":1`) {
		t.Fatalf("PublicHourlySuccessPoint JSON missing canceled: %s", string(hb))
	}

	// 4. PublicPlayerStatsSince 排除 local_intercept=1。
	players, err := store.PublicPlayerStatsSince(hour0)
	if err != nil || len(players) != 1 {
		t.Fatalf("PublicPlayerStatsSince: %+v err=%v", players, err)
	}
	if players[0].Requests != 2 || players[0].Success != 1 || players[0].Total429 != 0 || players[0].CostUSD != 1.0 {
		t.Fatalf("PublicPlayerStatsSince polluted by local_intercept: %+v", players[0])
	}

	// 5. PublicPersonalStats 隔离口径并聚合 summary.Intercepted 与 models[*].Intercepted/Canceled。
	personal, err := store.PublicPersonalStats([]string{"proj-1"}, hour0)
	if err != nil {
		t.Fatalf("PublicPersonalStats: %v", err)
	}
	if personal.Requests != 2 || personal.Success != 1 || personal.Errors != 1 || personal.Canceled != 1 || personal.Intercepted != 2 {
		t.Fatalf("PublicPersonalStats counts mismatch: %+v", personal)
	}
	if personal.Tokens != 300 || personal.Total429 != 0 || personal.CostUSD == nil || *personal.CostUSD != 1.0 || personal.MostUsedModel != "gemini-4-argon" {
		t.Fatalf("PublicPersonalStats metrics polluted: %+v", personal)
	}
	if len(personal.Models) != 2 {
		t.Fatalf("expected 2 models in personal stats, got %+v", personal.Models)
	}
	if personal.Models[0].Model != "gemini-4-argon" || personal.Models[0].Requests != 2 || personal.Models[0].Canceled != 1 || personal.Models[0].Intercepted != 1 {
		t.Fatalf("model[0] mismatch: %+v", personal.Models[0])
	}
	if personal.Models[1].Model != "gemini-invalid" || personal.Models[1].Requests != 0 || personal.Models[1].Intercepted != 1 {
		t.Fatalf("model[1] mismatch: %+v", personal.Models[1])
	}

	// 6. PublicRecent 保留 local_intercept=1，且 local_intercept=true、result/raw_status="请求非法"（绝不含「本地拦截」）。
	recent, err := store.PublicRecent([]string{"request_id", "local_intercept", "result", "raw_status"})
	if err != nil {
		t.Fatalf("PublicRecent: %v", err)
	}
	if len(recent) < 4 {
		t.Fatalf("expected at least 4 recent rows, got %d", len(recent))
	}
	for _, row := range recent {
		if reqID, _ := row["request_id"].(string); strings.HasPrefix(reqID, "pub-intercept") {
			if li, ok := row["local_intercept"].(bool); !ok || !li {
				t.Fatalf("expected local_intercept=true for %s, got %#v", reqID, row["local_intercept"])
			}
			if row["result"] != "请求非法" || row["raw_status"] != "请求非法" {
				t.Fatalf("expected 请求非法 for %s, got result=%v raw_status=%v", reqID, row["result"], row["raw_status"])
			}
		}
		for _, k := range []string{"result", "raw_status"} {
			if s, _ := row[k].(string); strings.Contains(s, "本地拦截") {
				t.Fatalf("forbidden copy found in %s: %q", k, s)
			}
		}
	}

	// 7. History 同步读出 LocalIntercept 字段。
	hist, err := store.History(1, 10)
	if err != nil || len(hist.Items) < 4 {
		t.Fatalf("History: len=%d err=%v", len(hist.Items), err)
	}
	if !hist.Items[0].LocalIntercept || hist.Items[0].ReqID != "pub-intercept-only-model" {
		t.Fatalf("History[0] LocalIntercept mismatch: %+v", hist.Items[0])
	}
}
