package db

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

func TestOpenCreatesTables(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "data.db")

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	// Verify nodes table exists and starts empty
	var count int
	err = database.QueryRow("SELECT COUNT(*) FROM nodes").Scan(&count)
	if err != nil || count != 0 {
		t.Errorf("Expected 0 nodes in fresh database, got %d, error: %v", count, err)
	}

	// Verify node_health table exists and starts empty
	var healthCount int
	err = database.QueryRow("SELECT COUNT(*) FROM node_health").Scan(&healthCount)
	if err != nil || healthCount != 0 {
		t.Errorf("Expected 0 health records in fresh database, got %d, error: %v", healthCount, err)
	}
}

func TestOpen_ConnectionPoolLimits(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pool.db")

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to Open: %v", err)
	}
	defer func() { _ = database.Close() }()

	stats := database.Stats()

	if stats.MaxOpenConnections <= 0 {
		t.Fatalf("MaxOpenConnections=%d, want > 0 (connection pool limit not set)", stats.MaxOpenConnections)
	}
	if stats.MaxOpenConnections > 1 {
		t.Fatalf("MaxOpenConnections=%d, want <= 1", stats.MaxOpenConnections)
	}

	if stats.OpenConnections <= 0 {
		t.Errorf("OpenConnections=%d, want > 0 (connection should be established)", stats.OpenConnections)
	}

	if stats.Idle <= 0 {
		t.Errorf("Idle=%d, want > 0 (idle connection should be present)", stats.Idle)
	}
}

// TestOpen_MigratesOldUsageLog 验证缺少新增列的 usage_log 在 Open 时自动补列并建索引。
func TestOpen_MigratesOldUsageLog(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old.db")

	// 创建仅含基础列的初始库。
	old, err := sqlOpenOld(dbPath)
	if err != nil {
		t.Fatalf("create old db: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	// 用正式 Open 打开，应完成迁移。
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed (migration bug): %v", err)
	}
	defer func() { _ = database.Close() }()

	// 验证补列后各字段可正常读写。
	store := NewUsageStore(database)
	rec := UsageRecord{
		TS: time.Now().Unix(), ReqID: "mig-1", Model: "m", UseID: "u", Streaming: true, Success: true,
		RequestedModel: "抗截断-m", ResponseMode: "增量", AntiTruncate: true,
		TTFBMs: 900, UpstreamTTFBMs: 300, AttemptTTFBMs: 100,
	}
	if err := store.Insert(rec); err != nil {
		t.Fatalf("Insert after migration failed: %v", err)
	}
	pg, err := store.History(1, 10)
	if err != nil {
		t.Fatalf("History after migration failed: %v", err)
	}
	if len(pg.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(pg.Items))
	}
	if pg.Items[0].RequestedModel != "抗截断-m" {
		t.Errorf("RequestedModel=%q, 迁移后新列应可写可读", pg.Items[0].RequestedModel)
	}
	if pg.Items[0].ResponseMode != "增量" {
		t.Errorf("ResponseMode=%q, 迁移后新列应可写可读", pg.Items[0].ResponseMode)
	}
	if !pg.Items[0].AntiTruncate {
		t.Error("AntiTruncate 应为 true，迁移后新列应可写可读")
	}
	if pg.Items[0].AttemptTTFBMs != 100 {
		t.Errorf("AttemptTTFBMs=%d, migration lost attempt timing", pg.Items[0].AttemptTTFBMs)
	}
	if pg.Items[0].UpstreamTTFBMs != 300 {
		t.Errorf("UpstreamTTFBMs=%d, 迁移后新列应可写可读", pg.Items[0].UpstreamTTFBMs)
	}
	if pg.Items[0].TTFBMs != 900 {
		t.Errorf("TTFBMs=%d, 应与上游首字分开存储", pg.Items[0].TTFBMs)
	}
}

// TestOpen_MigratesOldHTTPLog 验证缺少 error 等列的 http_log 在 Open 时自动补列。
func TestOpen_MigratesOldHTTPLog(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old-httplog.db")

	// 创建仅含基础列的 usage_log 与 http_log。
	old, err := sqlOpenOld(dbPath)
	if err != nil {
		t.Fatalf("create old db: %v", err)
	}
	if _, err := old.Exec(`
		CREATE TABLE IF NOT EXISTS http_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts INTEGER NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			scope TEXT NOT NULL DEFAULT '',
			node_uri TEXT NOT NULL DEFAULT '',
			node_name TEXT NOT NULL DEFAULT '',
			peer_ip TEXT NOT NULL DEFAULT '',
			tcp_reused INTEGER NOT NULL DEFAULT 0,
			http_version TEXT NOT NULL DEFAULT '',
			final_url TEXT NOT NULL DEFAULT '',
			request_headers TEXT NOT NULL DEFAULT '',
			request_body TEXT NOT NULL DEFAULT '',
			response_headers TEXT NOT NULL DEFAULT '',
			response_body TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			success INTEGER NOT NULL DEFAULT 0,
			elapsed_ms INTEGER NOT NULL DEFAULT 0
		);
	`); err != nil {
		_ = old.Close()
		t.Fatalf("create old http_log: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	// 用正式 Open 打开，应完成迁移。
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed (migration bug): %v", err)
	}
	defer func() { _ = database.Close() }()

	store := NewHTTPLogStore(database)
	if err := store.InsertBatch([]HTTPLogRecord{{
		TS: time.Now().Unix(), RequestID: "mig-http-1", Scope: "express",
		StatusCode: 500, Success: false, Error: "dial tcp: timeout",
		ResponseCode: 8, ResponseResult: "DATA_FETCHING_EXCEPTION",
		ResponseErrorType: "DATA_FETCHING_EXCEPTION", ResponseErrorMessage: "quota",
	}}); err != nil {
		t.Fatalf("InsertBatch after migration failed: %v", err)
	}
	pg, err := store.History(1, 10, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History after migration failed: %v", err)
	}
	if len(pg.Items) != 1 {
		t.Fatalf("expected 1 item after migration, got %d", len(pg.Items))
	}
	got := pg.Items[0]
	if got.Error != "dial tcp: timeout" {
		t.Fatalf("error column not migrated: %+v", got)
	}
	if got.ResponseCode != 8 || got.ResponseResult != "DATA_FETCHING_EXCEPTION" ||
		got.ResponseErrorType != "DATA_FETCHING_EXCEPTION" || got.ResponseErrorMessage != "quota" {
		t.Fatalf("response columns not migrated: %+v", got)
	}
}

// sqlOpenOld 构造仅含基础列的 SQLite 库用于补列迁移测试。
func sqlOpenOld(dbPath string) (*sql.DB, error) {
	database, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	oldSchema := `
	CREATE TABLE IF NOT EXISTS usage_log (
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
	`
	if _, err := database.Exec(oldSchema); err != nil {
		_ = database.Close()
		return nil, err
	}
	return database, nil
}

// TestOpen_MigratesOldUsageLogFinishReason 验证迁移后 finish_reason 列可正常读写。
func TestOpen_MigratesOldUsageLogFinishReason(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old-finish.db")

	old, err := sqlOpenOld(dbPath)
	if err != nil {
		t.Fatalf("create old db: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed (migration bug): %v", err)
	}
	defer func() { _ = database.Close() }()

	store := NewUsageStore(database)
	if err := store.Insert(UsageRecord{
		TS: time.Now().Unix(), ReqID: "mig-fr", Model: "m", Success: true,
		FinishReason: "MAX_TOKENS",
	}); err != nil {
		t.Fatalf("Insert after migration failed: %v", err)
	}
	pg, err := store.History(1, 10)
	if err != nil {
		t.Fatalf("History after migration failed: %v", err)
	}
	if len(pg.Items) != 1 || pg.Items[0].FinishReason != "MAX_TOKENS" {
		t.Fatalf("迁移后 finish_reason 应可写可读, got %+v", pg.Items)
	}
}

func TestOpenPragmasIndexesAndReaderPool(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "perf.db")
	writer, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = writer.Close() }()

	var tempStore, cacheSize, mmapSize, walAuto int64
	if err := writer.QueryRow("PRAGMA temp_store").Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("writer temp_store=%d err=%v, want 2 (MEMORY)", tempStore, err)
	}
	if err := writer.QueryRow("PRAGMA cache_size").Scan(&cacheSize); err != nil || cacheSize != -32000 {
		t.Fatalf("writer cache_size=%d err=%v, want -32000", cacheSize, err)
	}
	if err := writer.QueryRow("PRAGMA mmap_size").Scan(&mmapSize); err != nil || mmapSize < 0 {
		t.Fatalf("writer mmap_size=%d err=%v", mmapSize, err)
	}
	if err := writer.QueryRow("PRAGMA wal_autocheckpoint").Scan(&walAuto); err != nil || walAuto != 1000 {
		t.Fatalf("writer wal_autocheckpoint=%d err=%v, want 1000", walAuto, err)
	}

	for _, idx := range []string{
		"idx_usage_log_ts_id",
		"idx_usage_log_ts_status",
		"idx_usage_log_channel_ts",
	} {
		var cnt int
		if err := writer.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s to exist, count=%d err=%v", idx, cnt, err)
		}
	}

	reader, err := OpenReader(dbPath)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer func() { _ = reader.Close() }()

	wantConns := max(4, runtime.NumCPU())
	if got := reader.Stats().MaxOpenConnections; got != wantConns {
		t.Fatalf("reader MaxOpenConnections=%d, want %d", got, wantConns)
	}
	var queryOnly int
	if err := reader.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("reader query_only=%d err=%v, want 1", queryOnly, err)
	}
}

func TestRateLimitsMigrationBackfillAndStatsParity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-rl.db")
	old, err := sqlOpenOld(dbPath)
	if err != nil {
		t.Fatalf("sqlOpenOld: %v", err)
	}
	// 构造含 tool_transport_audit 与 useid 但尚未添加 rate_limits 列的表结构。
	for _, ddl := range []string{
		"ALTER TABLE usage_log ADD COLUMN useid TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN tool_transport_audit TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN upstream_ttfb_ms INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN cost_usd REAL",
		"ALTER TABLE usage_log ADD COLUMN cost_cny REAL",
	} {
		if _, err := old.Exec(ddl); err != nil {
			_ = old.Close()
			t.Fatalf("alter legacy: %v", err)
		}
	}
	now := time.Now().Unix()
	for _, stmt := range []string{
		`INSERT INTO usage_log (ts, useid, model, success, status_code, total_ms, tool_transport_audit) VALUES (` + "1000" + `, 'u-old', 'gemini-a', 1, 200, 1000, '{"rate_limits":4,"other":1}')`,
		`INSERT INTO usage_log (ts, useid, model, success, status_code, total_ms, tool_transport_audit) VALUES (` + "1001" + `, 'u-old', 'gemini-a', 0, 429, 2000, '')`,
		`INSERT INTO usage_log (ts, useid, model, success, status_code, total_ms, tool_transport_audit) VALUES (` + "1002" + `, 'u-old', 'gemini-a', 1, 200, 500, '{"rate_limits":0}')`,
	} {
		if _, err := old.Exec(stmt); err != nil {
			_ = old.Close()
			t.Fatalf("seed legacy: %v", err)
		}
	}
	_ = old.Close()

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated: %v", err)
	}
	defer func() { _ = database.Close() }()

	// 再跑一次迁移验证幂等性。
	if err := migrateUsageLog(database); err != nil {
		t.Fatalf("second migrateUsageLog: %v", err)
	}

	store := NewUsageStore(database)
	// 插入一条新记录验证自动提取落列。
	if err := store.Insert(UsageRecord{
		TS: now, UseID: "u-old", Model: "gemini-b", Success: true, StatusCode: 200,
		TotalMs: 800, ToolTransportAudit: `{"rate_limits":3}`,
	}); err != nil {
		t.Fatalf("Insert new row: %v", err)
	}

	players, err := store.PublicPlayerStatsSince(0)
	if err != nil {
		t.Fatalf("PublicPlayerStatsSince: %v", err)
	}
	if len(players) != 1 {
		t.Fatalf("expected 1 player, got %+v", players)
	}
	// 4 (回填) + 1 (429无audit回填) + 0 + 3 (新插入) = 8，单次最大 4。
	if players[0].Total429 != 8 || players[0].MaxSingle429 != 4 {
		t.Fatalf("unexpected rate_limits after migration: %+v", players[0])
	}

	personal, err := store.PublicPersonalStats([]string{"u-old"}, 0)
	if err != nil {
		t.Fatalf("PublicPersonalStats: %v", err)
	}
	if personal.Total429 != 8 || personal.MaxSingle429 != 4 {
		t.Fatalf("unexpected personal rate_limits: %+v", personal)
	}
}

func TestUsageStructJSONTags(t *testing.T) {
	usd, cny := 1.25, 9.0
	s := UsageSummary{
		CachedTokens: 1, ThoughtTokens: 2, ToolInputTokens: 3,
		CostCNY: &cny, CNYRequests: 4, Canceled: 5, CostUSD: &usd,
		PricedRequests: 6, UnpricedExpressRequests: 7,
		Requests: 8, Success: 9, Errors: 10,
		PromptTokens: 11, CandidatesTokens: 12, TotalTokens: 13,
		AvgTotalMs: 14, AvgTTFBMs: 15, AvgOutputMs: 16,
		AvgUpstreamTTFBMs: 17, AvgAttemptTTFBMs: 18,
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal UsageSummary: %v", err)
	}
	var sm map[string]any
	if err := json.Unmarshal(b, &sm); err != nil {
		t.Fatalf("unmarshal UsageSummary: %v", err)
	}
	for _, key := range []string{
		"cached_tokens", "thought_tokens", "tool_input_tokens", "canceled",
		"cost_usd", "cost_cny", "cny_requests", "priced_requests", "unpriced_express_requests",
		"requests", "success", "errors", "prompt_tokens", "candidates_tokens", "total_tokens",
		"avg_total_ms", "avg_ttfb_ms", "avg_upstream_ttfb_ms", "avg_attempt_ttfb_ms", "avg_output_ms",
	} {
		if _, ok := sm[key]; !ok {
			t.Fatalf("UsageSummary missing json key %q in %s", key, string(b))
		}
	}

	rb, _ := json.Marshal(UsageRow{Name: "n", RawURI: "u", Locked: true, Disabled: true, Requests: 1})
	var rm map[string]any
	_ = json.Unmarshal(rb, &rm)
	for _, key := range []string{"name", "raw_uri", "locked", "disabled", "requests", "success", "errors", "prompt_tokens", "candidates_tokens", "total_tokens"} {
		if _, ok := rm[key]; !ok {
			t.Fatalf("UsageRow missing json key %q in %s", key, string(rb))
		}
	}

	pb, _ := json.Marshal(UsagePoint{Ts: 100, Requests: 1})
	var pm map[string]any
	_ = json.Unmarshal(pb, &pm)
	for _, key := range []string{"ts", "requests", "success", "errors", "total_tokens"} {
		if _, ok := pm[key]; !ok {
			t.Fatalf("UsagePoint missing json key %q in %s", key, string(pb))
		}
	}
}
