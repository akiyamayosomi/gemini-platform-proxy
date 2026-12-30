package db

import (
	"database/sql"
	"strings"
	"sync/atomic"
	"time"
)

const FailureDiagnosticScope = "request-diagnostic"
const DefaultFailureDiagnosticRetentionDays = 3

//nolint:gochecknoglobals // Runtime hot-reloadable retention window for failure diagnostics
var failureDiagnosticRetentionDays atomic.Int64

// SetFailureDiagnosticRetentionDays 动态更新异常自动诊断日志保留天数（有效范围 1..365）。
func SetFailureDiagnosticRetentionDays(days int) {
	if days < 1 {
		return
	}
	if days > 365 {
		days = 365
	}
	failureDiagnosticRetentionDays.Store(int64(days))
}

// FailureDiagnosticRetentionDays 返回当前异常自动诊断日志保留天数（默认 3 天）。
func FailureDiagnosticRetentionDays() int {
	d := failureDiagnosticRetentionDays.Load()
	if d < 1 {
		return DefaultFailureDiagnosticRetentionDays
	}
	if d > 365 {
		return 365
	}
	return int(d)
}

func failureDiagnosticLifetimeSeconds() int64 {
	return int64(FailureDiagnosticRetentionDays()) * 24 * 60 * 60
}

// HTTPLogRecord 是一次上游 HTTP 请求的完整日志，对应 http_log 表的一行。
// 各文本字段（URL/headers/body）为完整原样存储，不截断。
// JSON tag 采用 snake_case，与导出文件/前端字段一致，便于导入回读。
type HTTPLogRecord struct {
	ID              int64  `json:"id"`
	TS              int64  `json:"ts"`
	RequestID       string `json:"request_id"`
	Scope           string `json:"scope"`
	NodeURI         string `json:"node_uri"`
	NodeName        string `json:"node_name"`
	PeerIP          string `json:"peer_ip"`
	TCPReused       bool   `json:"tcp_reused"`
	HTTPVersion     string `json:"http_version"`
	FinalURL        string `json:"final_url"`
	RequestHeaders  string `json:"request_headers"`
	RequestBody     string `json:"request_body"`
	ResponseHeaders string `json:"response_headers"`
	ResponseBody    string `json:"response_body"`
	StatusCode      int    `json:"status_code"` // 传输层 HTTP 状态码
	Success         bool   `json:"success"`     // 传输层 HTTP 结果（2xx/3xx 且完整读尽）
	Error           string `json:"error"`
	// 业务响应状态：与传输层 HTTP 状态区分（如 Gemini error.code / finishReason）。
	ResponseCode   int    `json:"response_code"`
	ResponseResult string `json:"response_result"`
	// 业务错误类型与消息（如上游返回的错误状态码名称与描述）。
	ResponseErrorType    string `json:"response_error_type"`
	ResponseErrorMessage string `json:"response_error_message"`
	ElapsedMs            int64  `json:"elapsed_ms"`
}

// HTTPLogFilter 是 http_log 分页查询的可选过滤条件（零值字段不过滤）。
type HTTPLogFilter struct {
	RequestID string
	// Success 用 *bool 表达"不筛选 / 只看成功 / 只看失败"。
	Success *bool
	Scope   string
	// NodeName 按节点名/URI 模糊匹配（node_name 或 node_uri LIKE）。
	NodeName string
	// PeerIP 按对端 IP 模糊匹配。
	PeerIP string
	// HTTPStatus 按传输层 HTTP 状态码精确过滤（>0 生效）。
	HTTPStatus int
	// ResponseCode 按业务响应码精确过滤（>0 生效）。
	ResponseCode int
	// ErrorType 按失败类型模糊匹配（response_error_type LIKE）。
	ErrorType string
	// FromTS / ToTS 时间范围（Unix 秒，半开区间 [FromTS, ToTS)）。
	FromTS int64
	ToTS   int64
}

// HTTPLogHistoryPage 是分页响应的数据载体。
type HTTPLogHistoryPage struct {
	Items []HTTPLogRecord
	Total int64
	Page  int
	Limit int
}

// HTTPLogStore 是 http_log 表的读写仓储。由 db.Open 建立的单连接 SQLite 实例驱动，
// 不持有包级状态，线程安全由底层 *sql.DB 保证。
type HTTPLogStore struct {
	db     *sql.DB
	reader *sql.DB
}

// NewHTTPLogStore 构造 HTTPLogStore。
func NewHTTPLogStore(database *sql.DB) *HTTPLogStore {
	return &HTTPLogStore{db: database}
}

// NewHTTPLogStoreWithReader 构造读写分离的 HTTPLogStore；两个连接池生命周期均由调用方管理。
func NewHTTPLogStoreWithReader(writer, reader *sql.DB) *HTTPLogStore {
	return &HTTPLogStore{db: writer, reader: reader}
}

func (s *HTTPLogStore) readDB() *sql.DB {
	if s.reader != nil {
		return s.reader
	}
	return s.db
}

// NewMemoryHTTPLogStore 构造内存态 HTTPLogStore（sqlite :memory:），供测试使用。
func NewMemoryHTTPLogStore() (*HTTPLogStore, error) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	if err := createTables(database); err != nil {
		_ = database.Close()
		return nil, err
	}
	return &HTTPLogStore{db: database}, nil
}

// httpLogInsertSQL 是单条写入语句（InsertBatch 使用），列清单唯一来源。
const httpLogInsertSQL = `
	INSERT INTO http_log (ts, request_id, scope, node_uri, node_name, peer_ip, tcp_reused,
		http_version, final_url, request_headers, request_body, response_headers, response_body,
		status_code, success, error, response_code, response_result,
		response_error_type, response_error_message, elapsed_ms)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// httpLogArgs 将记录展开为与 httpLogInsertSQL 占位符顺序一致的绑定参数。
func httpLogArgs(rec HTTPLogRecord) []any {
	reused := 0
	if rec.TCPReused {
		reused = 1
	}
	success := 0
	if rec.Success {
		success = 1
	}
	return []any{
		rec.TS, rec.RequestID, rec.Scope, rec.NodeURI, rec.NodeName, rec.PeerIP, reused,
		rec.HTTPVersion, rec.FinalURL, rec.RequestHeaders, rec.RequestBody,
		rec.ResponseHeaders, rec.ResponseBody,
		rec.StatusCode, success, rec.Error, rec.ResponseCode, rec.ResponseResult,
		rec.ResponseErrorType, rec.ResponseErrorMessage, rec.ElapsedMs,
	}
}

// Close 关闭底层数据库连接（仅对 NewMemoryHTTPLogStore 创建的实例有意义）。
func (s *HTTPLogStore) Close() error {
	if s != nil && s.db != nil {
		return s.db.Close()
	}
	return nil
}

// InsertBatch 在单事务内批量写入 HTTP 日志。
func (s *HTTPLogStore) InsertBatch(recs []HTTPLogRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(httpLogInsertSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, rec := range recs {
		if _, err = stmt.Exec(httpLogArgs(rec)...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

// httpLogColumns 是 http_log 全列清单（SELECT/scan 共用，避免列漂移）。
const httpLogColumns = `id, ts, request_id, scope, node_uri, node_name, peer_ip, tcp_reused,
	http_version, final_url, request_headers, request_body, response_headers, response_body,
	status_code, success, error, response_code, response_result,
	response_error_type, response_error_message, elapsed_ms`

// httpLogScan 将当前行扫描进 rec（列顺序须与 httpLogColumns 一致）。
func httpLogScan(scan func(dest ...any) error, rec *HTTPLogRecord) error {
	var reused, success int
	if err := scan(&rec.ID, &rec.TS, &rec.RequestID, &rec.Scope, &rec.NodeURI,
		&rec.NodeName, &rec.PeerIP, &reused, &rec.HTTPVersion, &rec.FinalURL,
		&rec.RequestHeaders, &rec.RequestBody, &rec.ResponseHeaders, &rec.ResponseBody,
		&rec.StatusCode, &success, &rec.Error, &rec.ResponseCode, &rec.ResponseResult,
		&rec.ResponseErrorType, &rec.ResponseErrorMessage, &rec.ElapsedMs); err != nil {
		return err
	}
	rec.TCPReused = reused != 0
	rec.Success = success != 0
	return nil
}

// History 返回按时间倒序分页的 HTTP 日志；page 从 1 开始，limit 每页条数（默认 20，上限 200）。
func (s *HTTPLogStore) History(page, limit int, filter HTTPLogFilter) (HTTPLogHistoryPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}

	where, args := httpLogWhere(filter)
	var total int64
	countQ := "SELECT COUNT(*) FROM http_log" + where
	if err := s.readDB().QueryRow(countQ, args...).Scan(&total); err != nil {
		return HTTPLogHistoryPage{}, err
	}

	offset := (page - 1) * limit
	q := `SELECT ` + httpLogColumns + ` FROM http_log` + where + ` ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.readDB().Query(q, queryArgs...)
	if err != nil {
		return HTTPLogHistoryPage{}, err
	}
	defer func() { _ = rows.Close() }()

	var out []HTTPLogRecord
	for rows.Next() {
		var rec HTTPLogRecord
		if err := httpLogScan(rows.Scan, &rec); err != nil {
			return HTTPLogHistoryPage{}, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return HTTPLogHistoryPage{}, err
	}
	return HTTPLogHistoryPage{Items: out, Total: total, Page: page, Limit: limit}, nil
}

// httpLogWhere 根据过滤条件构造 WHERE 子句（无过滤时返回空串）。
func httpLogWhere(filter HTTPLogFilter) (string, []any) {
	conds := []string{"(scope <> ? OR ts >= ?)"}
	args := []any{FailureDiagnosticScope, time.Now().Unix() - failureDiagnosticLifetimeSeconds()}
	if filter.RequestID != "" {
		// 模糊匹配：前端可能按截断的前缀/片段筛选，精确等值会匹配不上完整 ID。
		conds = append(conds, "request_id LIKE ?")
		args = append(args, "%"+filter.RequestID+"%")
	}
	if filter.Success != nil {
		conds = append(conds, "success = ?")
		if *filter.Success {
			args = append(args, 1)
		} else {
			args = append(args, 0)
		}
	}
	if filter.Scope != "" {
		conds = append(conds, "scope = ?")
		args = append(args, filter.Scope)
	}
	if filter.NodeName != "" {
		conds = append(conds, "(node_name LIKE ? OR node_uri LIKE ?)")
		pat := "%" + filter.NodeName + "%"
		args = append(args, pat, pat)
	}
	if filter.PeerIP != "" {
		conds = append(conds, "peer_ip LIKE ?")
		args = append(args, "%"+filter.PeerIP+"%")
	}
	if filter.HTTPStatus > 0 {
		conds = append(conds, "status_code = ?")
		args = append(args, filter.HTTPStatus)
	}
	if filter.ResponseCode > 0 {
		conds = append(conds, "response_code = ?")
		args = append(args, filter.ResponseCode)
	}
	if filter.ErrorType != "" {
		conds = append(conds, "response_error_type LIKE ?")
		args = append(args, "%"+filter.ErrorType+"%")
	}
	if filter.FromTS > 0 {
		conds = append(conds, "ts >= ?")
		args = append(args, filter.FromTS)
	}
	if filter.ToTS > 0 {
		conds = append(conds, "ts < ?")
		args = append(args, filter.ToTS)
	}
	if len(conds) == 0 {
		return "", nil
	}
	where := " WHERE " + conds[0]
	for i := 1; i < len(conds); i++ {
		where += " AND " + conds[i]
	}
	return where, args
}

// ByID 按 id 返回单条 HTTP 日志；不存在时返回 (zero, false)。
func (s *HTTPLogStore) ByID(id int64) (HTTPLogRecord, bool, error) {
	var rec HTTPLogRecord
	q := `SELECT ` + httpLogColumns + ` FROM http_log WHERE id = ? AND (scope <> ? OR ts >= ?)`
	err := httpLogScan(s.readDB().QueryRow(q, id, FailureDiagnosticScope, time.Now().Unix()-failureDiagnosticLifetimeSeconds()).Scan, &rec)
	if err == sql.ErrNoRows {
		return HTTPLogRecord{}, false, nil
	}
	if err != nil {
		return HTTPLogRecord{}, false, err
	}
	return rec, true, nil
}

// ListByReqID 按 request_id 精确查询该次请求关联的全部上游 HTTP 日志与 request-diagnostic 诊断记录，
// 按 ts ASC, id ASC 升序返回（遵循失败诊断保留窗口约束）。
func (s *HTTPLogStore) ListByReqID(reqID string, limit int) ([]HTTPLogRecord, error) {
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		return []HTTPLogRecord{}, nil
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	q := `SELECT ` + httpLogColumns + ` FROM http_log WHERE request_id = ? AND (scope <> ? OR ts >= ?) ORDER BY ts ASC, id ASC LIMIT ?`
	rows, err := s.readDB().Query(q, reqID, FailureDiagnosticScope, time.Now().Unix()-failureDiagnosticLifetimeSeconds(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []HTTPLogRecord{}
	for rows.Next() {
		var rec HTTPLogRecord
		if err := httpLogScan(rows.Scan, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *HTTPLogStore) PruneRetention(now, regularCutoff int64) error {
	_, err := s.db.Exec("DELETE FROM http_log WHERE (scope = ? AND ts < ?) OR (scope <> ? AND ts < ?)",
		FailureDiagnosticScope, now-failureDiagnosticLifetimeSeconds(), FailureDiagnosticScope, regularCutoff)
	return err
}

const diagnosticPayloadBytesExpr = `length(CAST(final_url AS BLOB)) + length(CAST(request_headers AS BLOB)) + length(CAST(request_body AS BLOB)) + length(CAST(response_headers AS BLOB)) + length(CAST(response_body AS BLOB))`

// PruneOversizedDiagnostics 删除体积超过 maxBytes 字节的失败诊断记录，
// 返回删除条数与释放总字节数（按 UTF-8 字节长度计算）；maxBytes <= 0 时不执行任何删除。
func (s *HTTPLogStore) PruneOversizedDiagnostics(maxBytes int) (deleted int64, freedBytes int64, err error) {
	if maxBytes <= 0 {
		return 0, 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	var count int64
	if err := tx.QueryRow(
		"SELECT COUNT(*), COALESCE(SUM("+diagnosticPayloadBytesExpr+"), 0) FROM http_log WHERE scope = ? AND ("+diagnosticPayloadBytesExpr+") > ?",
		FailureDiagnosticScope, maxBytes,
	).Scan(&count, &freedBytes); err != nil {
		_ = tx.Rollback()
		return 0, 0, err
	}
	if count == 0 {
		_ = tx.Rollback()
		return 0, 0, nil
	}
	res, err := tx.Exec(
		"DELETE FROM http_log WHERE scope = ? AND ("+diagnosticPayloadBytesExpr+") > ?",
		FailureDiagnosticScope, maxBytes,
	)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, err
	}
	deleted, err = res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return deleted, freedBytes, nil
}

// ExportAll 返回 ts >= from 且满足 filter 的全部 HTTP 日志（时间升序，供导出分析）。
// from 为 0 时导出全量（受保留窗口约束）。limit 上限 100000。
func (s *HTTPLogStore) ExportAll(from int64, filter HTTPLogFilter, limit int) ([]HTTPLogRecord, error) {
	if limit <= 0 || limit > 100000 {
		limit = 100000
	}
	// httpLogWhere 返回带 " WHERE " 前缀或空串；剥离前缀后与 ts 条件用 AND 连接。
	where, args := httpLogWhere(filter)
	where = strings.TrimPrefix(where, " WHERE ")
	if where != "" {
		where = "ts >= ? AND " + where
	} else {
		where = "ts >= ?"
	}
	q := `SELECT ` + httpLogColumns + ` FROM http_log WHERE ` + where + ` ORDER BY ts ASC, id ASC LIMIT ?`
	queryArgs := []any{from}
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit)
	return s.exportQuery(q, queryArgs)
}

func (s *HTTPLogStore) exportQuery(q string, queryArgs []any) ([]HTTPLogRecord, error) {
	rows, err := s.readDB().Query(q, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []HTTPLogRecord
	for rows.Next() {
		var rec HTTPLogRecord
		if err := httpLogScan(rows.Scan, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ExistingRequestIDsFor 分块按索引查询 ids 中已存在于 http_log 的 request_id 集合，
// 避免导入幂等去重时扫描整张 http_log 表。
func (s *HTTPLogStore) ExistingRequestIDsFor(ids []string) (map[string]bool, error) {
	out := make(map[string]bool)
	if len(ids) == 0 {
		return out, nil
	}
	seen := make(map[string]struct{}, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return out, nil
	}
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.readDB().Query("SELECT DISTINCT request_id FROM http_log WHERE request_id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[id] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// ResetAll 清空 http_log 全部记录，返回删除行数。
func (s *HTTPLogStore) ResetAll() (int64, error) {
	res, err := s.db.Exec("DELETE FROM http_log")
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}
