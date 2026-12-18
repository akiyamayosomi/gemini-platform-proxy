// Package nodestore 提供出口节点池与前置节点池共用的 SQLite 持久化操作。
package nodestore

import (
	"database/sql"
	"strings"
)

// NodeRow 是节点表行的最小持久化视图。
// Type / Name / Locked / DisabledByHealth 由全量替换保存（SaveNodes）写入，缺一不可，
// 否则重启后字段丢失。DisabledByHealth 标记 disabled 由健康判定触发（而非人工禁用），
// 持久化它使"成功测速自动解除禁用"在重启后仍然成立。
type NodeRow struct {
	RawURI           string
	Type             string
	Name             string
	Disabled         bool
	Locked           bool
	DisabledByHealth bool
}

// HealthRow 是健康度表行的持久化视图（9 列，与两个健康表 schema 对齐）。
type HealthRow struct {
	RawURI              string
	SuccessCount        int
	FailCount           int
	ConsecutiveFailures int
	LastTestMs          float64
	LastTestError       string
	LastSuccessAt       int64
	LastFailAt          int64
	CooldownUntil       int64
}

// ---- 通用 SQL 部分（db 为 nil 时静默跳过，对齐各节点池无库内存模式）----

// LoadNodesFull 回调式扫描节点表（raw_uri, type, name, disabled, locked,
// disabled_by_health 六列），调用方在 scan 回调内填充各自结构体，
// 避免两个包重复 SELECT 样板。
// nodeTable 仅接受包内常量表名（"nodes" / "entry_nodes"），不接收外部输入。
func LoadNodesFull(db *sql.DB, nodeTable string, scan func(rawURI, typ, name string, disabled, locked, disabledByHealth bool)) error {
	if db == nil {
		return nil
	}
	rows, err := db.Query("SELECT raw_uri, type, name, disabled, locked, disabled_by_health FROM " + nodeTable)
	if err != nil {
		return err
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var rawURI, typ, name string
		var disabled, locked, disabledByHealth bool
		if err := rows.Scan(&rawURI, &typ, &name, &disabled, &locked, &disabledByHealth); err != nil {
			return err
		}
		scan(rawURI, typ, name, disabled, locked, disabledByHealth)
	}
	return rows.Err()
}

// LoadHealth 扫描健康度表（9 列）为行视图；db 为 nil 时返回空切片。
func LoadHealth(db *sql.DB, healthTable string) ([]HealthRow, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT raw_uri, success_count, fail_count, consecutive_failures,
		last_test_ms, last_test_error, last_success_at, last_fail_at, cooldown_until FROM ` + healthTable)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = rows.Close()
	}()
	var out []HealthRow
	for rows.Next() {
		var h HealthRow
		if err := rows.Scan(&h.RawURI, &h.SuccessCount, &h.FailCount, &h.ConsecutiveFailures,
			&h.LastTestMs, &h.LastTestError, &h.LastSuccessAt, &h.LastFailAt, &h.CooldownUntil); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SaveNodes 在单事务内清空目标节点表并写入全量行；调用方需自行配合 PruneHealthKeys 清理内存健康度。
func SaveNodes(db *sql.DB, nodeTable string, rows []NodeRow) error {
	if db == nil {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM " + nodeTable); err != nil {
		_ = tx.Rollback()
		return err
	}
	stmt, err := tx.Prepare("INSERT INTO " + nodeTable + " (raw_uri, type, name, disabled, locked, disabled_by_health) VALUES (?, ?, ?, ?, ?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, r := range rows {
		if _, err := stmt.Exec(r.RawURI, r.Type, r.Name, r.Disabled, r.Locked, r.DisabledByHealth); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// UpsertDisabled 单行更新 disabled 标志（UPDATE，无匹配行则零影响）。
func UpsertDisabled(db *sql.DB, nodeTable string, uri string, disabled, disabledByHealth bool) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec("UPDATE "+nodeTable+" SET disabled = ?, disabled_by_health = ? WHERE raw_uri = ?", disabled, disabledByHealth, uri)
	return err
}

// UpsertHealth 单行写入健康度（INSERT OR REPLACE）。
func UpsertHealth(db *sql.DB, healthTable string, h HealthRow) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`INSERT OR REPLACE INTO `+healthTable+`
		(raw_uri, success_count, fail_count, consecutive_failures, last_test_ms, last_test_error, last_success_at, last_fail_at, cooldown_until) 
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		h.RawURI, h.SuccessCount, h.FailCount, h.ConsecutiveFailures,
		h.LastTestMs, h.LastTestError, h.LastSuccessAt, h.LastFailAt, h.CooldownUntil)
	return err
}

// UpsertHealthBatch 在单事务内按顺序批量写入健康度，仅对仍存在于节点表中的节点生效。
func UpsertHealthBatch(db *sql.DB, healthTable, nodeTable string, rows []HealthRow) error {
	if db == nil || len(rows) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO ` + healthTable + `
		(raw_uri, success_count, fail_count, consecutive_failures, last_test_ms, last_test_error, last_success_at, last_fail_at, cooldown_until)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM ` + nodeTable + ` WHERE raw_uri = ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, h := range rows {
		if _, err := stmt.Exec(h.RawURI, h.SuccessCount, h.FailCount, h.ConsecutiveFailures, h.LastTestMs, h.LastTestError, h.LastSuccessAt, h.LastFailAt, h.CooldownUntil, h.RawURI); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateDisabledBatch 事务内批量更新 disabled 与 disabled_by_health：
// Begin → Prepare → 逐条 Exec → Close → Commit，任一环节失败即 Rollback 并返回 error；
// 重复 URI 天然幂等（UPDATE 语义）。
func UpdateDisabledBatch(db *sql.DB, nodeTable string, uris []string, disabled, disabledByHealth bool) error {
	if db == nil || len(uris) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare("UPDATE " + nodeTable + " SET disabled = ?, disabled_by_health = ? WHERE raw_uri = ?")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, u := range uris {
		if _, err := stmt.Exec(disabled, disabledByHealth, u); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// UpdateLockedBatch 事务内批量更新 locked（防删）标志：
// Begin → Prepare → 逐条 Exec → Close → Commit，任一环节失败即 Rollback 并返回 error；
// 重复 URI 天然幂等（UPDATE 语义）。
func UpdateLockedBatch(db *sql.DB, nodeTable string, uris []string, locked bool) error {
	if db == nil || len(uris) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare("UPDATE " + nodeTable + " SET locked = ? WHERE raw_uri = ?")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, u := range uris {
		if _, err := stmt.Exec(locked, u); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// PruneHealthKeys 从 healthMap 中原地删除所有不在 nodeKeys 里的键（零中间分配内存剪枝）。
func PruneHealthKeys[V any](healthMap map[string]V, nodeKeys map[string]bool) {
	for k := range healthMap {
		if !nodeKeys[k] {
			delete(healthMap, k)
		}
	}
}

// deleteNodesBatchTx 在同一事务内分批执行节点与健康表定向删除，
// 避免全表清空重写（SaveNodes 语义）在删除少量节点时的写放大。
func deleteNodesBatchTx(tx *sql.Tx, nodeTable, healthTable string, uris []string) error {
	stmtNode, err := tx.Prepare("DELETE FROM " + nodeTable + " WHERE raw_uri IN (" + placeholders(len(uris)) + ")")
	if err != nil {
		return err
	}
	defer func() { _ = stmtNode.Close() }()
	stmtHealth, err := tx.Prepare("DELETE FROM " + healthTable + " WHERE raw_uri IN (" + placeholders(len(uris)) + ")")
	if err != nil {
		return err
	}
	defer func() { _ = stmtHealth.Close() }()
	args := make([]any, len(uris))
	for i, u := range uris {
		args[i] = u
	}
	if _, err := stmtNode.Exec(args...); err != nil {
		return err
	}
	if _, err := stmtHealth.Exec(args...); err != nil {
		return err
	}
	return nil
}

// deleteBatchSize 单条 IN 子句占位符上限（SQLite 变量数限制安全值）。
const deleteBatchSize = 500

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?, ", n-1) + "?"
}

// DeleteDisabledNodes 在同一事务内删除所有未锁定的已禁用节点及无主健康度行，返回删除数量与 URI 列表。
func DeleteDisabledNodes(db *sql.DB, nodeTable, healthTable string) (int, []string, error) {
	if db == nil {
		return 0, nil, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query("SELECT raw_uri FROM " + nodeTable + " WHERE disabled = 1 AND locked = 0")
	if err != nil {
		_ = tx.Rollback()
		return 0, nil, err
	}
	var uris []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return 0, nil, err
		}
		uris = append(uris, u)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return 0, nil, err
	}
	_ = rows.Close()
	if _, err := tx.Exec("DELETE FROM " + nodeTable + " WHERE disabled = 1 AND locked = 0"); err != nil {
		_ = tx.Rollback()
		return 0, nil, err
	}
	if _, err := tx.Exec("DELETE FROM " + healthTable + " WHERE raw_uri NOT IN (SELECT raw_uri FROM " + nodeTable + ")"); err != nil {
		_ = tx.Rollback()
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return len(uris), uris, nil
}

// DeleteNodesBatch 定向删除指定 URI 的节点行及其健康行（同一事务内分批执行）；
// 空 URI 列表与 db 为 nil 时静默跳过。仅删除不重写，替换全表清空语义仅适用于删除场景。
func DeleteNodesBatch(db *sql.DB, nodeTable, healthTable string, uris []string) error {
	if db == nil || len(uris) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	for start := 0; start < len(uris); start += deleteBatchSize {
		end := start + deleteBatchSize
		if end > len(uris) {
			end = len(uris)
		}
		if err := deleteNodesBatchTx(tx, nodeTable, healthTable, uris[start:end]); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// AppendNodes 增量插入新节点行，保留已有节点与健康记录。
func AppendNodes(database *sql.DB, table string, rows []NodeRow) error {
	if database == nil || len(rows) == 0 {
		return nil
	}
	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare("INSERT OR IGNORE INTO " + table + " (raw_uri,type,name,disabled,locked,disabled_by_health) VALUES(?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err = stmt.Exec(r.RawURI, r.Type, r.Name, r.Disabled, r.Locked, r.DisabledByHealth); err != nil {
			return err
		}
	}
	return tx.Commit()
}
