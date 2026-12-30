package db

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestGatewayBlockEvents_SchemaFoldFilterPruneClearAndCap(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "blocks.db")
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	// 验证表与 3 个索引均已创建。
	for _, idx := range []string{"idx_gateway_blocks_ts", "idx_gateway_blocks_cat_ts", "idx_gateway_blocks_ip_ts"} {
		var cnt int
		if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("missing index %s: count=%d err=%v", idx, cnt, err)
		}
	}

	store := NewUsageStore(database)
	ctx := context.Background()
	const baseTS int64 = 1760000000

	// 1. 60 秒窗口内同键原地折叠累加 hit_count 与 last_ts。
	if err := store.UpsertGatewayBlockEvent(ctx, GatewayBlockEvent{
		TS: baseTS, LastTS: baseTS, Category: GatewayBlockCatAuth, ErrorCode: "invalid_key",
		StatusCode: 401, Method: "POST", Path: "/express/v1/chat/completions",
		ClientIP: "198.51.100.10", Summary: "无效密钥", HitCount: 1,
	}, 60); err != nil {
		t.Fatalf("Upsert 1: %v", err)
	}
	if err := store.UpsertGatewayBlockEvent(ctx, GatewayBlockEvent{
		TS: baseTS + 25, LastTS: baseTS + 25, Category: GatewayBlockCatAuth, ErrorCode: "invalid_key",
		StatusCode: 401, Method: "POST", Path: "/express/v1/chat/completions",
		ClientIP: "198.51.100.10", Summary: "无效密钥", HitCount: 2,
	}, 60); err != nil {
		t.Fatalf("Upsert 2 (fold): %v", err)
	}
	// 超出 60 秒窗口则拆为新行。
	if err := store.UpsertGatewayBlockEvent(ctx, GatewayBlockEvent{
		TS: baseTS + 120, LastTS: baseTS + 120, Category: GatewayBlockCatAuth, ErrorCode: "invalid_key",
		StatusCode: 401, Method: "POST", Path: "/express/v1/chat/completions",
		ClientIP: "198.51.100.10", Summary: "无效密钥（新窗）", HitCount: 1,
	}, 60); err != nil {
		t.Fatalf("Upsert 3 (new window): %v", err)
	}
	// 写入其它分类与 noise。
	for _, ev := range []GatewayBlockEvent{
		{TS: baseTS + 10, Category: GatewayBlockCatDiscord, ErrorCode: "discord_expired", StatusCode: 401, Method: "POST", Path: "/express", ClientIP: "198.51.100.11", Summary: "通行证过期"},
		{TS: baseTS + 20, Category: GatewayBlockCatIPBlacklist, ErrorCode: "ip_blocked", StatusCode: 403, Method: "GET", Path: "/status", ClientIP: "203.0.113.5", Summary: "命中黑名单"},
		{TS: baseTS + 30, Category: GatewayBlockCatProbe, ErrorCode: "probe_blocked", StatusCode: 403, Method: "GET", Path: "/v1/dashboard/billing/usage", ClientIP: "203.0.113.6", Summary: "查额度探测"},
		{TS: baseTS + 40, Category: GatewayBlockCatRateLimit, ErrorCode: "max_concurrent", StatusCode: 429, Method: "POST", Path: "/express", ClientIP: "203.0.113.7", Summary: "全局并发限流"},
		{TS: baseTS + 50, Category: GatewayBlockCatNoise, ErrorCode: "not_found", StatusCode: 404, Method: "GET", Path: "/favicon.ico", ClientIP: "203.0.113.8", Summary: "路径不存在"},
	} {
		if err := store.UpsertGatewayBlockEvent(ctx, ev, 60); err != nil {
			t.Fatalf("Upsert %s: %v", ev.Category, err)
		}
	}

	// 2. 默认查询排除 noise，但 counts 应包含全部 6 分类真实条数。
	res, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{})
	if err != nil {
		t.Fatalf("List default: %v", err)
	}
	if res.Total != 6 || len(res.Items) != 6 {
		t.Fatalf("default list total=%d len=%d, want 6 (excluding noise)", res.Total, len(res.Items))
	}
	if res.Counts[GatewayBlockCatAuth] != 2 || res.Counts[GatewayBlockCatNoise] != 1 ||
		res.Counts[GatewayBlockCatDiscord] != 1 || res.Counts[GatewayBlockCatIPBlacklist] != 1 ||
		res.Counts[GatewayBlockCatProbe] != 1 || res.Counts[GatewayBlockCatRateLimit] != 1 {
		t.Fatalf("unexpected counts: %+v", res.Counts)
	}
	// 验证折叠行 hit_count == 3 且 ts=baseTS, last_ts=baseTS+25。
	authRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{Category: GatewayBlockCatAuth})
	if err != nil || authRes.Total != 2 {
		t.Fatalf("auth list: total=%d err=%v", authRes.Total, err)
	}
	if authRes.Items[0].LastTS != baseTS+120 || authRes.Items[0].HitCount != 1 {
		t.Fatalf("newest auth item mismatch: %+v", authRes.Items[0])
	}
	if authRes.Items[1].TS != baseTS || authRes.Items[1].LastTS != baseTS+25 || authRes.Items[1].HitCount != 3 {
		t.Fatalf("folded auth item mismatch: %+v", authRes.Items[1])
	}

	// IncludeNoise=true 与关键词 / IP 筛选。
	allRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IncludeNoise: true})
	if err != nil || allRes.Total != 7 {
		t.Fatalf("include_noise list total=%d err=%v, want 7", allRes.Total, err)
	}
	kwRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IncludeNoise: true, Keyword: "favicon"})
	if err != nil || kwRes.Total != 1 || kwRes.Items[0].Category != GatewayBlockCatNoise {
		t.Fatalf("keyword list mismatch: %+v err=%v", kwRes, err)
	}
	ipRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IP: "203.0.113.6"})
	if err != nil || ipRes.Total != 1 || ipRes.Items[0].Category != GatewayBlockCatProbe {
		t.Fatalf("ip list mismatch: %+v err=%v", ipRes, err)
	}

	// 3. PruneGatewayBlockEvents 分别清理高价值与 noise。
	deleted, err := store.PruneGatewayBlockEvents(ctx, baseTS+26, baseTS+51)
	if err != nil {
		t.Fatalf("PruneGatewayBlockEvents: %v", err)
	}
	// 高价值清理掉 baseTS+25(folded auth), +10(discord), +20(ip_blacklist) 共 3 条；noise 清理掉 +50 共 1 条。
	if deleted != 4 {
		t.Fatalf("PruneGatewayBlockEvents deleted=%d, want 4", deleted)
	}
	afterPrune, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IncludeNoise: true})
	if err != nil || afterPrune.Total != 3 {
		t.Fatalf("after prune total=%d err=%v, want 3", afterPrune.Total, err)
	}

	// 4. ClearGatewayBlockEvents 按分类与全量清空。
	clearedProbe, err := store.ClearGatewayBlockEvents(ctx, GatewayBlockCatProbe)
	if err != nil || clearedProbe != 1 {
		t.Fatalf("ClearGatewayBlockEvents(probe) = %d err=%v, want 1", clearedProbe, err)
	}
	clearedAll, err := store.ClearGatewayBlockEvents(ctx, "")
	if err != nil || clearedAll != 2 {
		t.Fatalf("ClearGatewayBlockEvents(all) = %d err=%v, want 2", clearedAll, err)
	}

	// 5. 条数硬顶验证：写入 5005 条 noise 后再 Upsert 1 条，应精确裁剪为 5000 条且保留最新。
	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO gateway_block_events (ts, last_ts, category, error_code, status_code, method, path, client_ip, summary, hit_count) VALUES (?, ?, 'noise', 'not_found', 404, 'GET', ?, '198.51.100.99', 'noise', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5005; i++ {
		if _, err := stmt.Exec(baseTS+int64(i), baseTS+int64(i), fmt.Sprintf("/n/%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGatewayBlockEvent(ctx, GatewayBlockEvent{
		TS: baseTS + 6000, LastTS: baseTS + 6000, Category: GatewayBlockCatNoise,
		ErrorCode: "not_found", StatusCode: 404, Method: "GET", Path: "/n/newest", ClientIP: "198.51.100.99",
	}, 60); err != nil {
		t.Fatalf("Upsert over cap: %v", err)
	}
	capRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{Category: GatewayBlockCatNoise, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if capRes.Total != gatewayBlockMaxNoiseRows {
		t.Fatalf("noise cap total=%d, want %d", capRes.Total, gatewayBlockMaxNoiseRows)
	}
	if len(capRes.Items) == 0 || capRes.Items[0].Path != "/n/newest" {
		t.Fatalf("newest noise row lost after cap trim: %+v", capRes.Items)
	}
}
