package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/glebarez/go-sqlite"
)

func isMemoryDBPath(dbPath string) bool {
	trimmed := strings.TrimSpace(dbPath)
	lower := strings.ToLower(trimmed)
	return trimmed == ":memory:" || strings.HasPrefix(lower, "file::memory:") || strings.Contains(lower, "mode=memory")
}

func localDBFilePath(dbPath string) (string, bool) {
	if isMemoryDBPath(dbPath) {
		return "", false
	}
	p := strings.TrimSpace(dbPath)
	if p == "" {
		return "", false
	}
	p, _, _ = strings.Cut(p, "?")
	p = strings.TrimPrefix(p, "file:")
	if p == "" || p == ":memory:" {
		return "", false
	}
	return p, true
}

func appendSQLitePragmas(dbPath string, pragmas ...string) string {
	if len(pragmas) == 0 {
		return dbPath
	}
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	return dbPath + sep + strings.Join(pragmas, "&")
}

// Open 打开 SQLite 数据库，配置 WAL 模式与单连接写池并初始化表结构。
func Open(dbPath string) (*sql.DB, error) {
	filePath, isLocal := localDBFilePath(dbPath)
	if isLocal {
		dir := filepath.Dir(filePath)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}

	dsn := appendSQLitePragmas(
		dbPath,
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=busy_timeout(10000)",
		"_pragma=temp_store(MEMORY)",
		"_pragma=cache_size(-32000)",
		"_pragma=mmap_size(134217728)",
		"_pragma=wal_autocheckpoint(1000)",
	)
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)

	if errPing := database.Ping(); errPing != nil { //nolint:govet
		_ = database.Close()
		return nil, errPing
	}

	if isLocal {
		_ = os.Chmod(filePath, 0o600)
	}

	if err := createTables(database); err != nil {
		_ = database.Close()
		return nil, err
	}

	return database, nil
}

// OpenReader 打开只读连接池以隔离历史查询负载；调用前须已通过 Open 完成初始化。
func OpenReader(dbPath string) (*sql.DB, error) {
	if filePath, isLocal := localDBFilePath(dbPath); isLocal {
		if _, err := os.Stat(filePath); err != nil {
			return nil, err
		}
	}
	dsn := appendSQLitePragmas(
		dbPath,
		"_pragma=query_only(1)",
		"_pragma=busy_timeout(2000)",
		"_pragma=temp_store(MEMORY)",
		"_pragma=cache_size(-32000)",
		"_pragma=mmap_size(134217728)",
	)
	r, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	conns := max(4, runtime.NumCPU())
	if isMemoryDBPath(dbPath) {
		conns = 1
	}
	r.SetMaxOpenConns(conns)
	r.SetMaxIdleConns(conns)
	if err := r.Ping(); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

func createTables(database *sql.DB) error {
	schema := `
 CREATE TABLE IF NOT EXISTS subscription_sources (
  id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT NOT NULL,url TEXT NOT NULL UNIQUE,enabled INTEGER NOT NULL DEFAULT 1,
  revision INTEGER NOT NULL DEFAULT 1,last_attempt INTEGER NOT NULL DEFAULT 0,last_success INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',node_count INTEGER NOT NULL DEFAULT 0
 );
 CREATE TABLE IF NOT EXISTS node_probe_history (
  identity TEXT PRIMARY KEY,total INTEGER NOT NULL DEFAULT 0,failures INTEGER NOT NULL DEFAULT 0,
  consecutive INTEGER NOT NULL DEFAULT 0,last_test INTEGER NOT NULL DEFAULT 0,retired INTEGER NOT NULL DEFAULT 0
 );

	CREATE TABLE IF NOT EXISTS nodes (
		raw_uri TEXT PRIMARY KEY,
		type TEXT NOT NULL,
		name TEXT NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT 0,
		locked BOOLEAN NOT NULL DEFAULT 0,
		disabled_by_health BOOLEAN NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS node_health (
		raw_uri TEXT PRIMARY KEY,
		success_count INTEGER NOT NULL DEFAULT 0,
		fail_count INTEGER NOT NULL DEFAULT 0,
		consecutive_failures INTEGER NOT NULL DEFAULT 0,
		last_test_ms REAL NOT NULL DEFAULT 0,
		last_test_error TEXT NOT NULL DEFAULT '',
		last_success_at INTEGER NOT NULL DEFAULT 0,
		last_fail_at INTEGER NOT NULL DEFAULT 0,
		cooldown_until INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY(raw_uri) REFERENCES nodes(raw_uri) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS entry_nodes (
		raw_uri TEXT PRIMARY KEY,
		type TEXT NOT NULL,
		name TEXT NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT 0,
		locked BOOLEAN NOT NULL DEFAULT 0,
		disabled_by_health BOOLEAN NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS entry_node_health (
		raw_uri TEXT PRIMARY KEY,
		success_count INTEGER NOT NULL DEFAULT 0,
		fail_count INTEGER NOT NULL DEFAULT 0,
		consecutive_failures INTEGER NOT NULL DEFAULT 0,
		last_test_ms REAL NOT NULL DEFAULT 0,
		last_test_error TEXT NOT NULL DEFAULT '',
		last_success_at INTEGER NOT NULL DEFAULT 0,
		last_fail_at INTEGER NOT NULL DEFAULT 0,
		cooldown_until INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY(raw_uri) REFERENCES entry_nodes(raw_uri) ON DELETE CASCADE
	);

 CREATE TABLE IF NOT EXISTS project_nicknames (
  project_id TEXT PRIMARY KEY,
  nickname TEXT NOT NULL,
  discord_user_id TEXT NOT NULL DEFAULT ''
 );
 CREATE TABLE IF NOT EXISTS run_summary (
  singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
  payload TEXT NOT NULL
 );

	CREATE TABLE IF NOT EXISTS discord_users (
		discord_user_id TEXT PRIMARY KEY,
		username TEXT NOT NULL DEFAULT '',
		global_name TEXT NOT NULL DEFAULT '',
		guild_nick TEXT NOT NULL DEFAULT '',
		avatar_hash TEXT NOT NULL DEFAULT '',
		roles_json TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL DEFAULT 'active',
		token_version INTEGER NOT NULL DEFAULT 1,
		pass_issued_at INTEGER NOT NULL DEFAULT 0,
		deny_reason TEXT NOT NULL DEFAULT '',
		verified_at INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER NOT NULL DEFAULT 0,
		last_seen_at INTEGER NOT NULL DEFAULT 0,
		note TEXT NOT NULL DEFAULT '',
		oauth_access_token_enc TEXT NOT NULL DEFAULT '',
		oauth_refresh_token_enc TEXT NOT NULL DEFAULT '',
		oauth_token_expires_at INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_discord_users_status_seen ON discord_users(status, last_seen_at DESC);

	CREATE TABLE IF NOT EXISTS discord_user_projects (
		discord_user_id TEXT NOT NULL,
		project_id TEXT NOT NULL,
		first_seen_at INTEGER NOT NULL DEFAULT 0,
		last_seen_at INTEGER NOT NULL DEFAULT 0,
		request_count INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (discord_user_id, project_id)
	);
	CREATE INDEX IF NOT EXISTS idx_discord_user_projects_uid ON discord_user_projects(discord_user_id);
	CREATE INDEX IF NOT EXISTS idx_discord_user_projects_pid ON discord_user_projects(project_id);

	CREATE TABLE IF NOT EXISTS discord_auth_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts INTEGER NOT NULL,
		discord_user_id TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		event_type TEXT NOT NULL DEFAULT '',
		success INTEGER NOT NULL DEFAULT 0,
		reason_code TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_discord_auth_events_ts ON discord_auth_events(ts DESC);

	CREATE TABLE IF NOT EXISTS usage_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts INTEGER NOT NULL,
		req_id TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		requested_model TEXT NOT NULL DEFAULT '',
		family TEXT NOT NULL DEFAULT '',
		api_key_name TEXT NOT NULL DEFAULT '',
		useid TEXT NOT NULL DEFAULT '',
		node_name TEXT NOT NULL DEFAULT '',
		node_uri TEXT NOT NULL DEFAULT '',
		streaming INTEGER NOT NULL DEFAULT 0,
		response_mode TEXT NOT NULL DEFAULT '',
		anti_truncate INTEGER NOT NULL DEFAULT 0,
		anti_truncate_transport TEXT NOT NULL DEFAULT '',
		tool_transport_audit TEXT NOT NULL DEFAULT '',
		integrity TEXT NOT NULL DEFAULT '',
		success INTEGER NOT NULL DEFAULT 0,
		status_code INTEGER NOT NULL DEFAULT 0,
		error_reason TEXT NOT NULL DEFAULT '',
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		candidates_tokens INTEGER NOT NULL DEFAULT 0,
		total_tokens INTEGER NOT NULL DEFAULT 0,
		total_ms INTEGER NOT NULL DEFAULT 0,
		ttfb_ms INTEGER NOT NULL DEFAULT 0,
		upstream_ttfb_ms INTEGER NOT NULL DEFAULT 0,
			attempt_ttfb_ms INTEGER NOT NULL DEFAULT 0,
		output_ms INTEGER NOT NULL DEFAULT 0,
		finish_reason TEXT NOT NULL DEFAULT '',
		channel TEXT NOT NULL DEFAULT '',
		usage_source TEXT NOT NULL DEFAULT '',
		cached_tokens INTEGER NOT NULL DEFAULT 0,
		thought_tokens INTEGER NOT NULL DEFAULT 0,
		tool_input_tokens INTEGER NOT NULL DEFAULT 0,
		usage_metadata TEXT NOT NULL DEFAULT '',
		cost_usd REAL,
		cost_details TEXT NOT NULL DEFAULT '',
 cost_cny REAL,
 exchange_rate REAL,
 continuation_triggered INTEGER NOT NULL DEFAULT 0,
 continuation_segments INTEGER NOT NULL DEFAULT 0,
 rate_limits INTEGER NOT NULL DEFAULT 0,
 is_personal INTEGER NOT NULL DEFAULT 0,
 discord_user_id TEXT NOT NULL DEFAULT '',
 client_ip TEXT NOT NULL DEFAULT '',
 local_intercept INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_usage_log_ts ON usage_log(ts);

	CREATE TABLE IF NOT EXISTS gateway_block_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts INTEGER NOT NULL,
		last_ts INTEGER NOT NULL,
		category TEXT NOT NULL,
		error_code TEXT NOT NULL DEFAULT '',
		status_code INTEGER NOT NULL,
		method TEXT NOT NULL DEFAULT '',
		path TEXT NOT NULL DEFAULT '',
		client_ip TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		hit_count INTEGER NOT NULL DEFAULT 1
	);
	CREATE INDEX IF NOT EXISTS idx_gateway_blocks_ts ON gateway_block_events(last_ts DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_gateway_blocks_cat_ts ON gateway_block_events(category, last_ts DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_gateway_blocks_ip_ts ON gateway_block_events(client_ip, last_ts DESC, id DESC);

	CREATE TABLE IF NOT EXISTS ip_blacklist (
		target TEXT PRIMARY KEY,
		is_cidr INTEGER NOT NULL DEFAULT 0,
		note TEXT NOT NULL DEFAULT '',
		expires_at INTEGER NOT NULL DEFAULT 0,
		hit_count INTEGER NOT NULL DEFAULT 0,
		last_hit_at INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_ip_blacklist_expires ON ip_blacklist(expires_at);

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
		error TEXT NOT NULL DEFAULT '',
		response_code INTEGER NOT NULL DEFAULT 0,
		response_result TEXT NOT NULL DEFAULT '',
		response_error_type TEXT NOT NULL DEFAULT '',
		response_error_message TEXT NOT NULL DEFAULT '',
		elapsed_ms INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_http_log_ts ON http_log(ts);
	CREATE INDEX IF NOT EXISTS idx_http_log_req_id ON http_log(request_id);

	CREATE TABLE IF NOT EXISTS race_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts INTEGER NOT NULL,
		req_id TEXT NOT NULL DEFAULT '',
		node_name TEXT NOT NULL DEFAULT '',
		node_uri TEXT NOT NULL DEFAULT '',
		outcome TEXT NOT NULL DEFAULT '',
		elapsed_ms INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_race_log_ts ON race_log(ts);
	CREATE INDEX IF NOT EXISTS idx_race_log_req_id ON race_log(req_id);
	CREATE INDEX IF NOT EXISTS idx_race_log_node ON race_log(node_uri, node_name);

	CREATE TABLE IF NOT EXISTS exit_leases (
		uri TEXT PRIMARY KEY,
		owner TEXT NOT NULL,
		lease_id TEXT NOT NULL,
		expires_at_ms INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_exit_leases_owner ON exit_leases(owner);
	CREATE INDEX IF NOT EXISTS idx_exit_leases_expires ON exit_leases(expires_at_ms);

	CREATE TABLE IF NOT EXISTS exit_cooldowns (
		uri TEXT PRIMARY KEY,
		until_ns INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_exit_cooldowns_until ON exit_cooldowns(until_ns);
	`
	if _, err := database.Exec(schema); err != nil {
		return err
	}
	if err := migrateUsageLog(database); err != nil {
		return err
	}
	if err := migrateHTTPLog(database); err != nil {
		return err
	}
	if err := migrateNodesLocked(database); err != nil {
		return err
	}
	if err := migrateNodesDisabledByHealth(database); err != nil {
		return err
	}
	if err := migrateProjectNicknames(database); err != nil {
		return err
	}
	if err := migrateDiscordUsers(database); err != nil {
		return err
	}
	// 在补列完成后创建依赖列的索引。
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_req_id ON usage_log(req_id)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_useid_ts ON usage_log(useid, ts DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_ts_id ON usage_log(ts DESC, id DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_ts_status ON usage_log(ts, success, status_code)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_channel_ts ON usage_log(channel, success, ts DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_public_ts ON usage_log(is_personal, ts DESC, id DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_discord_ts ON usage_log(discord_user_id, ts DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_project_nicknames_discord_uid ON project_nicknames(discord_user_id)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_usage_log_client_ip_ts ON usage_log(client_ip, ts DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_discord_auth_events_ip_ts ON discord_auth_events(ip, ts DESC)"); err != nil {
		return err
	}
	if _, err := database.Exec("CREATE INDEX IF NOT EXISTS idx_discord_auth_events_uid_ts ON discord_auth_events(discord_user_id, ts DESC)"); err != nil {
		return err
	}
	return nil

}

// migrateUsageLog 幂等补齐 usage_log 缺失列并回填未写入的 rate_limits 计数。
func migrateUsageLog(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE usage_log ADD COLUMN req_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN useid TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN streaming INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN error_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN node_uri TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN requested_model TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN response_mode TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN anti_truncate INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN anti_truncate_transport TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN tool_transport_audit TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN integrity TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN upstream_ttfb_ms INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN attempt_ttfb_ms INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN finish_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN channel TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN usage_source TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN cached_tokens INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN thought_tokens INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN tool_input_tokens INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN usage_metadata TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN cost_usd REAL",
		"ALTER TABLE usage_log ADD COLUMN cost_details TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE usage_log ADD COLUMN cost_cny REAL",
		"ALTER TABLE usage_log ADD COLUMN exchange_rate REAL",
		"ALTER TABLE usage_log ADD COLUMN continuation_triggered INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN continuation_segments INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN rate_limits INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN is_personal INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE usage_log ADD COLUMN discord_user_id TEXT NOT NULL DEFAULT ''",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	// 通过 PRAGMA table_info(usage_log) 显式检查并平滑迁移新增 client_ip 与 local_intercept 列。
	hasClientIP, err := tableHasColumn(database, "usage_log", "client_ip")
	if err != nil {
		return fmt.Errorf("inspect usage_log columns: %w", err)
	}
	if !hasClientIP {
		if _, err := database.Exec("ALTER TABLE usage_log ADD COLUMN client_ip TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("add usage_log.client_ip: %w", err)
		}
	}
	hasLocalIntercept, err := tableHasColumn(database, "usage_log", "local_intercept")
	if err != nil {
		return fmt.Errorf("inspect usage_log columns: %w", err)
	}
	if !hasLocalIntercept {
		if _, err := database.Exec("ALTER TABLE usage_log ADD COLUMN local_intercept INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("add usage_log.local_intercept: %w", err)
		}
	}
	// 从 tool_transport_audit JSON 与 status_code=429 回填 rate_limits 列。
	if _, err := database.Exec(`
		UPDATE usage_log
		SET rate_limits = MAX(
			CASE
				WHEN json_valid(tool_transport_audit) AND CAST(COALESCE(json_extract(tool_transport_audit, '$.rate_limits'), 0) AS INTEGER) > 0
					THEN CAST(json_extract(tool_transport_audit, '$.rate_limits') AS INTEGER)
				ELSE 0
			END,
			CASE WHEN status_code = 429 THEN 1 ELSE 0 END
		)
		WHERE rate_limits = 0
			AND (status_code = 429 OR (tool_transport_audit LIKE '%"rate_limits":%' AND tool_transport_audit NOT LIKE '%"rate_limits":0}%' AND tool_transport_audit NOT LIKE '%"rate_limits":0,%'))
	`); err != nil {
		return fmt.Errorf("backfill usage_log.rate_limits: %w", err)
	}
	return nil

}

// migrateHTTPLog 幂等补齐 http_log 缺失列。
func migrateHTTPLog(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE http_log ADD COLUMN error TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE http_log ADD COLUMN response_code INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE http_log ADD COLUMN response_result TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE http_log ADD COLUMN response_error_type TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE http_log ADD COLUMN response_error_message TEXT NOT NULL DEFAULT ''",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	return nil

}

// migrateNodesLocked 幂等补齐 nodes 与 entry_nodes 表的 locked 列。
func migrateNodesLocked(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE nodes ADD COLUMN locked BOOLEAN NOT NULL DEFAULT 0",
		"ALTER TABLE entry_nodes ADD COLUMN locked BOOLEAN NOT NULL DEFAULT 0",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	return nil

}

// migrateNodesDisabledByHealth 幂等补齐 nodes 与 entry_nodes 表的 disabled_by_health 列。
func migrateNodesDisabledByHealth(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE nodes ADD COLUMN disabled_by_health BOOLEAN NOT NULL DEFAULT 0",
		"ALTER TABLE entry_nodes ADD COLUMN disabled_by_health BOOLEAN NOT NULL DEFAULT 0",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	return nil

}

// migrateProjectNicknames 幂等补齐 project_nicknames 表的 discord_user_id 列。
func migrateProjectNicknames(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE project_nicknames ADD COLUMN discord_user_id TEXT NOT NULL DEFAULT ''",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	return nil
}

// migrateDiscordUsers 幂等补齐 discord_users 表的 pass_issued_at、deny_reason 与 OAuth2 令牌密文列，并回填历史起效时间。
func migrateDiscordUsers(database *sql.DB) error {
	alterCmds := []string{
		"ALTER TABLE discord_users ADD COLUMN pass_issued_at INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE discord_users ADD COLUMN deny_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE discord_users ADD COLUMN oauth_access_token_enc TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE discord_users ADD COLUMN oauth_refresh_token_enc TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE discord_users ADD COLUMN oauth_token_expires_at INTEGER NOT NULL DEFAULT 0",
	}
	for _, cmd := range alterCmds {
		if _, err := database.Exec(cmd); err != nil {
			continue
		}
	}
	if _, err := database.Exec(`
		UPDATE discord_users
		SET pass_issued_at = verified_at
		WHERE pass_issued_at = 0 AND verified_at > 0 AND status = 'active'
	`); err != nil {
		return fmt.Errorf("backfill discord_users.pass_issued_at: %w", err)
	}
	return nil
}

// tableHasColumn 通过 PRAGMA table_info 检查指定表是否已存在目标列（大小写不敏感）。
func tableHasColumn(database *sql.DB, tableName, colName string) (bool, error) {
	rows, err := database.Query("PRAGMA table_info(" + tableName + ")")
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, colName) {
			return true, nil
		}
	}
	return false, rows.Err()
}
