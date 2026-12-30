package db

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestTraceIndexesAndQueryTraceUsage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trace_usage.db")
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	// 1. 验证新增 3 个索引已创建。
	for _, idx := range []string{
		"idx_usage_log_client_ip_ts",
		"idx_discord_auth_events_ip_ts",
		"idx_discord_auth_events_uid_ts",
	} {
		var cnt int
		if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("missing index %s: count=%d err=%v", idx, cnt, err)
		}
	}

	store := NewUsageStore(database)
	ctx := context.Background()
	const t0 int64 = 1765000000

	records := []UsageRecord{
		// 198.51.100.1 成功，节点 JP-Tokyo-01，首字 300ms
		{
			TS: t0 + 10, ReqID: "tr-1", UseID: "proj-a", DiscordUserID: "dc-1", ClientIP: "198.51.100.1",
			NodeName: "JP-Tokyo-01", NodeURI: "vless://jp-01.example", Model: "gemini-2.5-pro", RequestedModel: "抗截断-gemini-2.5-pro",
			Success: true, StatusCode: 200, UpstreamTTFBMs: 300, RateLimits: 1,
		},
		// 198.51.100.1 上游失败 502，节点 JP-Tokyo-01，首字 500ms
		{
			TS: t0 + 20, ReqID: "tr-2", UseID: "proj-a", DiscordUserID: "dc-1", ClientIP: "198.51.100.1",
			NodeName: "JP-Tokyo-01", NodeURI: "vless://jp-01.example", Model: "gemini-2.5-pro",
			Success: false, StatusCode: 502, ErrorReason: "upstream gateway timeout", UpstreamTTFBMs: 500, RateLimits: 2,
		},
		// 198.51.100.10 取消 499（同 /24 但不同单 IP，验证单 IP 不误匹配前缀）
		{
			TS: t0 + 30, ReqID: "tr-3", UseID: "proj-b", DiscordUserID: "dc-2", ClientIP: "198.51.100.10",
			NodeName: "US-West-02", NodeURI: "trojan://us-02.example", Model: "gemini-2.5-flash",
			Success: false, StatusCode: 499, ErrorReason: "client canceled",
		},
		// 198.51.100.10 本地拦截 400（不计入 AvgFirstMs / Errors）
		{
			TS: t0 + 40, ReqID: "tr-4", UseID: "proj-b", DiscordUserID: "dc-2", ClientIP: "198.51.100.10",
			Model: "gemini-2.5-flash", Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "invalid payload schema",
			UpstreamTTFBMs: 9999, RateLimits: 9,
		},
		// 网段外 IPv4：203.0.113.5 成功
		{
			TS: t0 + 50, ReqID: "tr-5", UseID: "proj-c", DiscordUserID: "dc-3", ClientIP: "203.0.113.5",
			NodeName: "SG-01", NodeURI: "vless://sg-01.example", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, UpstreamTTFBMs: 200,
		},
		// IPv6：2001:db8:abcd::1 限流 429
		{
			TS: t0 + 60, ReqID: "tr-6", UseID: "proj-v6", DiscordUserID: "dc-v6", ClientIP: "2001:db8:abcd::1",
			NodeName: "JP-Tokyo-01", NodeURI: "vless://jp-01.example", Model: "gemini-4-argon",
			Success: false, StatusCode: 429, ErrorReason: "RESOURCE_EXHAUSTED", UpstreamTTFBMs: 100,
		},
	}
	if err := store.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 2. 单 IPv4 精确查询（兼容 ::ffff: 映射输入），不得误命中 198.51.100.10。
	recs, tot, sum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{ClientIP: "::ffff:198.51.100.1"})
	if err != nil {
		t.Fatalf("QueryTraceUsage single IPv4: %v", err)
	}
	if tot != 2 || len(recs) != 2 || sum.Total != 2 || sum.Success != 1 || sum.Errors != 1 || sum.Total429 != 3 || sum.AvgFirstMs != 400 {
		t.Fatalf("single IPv4 mismatch: tot=%d recs=%d sum=%+v", tot, len(recs), sum)
	}
	if !slices.Equal(sum.RecentIPs, []string{"198.51.100.1"}) ||
		!slices.Equal(sum.AssociatedProjects, []string{"proj-a"}) ||
		!slices.Equal(sum.AssociatedUsers, []string{"dc-1"}) {
		t.Fatalf("single IPv4 associations mismatch: %+v", sum)
	}

	// 3. 单 IPv6 精确查询（未压缩写法匹配压缩存储）。
	v6Recs, v6Tot, v6Sum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{ClientIP: "2001:0db8:abcd:0000::1"})
	if err != nil || v6Tot != 1 || len(v6Recs) != 1 || v6Recs[0].ReqID != "tr-6" || v6Sum.Total429 != 1 {
		t.Fatalf("single IPv6 mismatch: tot=%d recs=%+v sum=%+v err=%v", v6Tot, v6Recs, v6Sum, err)
	}

	// 4. IPv4 CIDR 精准查询（198.51.100.0/24 命中 tr-1..tr-4，排除 tr-5/tr-6），含分页与关联维度。
	cidrRecs, cidrTot, cidrSum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{
		ClientCIDR: "198.51.100.99/24",
		FromTS:     t0,
		ToTS:       t0 + 100,
		Limit:      2,
		Offset:     1,
	})
	if err != nil {
		t.Fatalf("QueryTraceUsage IPv4 CIDR: %v", err)
	}
	if cidrTot != 4 || len(cidrRecs) != 2 || cidrRecs[0].ReqID != "tr-3" || cidrRecs[1].ReqID != "tr-2" {
		t.Fatalf("IPv4 CIDR page mismatch: tot=%d recs=%+v", cidrTot, cidrRecs)
	}
	if cidrSum.Total != 4 || cidrSum.Success != 1 || cidrSum.Errors != 2 || cidrSum.Canceled != 1 ||
		cidrSum.Intercepted != 1 || cidrSum.Total429 != 3 || cidrSum.AvgFirstMs != 400 || cidrSum.TruncatedScan {
		t.Fatalf("IPv4 CIDR summary mismatch: %+v", cidrSum)
	}
	if !slices.Equal(cidrSum.RecentIPs, []string{"198.51.100.10", "198.51.100.1"}) ||
		!slices.Equal(cidrSum.AssociatedProjects, []string{"proj-b", "proj-a"}) ||
		!slices.Equal(cidrSum.AssociatedUsers, []string{"dc-2", "dc-1"}) {
		t.Fatalf("IPv4 CIDR associations mismatch: %+v", cidrSum)
	}

	// 5. IPv6 CIDR 查询。
	v6CIDRRecs, v6CIDRTot, _, err := store.QueryTraceUsage(ctx, TraceUsageFilter{ClientCIDR: "2001:db8:abcd::/48"})
	if err != nil || v6CIDRTot != 1 || len(v6CIDRRecs) != 1 || v6CIDRRecs[0].ReqID != "tr-6" {
		t.Fatalf("IPv6 CIDR mismatch: tot=%d recs=%+v err=%v", v6CIDRTot, v6CIDRRecs, err)
	}

	// 6. CIDR 游标扫描上限保护（TruncatedScan=true）。
	origCap := traceUsageCIDRScanLimit
	traceUsageCIDRScanLimit = 3
	t.Cleanup(func() { traceUsageCIDRScanLimit = origCap })
	_, _, truncSum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{ClientCIDR: "198.51.100.0/24"})
	if err != nil || !truncSum.TruncatedScan {
		t.Fatalf("expected TruncatedScan=true when scanned rows exceed cap: sum=%+v err=%v", truncSum, err)
	}
	traceUsageCIDRScanLimit = origCap

	// 7. 节点模糊查询（node_name 与 node_uri）。
	nodeRecs, nodeTot, nodeSum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{NodeKeyword: "jp-tokyo"})
	if err != nil || nodeTot != 3 || len(nodeRecs) != 3 || nodeSum.AvgFirstMs != 300 {
		t.Fatalf("node keyword query mismatch: tot=%d len=%d sum=%+v err=%v", nodeTot, len(nodeRecs), nodeSum, err)
	}
	uriRecs, uriTot, _, err := store.QueryTraceUsage(ctx, TraceUsageFilter{NodeKeyword: "trojan://us-02"})
	if err != nil || uriTot != 1 || uriRecs[0].ReqID != "tr-3" {
		t.Fatalf("node URI keyword query mismatch: tot=%d recs=%+v err=%v", uriTot, uriRecs, err)
	}

	// 8. 全局组合过滤：Outcome 4 种值 + StatusCode + ModelKeyword（含 requested_model）+ ErrorKeyword。
	cases := []struct {
		name   string
		filter TraceUsageFilter
		wantID []string
	}{
		{"outcome failed", TraceUsageFilter{Outcome: "failed"}, []string{"tr-6", "tr-4", "tr-3", "tr-2"}},
		{"only_failed compat", TraceUsageFilter{OnlyFailed: true}, []string{"tr-6", "tr-4", "tr-3", "tr-2"}},
		{"outcome upstream_failed", TraceUsageFilter{Outcome: "upstream_failed"}, []string{"tr-6", "tr-2"}},
		{"outcome intercepted", TraceUsageFilter{Outcome: "intercepted"}, []string{"tr-4"}},
		{"outcome canceled", TraceUsageFilter{Outcome: "canceled"}, []string{"tr-3"}},
		{"status_code + error_q", TraceUsageFilter{StatusCode: 502, ErrorKeyword: "gateway timeout"}, []string{"tr-2"}},
		{"requested_model keyword", TraceUsageFilter{ModelKeyword: "抗截断"}, []string{"tr-1"}},
		{"time range", TraceUsageFilter{FromTS: t0 + 20, ToTS: t0 + 40}, []string{"tr-4", "tr-3", "tr-2"}},
	}
	for _, tc := range cases {
		got, gotTot, _, err := store.QueryTraceUsage(ctx, tc.filter)
		if err != nil {
			t.Fatalf("%s error: %v", tc.name, err)
		}
		gotIDs := make([]string, len(got))
		for i := range got {
			gotIDs[i] = got[i].ReqID
		}
		if gotTot != len(tc.wantID) || !slices.Equal(gotIDs, tc.wantID) {
			t.Fatalf("%s mismatch: tot=%d ids=%v want=%v", tc.name, gotTot, gotIDs, tc.wantID)
		}
	}

	// 9. 非法 CIDR 与反向时间窗边界。
	if _, _, _, err := store.QueryTraceUsage(ctx, TraceUsageFilter{ClientCIDR: "bad-cidr"}); err == nil {
		t.Fatal("expected error for invalid CIDR")
	}
	emptyRecs, emptyTot, emptySum, err := store.QueryTraceUsage(ctx, TraceUsageFilter{FromTS: t0 + 100, ToTS: t0 + 10})
	if err != nil || emptyTot != 0 || len(emptyRecs) != 0 || emptySum.RecentIPs == nil || emptySum.AssociatedProjects == nil || emptySum.AssociatedUsers == nil {
		t.Fatalf("reversed time range mismatch: tot=%d recs=%v sum=%+v err=%v", emptyTot, emptyRecs, emptySum, err)
	}
}

func TestGatewayBlockEvents_TimeWindowExactIPAndCIDR(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	const t0 int64 = 1765001000
	events := []GatewayBlockEvent{
		{TS: t0 + 10, LastTS: t0 + 10, Category: GatewayBlockCatAuth, ErrorCode: "invalid_key", StatusCode: 401, Method: "POST", Path: "/express", ClientIP: "198.51.100.1", Summary: "bad key"},
		{TS: t0 + 20, LastTS: t0 + 20, Category: GatewayBlockCatProbe, ErrorCode: "probe", StatusCode: 403, Method: "GET", Path: "/billing", ClientIP: "198.51.100.10", Summary: "probe"},
		{TS: t0 + 30, LastTS: t0 + 30, Category: GatewayBlockCatNoise, ErrorCode: "not_found", StatusCode: 404, Method: "GET", Path: "/favicon.ico", ClientIP: "198.51.100.10", Summary: "404"},
		{TS: t0 + 40, LastTS: t0 + 40, Category: GatewayBlockCatDiscord, ErrorCode: "expired", StatusCode: 401, Method: "POST", Path: "/express", ClientIP: "2001:db8:2::5", Summary: "dc expired"},
		{TS: t0 + 50, LastTS: t0 + 50, Category: GatewayBlockCatIPBlacklist, ErrorCode: "ip_blocked", StatusCode: 403, Method: "GET", Path: "/status", ClientIP: "203.0.113.9", Summary: "blocked"},
	}
	for _, ev := range events {
		if err := store.UpsertGatewayBlockEvent(ctx, ev, 0); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}

	// 1. 单 IP 精确匹配（198.51.100.1 不误命中 198.51.100.10），且 Counts 反映该 IP 统计。
	singleRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IP: "198.51.100.1", IncludeNoise: true})
	if err != nil {
		t.Fatal(err)
	}
	if singleRes.Total != 1 || len(singleRes.Items) != 1 || singleRes.Items[0].ClientIP != "198.51.100.1" ||
		singleRes.Counts[GatewayBlockCatAuth] != 1 || singleRes.Counts[GatewayBlockCatProbe] != 0 {
		t.Fatalf("single IP gateway blocks mismatch: %+v", singleRes)
	}

	// 非完整 IP 前缀保持模糊搜索。
	prefixRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{IP: "198.51.100.", IncludeNoise: true})
	if err != nil || prefixRes.Total != 3 {
		t.Fatalf("prefix IP search mismatch: %+v err=%v", prefixRes, err)
	}

	// 2. IPv4 CIDR 查询 + 时间窗：不含 noise 时 Total=2，但 Counts 同时准确包含 noise=1。
	cidrRes, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{
		ClientCIDR:   "198.51.100.0/24",
		FromTS:       t0 + 10,
		ToTS:         t0 + 35,
		IncludeNoise: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cidrRes.Total != 2 || len(cidrRes.Items) != 2 ||
		cidrRes.Counts[GatewayBlockCatAuth] != 1 ||
		cidrRes.Counts[GatewayBlockCatProbe] != 1 ||
		cidrRes.Counts[GatewayBlockCatNoise] != 1 ||
		cidrRes.Counts[GatewayBlockCatDiscord] != 0 {
		t.Fatalf("IPv4 CIDR gateway blocks mismatch: %+v", cidrRes)
	}

	// 3. IPv6 CIDR 查询。
	v6Res, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{ClientCIDR: "2001:db8:2::/64"})
	if err != nil || v6Res.Total != 1 || v6Res.Items[0].Category != GatewayBlockCatDiscord || v6Res.Counts[GatewayBlockCatDiscord] != 1 {
		t.Fatalf("IPv6 CIDR gateway blocks mismatch: %+v err=%v", v6Res, err)
	}

	// 4. 非法 CIDR 返回错误。
	if _, err := store.ListGatewayBlockEvents(ctx, GatewayBlockQuery{ClientCIDR: "not-a-cidr"}); err == nil {
		t.Fatal("expected error for invalid gateway block CIDR")
	}
}

func TestListDiscordAuthEventsFiltered(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	const t0 int64 = 1765002000
	events := []DiscordAuthEvent{
		{TS: t0 + 10, DiscordUserID: "dc-1", Username: "alice", EventType: "login", Success: true, IP: "198.51.100.1"},
		{TS: t0 + 20, DiscordUserID: "dc-1", Username: "alice", EventType: "pass_reject", Success: false, ReasonCode: "expired", IP: "198.51.100.2"},
		{TS: t0 + 30, DiscordUserID: "dc-2", Username: "bob", EventType: "login", Success: true, IP: "198.51.100.10"},
		{TS: t0 + 40, DiscordUserID: "dc-v6", Username: "carol", EventType: "login", Success: true, IP: "2001:db8:9::42"},
		{TS: t0 + 50, DiscordUserID: "dc-3", Username: "dave", EventType: "banned", Success: false, IP: "203.0.113.8"},
	}
	for _, ev := range events {
		if err := store.RecordDiscordAuthEvent(ctx, ev); err != nil {
			t.Fatalf("RecordDiscordAuthEvent: %v", err)
		}
	}

	// 1. 按用户 ID 列表 + Limit 截断，验证返回真实 total。
	uItems, uTot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{
		DiscordUserIDs: []string{"dc-1"},
		Limit:          1,
	})
	if err != nil || uTot != 2 || len(uItems) != 1 || uItems[0].TS != t0+20 {
		t.Fatalf("user filter mismatch: tot=%d items=%+v err=%v", uTot, uItems, err)
	}

	// 2. 按单 IPv4 精确查询（不误命中 .10，支持 ::ffff:）。
	ipItems, ipTot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{ClientIP: "::ffff:198.51.100.1"})
	if err != nil || ipTot != 1 || len(ipItems) != 1 || ipItems[0].DiscordUserID != "dc-1" {
		t.Fatalf("single IPv4 discord events mismatch: tot=%d items=%+v err=%v", ipTot, ipItems, err)
	}

	// 3. 按单 IPv6 未压缩写法精确查询。
	v6Items, v6Tot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{ClientIP: "2001:0db8:0009::42"})
	if err != nil || v6Tot != 1 || len(v6Items) != 1 || v6Items[0].DiscordUserID != "dc-v6" {
		t.Fatalf("single IPv6 discord events mismatch: tot=%d items=%+v err=%v", v6Tot, v6Items, err)
	}

	// 4. 按 IPv4 CIDR + 时间窗查询。
	cidrItems, cidrTot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{
		ClientCIDR: "198.51.100.0/24",
		FromTS:     t0 + 15,
		ToTS:       t0 + 35,
		Limit:      10,
	})
	if err != nil || cidrTot != 2 || len(cidrItems) != 2 || cidrItems[0].TS != t0+30 || cidrItems[1].TS != t0+20 {
		t.Fatalf("IPv4 CIDR discord events mismatch: tot=%d items=%+v err=%v", cidrTot, cidrItems, err)
	}

	// 5. 按 IPv6 CIDR 查询。
	v6CIDRItems, v6CIDRTot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{ClientCIDR: "2001:db8:9::/64"})
	if err != nil || v6CIDRTot != 1 || len(v6CIDRItems) != 1 || v6CIDRItems[0].DiscordUserID != "dc-v6" {
		t.Fatalf("IPv6 CIDR discord events mismatch: tot=%d items=%+v err=%v", v6CIDRTot, v6CIDRItems, err)
	}

	// 6. 非法 CIDR 报错，反向时间窗返回空。
	if _, _, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{ClientCIDR: "invalid"}); err == nil {
		t.Fatal("expected error for invalid discord event CIDR")
	}
	empty, emptyTot, err := store.ListDiscordAuthEventsFiltered(ctx, DiscordAuthEventFilter{FromTS: t0 + 100, ToTS: t0})
	if err != nil || emptyTot != 0 || len(empty) != 0 {
		t.Fatalf("reversed range mismatch: tot=%d items=%+v err=%v", emptyTot, empty, err)
	}
}
