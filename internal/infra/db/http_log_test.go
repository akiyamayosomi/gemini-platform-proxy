package db

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func memHTTPLogStore(t *testing.T) *HTTPLogStore {
	t.Helper()
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return NewHTTPLogStore(s.db)
}

func TestFailureDiagnosticIndependentThreeDayRetention(t *testing.T) {
	SetFailureDiagnosticRetentionDays(DefaultFailureDiagnosticRetentionDays)
	t.Cleanup(func() { SetFailureDiagnosticRetentionDays(DefaultFailureDiagnosticRetentionDays) })
	s := memHTTPLogStore(t)
	now := time.Now().Unix()
	lifetime := failureDiagnosticLifetimeSeconds()
	if err := s.InsertBatch([]HTTPLogRecord{
		{TS: now - lifetime - 30, Scope: FailureDiagnosticScope, RequestID: "expired"},
		{TS: now - lifetime + 30, Scope: FailureDiagnosticScope, RequestID: "recent"},
		{TS: now - lifetime - 30, Scope: "other", RequestID: "regular"},
	}); err != nil {
		t.Fatal(err)
	}
	if items, err := s.ExportAll(0, HTTPLogFilter{}, 10); err != nil || len(items) != 2 {
		t.Fatalf("expired diagnostic export: %+v, %v", items, err)
	}

	// 调大保留天数至 7 天后，3~7 天内的诊断记录在 History / ByID / ExportAll 中可见。
	SetFailureDiagnosticRetentionDays(7)
	pg7, err := s.History(1, 10, HTTPLogFilter{})
	if err != nil || pg7.Total != 3 {
		t.Fatalf("7-day retention History total=%d err=%v, want 3", pg7.Total, err)
	}
	var expiredID int64
	for _, it := range pg7.Items {
		if it.RequestID == "expired" {
			expiredID = it.ID
		}
	}
	if _, found, err := s.ByID(expiredID); err != nil || !found {
		t.Fatalf("ByID under 7-day retention should find record: found=%v err=%v", found, err)
	}
	if items7, err := s.ExportAll(0, HTTPLogFilter{}, 10); err != nil || len(items7) != 3 {
		t.Fatalf("ExportAll under 7-day retention len=%d err=%v, want 3", len(items7), err)
	}

	// 调回 3 天后 ByID 隐藏过期诊断，且 PruneRetention 物理清理。
	SetFailureDiagnosticRetentionDays(3)
	if _, found, err := s.ByID(expiredID); err != nil || found {
		t.Fatalf("ByID under 3-day retention should hide expired diagnostic: found=%v err=%v", found, err)
	}
	if err := s.PruneRetention(now, now-10*86400); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM http_log").Scan(&count); err != nil || count != 2 {
		t.Fatalf("physical prune total=%d, err=%v", count, err)
	}
}

func TestHTTPLogInsertBatchAndHistory(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	recs := make([]HTTPLogRecord, 0, 25)
	for i := 0; i < 25; i++ {
		recs = append(recs, HTTPLogRecord{
			TS: base - int64(25-i), RequestID: fmt.Sprintf("req-%d", i),
			Scope: "express", FinalURL: "https://example.com/" + fmt.Sprint(i),
			StatusCode: 200, Success: i%2 == 0,
		})
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	page1, err := s.History(1, 10, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History page1: %v", err)
	}
	if page1.Total != 25 || len(page1.Items) != 10 {
		t.Fatalf("page1 total=%d items=%d, want 25/10", page1.Total, len(page1.Items))
	}
	if page1.Items[0].RequestID != "req-24" {
		t.Fatalf("page1[0] = %q, want req-24 (最新)", page1.Items[0].RequestID)
	}
	if !page1.Items[0].Success {
		t.Fatalf("page1[0] should be success (even index)")
	}

	page3, err := s.History(3, 10, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History page3: %v", err)
	}
	if len(page3.Items) != 5 {
		t.Fatalf("page3 items=%d, want 5", len(page3.Items))
	}
}

func TestHTTPLogFilter(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	recs := []HTTPLogRecord{
		{TS: base, RequestID: "ok-1", Scope: "express", Success: true, StatusCode: 200},
		{TS: base - 1, RequestID: "fail-1", Scope: "express", Success: false, StatusCode: 500},
		{TS: base - 2, RequestID: "ok-2", Scope: "recaptcha", Success: true, StatusCode: 200},
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 按 request_id
	pg, err := s.History(1, 20, HTTPLogFilter{RequestID: "fail-1"})
	if err != nil {
		t.Fatalf("History by req: %v", err)
	}
	if pg.Total != 1 || len(pg.Items) != 1 || pg.Items[0].RequestID != "fail-1" {
		t.Fatalf("filter by request_id failed: %+v", pg)
	}

	// 只看成功
	b := true
	pg, err = s.History(1, 20, HTTPLogFilter{Success: &b})
	if err != nil {
		t.Fatalf("History success: %v", err)
	}
	if pg.Total != 2 {
		t.Fatalf("success filter total=%d, want 2", pg.Total)
	}

	// 只看失败
	f := false
	pg, err = s.History(1, 20, HTTPLogFilter{Success: &f})
	if err != nil {
		t.Fatalf("History fail: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "fail-1" {
		t.Fatalf("fail filter total=%d, want 1", pg.Total)
	}

	// 按 scope
	pg, err = s.History(1, 20, HTTPLogFilter{Scope: "recaptcha"})
	if err != nil {
		t.Fatalf("History scope: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "ok-2" {
		t.Fatalf("scope filter total=%d, want 1", pg.Total)
	}
}

func TestHTTPLogByIDAndReset(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	rec := HTTPLogRecord{TS: base, RequestID: "single", Scope: "express", FinalURL: "u", RequestBody: "body", Success: true}
	if err := s.InsertBatch([]HTTPLogRecord{rec}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	pg, err := s.History(1, 20, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(pg.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(pg.Items))
	}
	id := pg.Items[0].ID

	byID, found, err := s.ByID(id)
	if err != nil || !found {
		t.Fatalf("ByID(%d) found=%v err=%v", id, found, err)
	}
	if byID.RequestBody != "body" || !byID.Success {
		t.Fatalf("ByID mismatch: %+v", byID)
	}

	// 不存在
	if _, found, err := s.ByID(99999); err != nil || found {
		t.Fatalf("ByID(99999) found=%v err=%v, want not found", found, err)
	}
}

func TestHTTPLogErrorField(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	rec := HTTPLogRecord{
		TS: base, RequestID: "err-1", Scope: "express", Success: false,
		StatusCode: 0, Error: "dial tcp: connection refused", FinalURL: "https://x",
	}
	if err := s.InsertBatch([]HTTPLogRecord{rec}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	pg, err := s.History(1, 20, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(pg.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(pg.Items))
	}
	if pg.Items[0].Error != "dial tcp: connection refused" {
		t.Fatalf("Error=%q, want connection refused", pg.Items[0].Error)
	}
	if pg.Items[0].Success || pg.Items[0].StatusCode != 0 {
		t.Fatalf("fail record mismatch: %+v", pg.Items[0])
	}
}

func TestHTTPLogExportAll(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	recs := []HTTPLogRecord{
		{TS: base - 10, RequestID: "old", Scope: "express", Success: true},
		{TS: base, RequestID: "new", Scope: "recaptcha", Success: false},
		{TS: base + 1, RequestID: "newest", Scope: "express", Success: true},
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 全量导出（from=0）
	all, err := s.ExportAll(0, HTTPLogFilter{}, 100)
	if err != nil {
		t.Fatalf("ExportAll: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("export all=%d, want 3", len(all))
	}
	// 时间升序
	if all[0].RequestID != "old" || all[2].RequestID != "newest" {
		t.Fatalf("export order mismatch: %+v", all)
	}

	// 按时间窗口 + 成功过滤
	f := true
	filtered, err := s.ExportAll(base-5, HTTPLogFilter{Success: &f}, 100)
	if err != nil {
		t.Fatalf("ExportAll filtered: %v", err)
	}
	// from=base-5 排除 old(ts=base-10)，成功过滤排除 new(fail)，仅剩 newest。
	if len(filtered) != 1 || filtered[0].RequestID != "newest" {
		t.Fatalf("filtered=%+v, want 1 (newest)", filtered)
	}
	for _, r := range filtered {
		if r.TS < base-5 || !r.Success {
			t.Fatalf("filter leak: %+v", r)
		}
	}

	// limit 生效
	limited, err := s.ExportAll(0, HTTPLogFilter{}, 2)
	if err != nil {
		t.Fatalf("ExportAll limited: %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("limited=%d, want 2", len(limited))
	}
}

func TestHTTPLogResponseErrorFields(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	rec := HTTPLogRecord{
		TS: base, RequestID: "err-2", Scope: "express",
		StatusCode: 200, Success: false,
		ResponseCode:         8,
		ResponseResult:       "DATA_FETCHING_EXCEPTION",
		ResponseErrorType:    "DATA_FETCHING_EXCEPTION",
		ResponseErrorMessage: "Resource has been exhausted (e.g. check quota).",
	}
	if err := s.InsertBatch([]HTTPLogRecord{rec}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// History 往返
	pg, err := s.History(1, 20, HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(pg.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(pg.Items))
	}
	it := pg.Items[0]
	if it.ResponseCode != 8 || it.ResponseErrorType != "DATA_FETCHING_EXCEPTION" ||
		it.ResponseErrorMessage != "Resource has been exhausted (e.g. check quota)." {
		t.Fatalf("History fields mismatch: %+v", it)
	}

	// ByID 往返
	byID, found, err := s.ByID(it.ID)
	if err != nil || !found {
		t.Fatalf("ByID: %v %v", found, err)
	}
	if byID.ResponseCode != 8 || byID.ResponseErrorType != "DATA_FETCHING_EXCEPTION" {
		t.Fatalf("ByID fields mismatch: %+v", byID)
	}

	// ExportAll 往返
	exp, err := s.ExportAll(0, HTTPLogFilter{}, 10)
	if err != nil {
		t.Fatalf("ExportAll: %v", err)
	}
	if len(exp) != 1 || exp[0].ResponseErrorMessage != "Resource has been exhausted (e.g. check quota)." {
		t.Fatalf("ExportAll fields mismatch: %+v", exp)
	}
}

func TestHTTPLogFilterExtended(t *testing.T) {
	s := memHTTPLogStore(t)
	base := time.Now().Unix()
	recs := []HTTPLogRecord{
		{
			TS: base, RequestID: "f-1", Scope: "express",
			NodeURI: "socks5://n1", NodeName: "node-a", PeerIP: "1.2.3.4",
			StatusCode: 200, Success: true, ResponseCode: 0, ResponseResult: "STOP",
		},
		{
			TS: base - 100, RequestID: "f-2", Scope: "express",
			NodeURI: "socks5://n2", NodeName: "node-b", PeerIP: "5.6.7.8",
			StatusCode: 500, Success: false, ResponseCode: 8,
			ResponseErrorType: "DATA_FETCHING_EXCEPTION",
		},
		{
			TS: base - 200, RequestID: "f-3", Scope: "recaptcha",
			NodeURI: "socks5://n1", NodeName: "node-a", PeerIP: "9.9.9.9",
			StatusCode: 200, Success: true,
		},
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 按节点名（node-a 命 f-1/f-3）
	pg, err := s.History(1, 20, HTTPLogFilter{NodeName: "node-a"})
	if err != nil {
		t.Fatalf("History by node: %v", err)
	}
	if pg.Total != 2 {
		t.Fatalf("node filter total=%d, want 2", pg.Total)
	}

	// 按对端 IP
	pg, err = s.History(1, 20, HTTPLogFilter{PeerIP: "5.6.7"})
	if err != nil {
		t.Fatalf("History by peer: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-2" {
		t.Fatalf("peer filter total=%d, want 1 f-2", pg.Total)
	}

	// 按 HTTP 状态码
	pg, err = s.History(1, 20, HTTPLogFilter{HTTPStatus: 500})
	if err != nil {
		t.Fatalf("History by http status: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-2" {
		t.Fatalf("http status filter total=%d, want 1 f-2", pg.Total)
	}

	// 按业务响应码
	pg, err = s.History(1, 20, HTTPLogFilter{ResponseCode: 8})
	if err != nil {
		t.Fatalf("History by resp code: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-2" {
		t.Fatalf("resp code filter total=%d, want 1 f-2", pg.Total)
	}

	// 按失败类型模糊
	pg, err = s.History(1, 20, HTTPLogFilter{ErrorType: "DATA_FETCH"})
	if err != nil {
		t.Fatalf("History by error type: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-2" {
		t.Fatalf("error type filter total=%d, want 1 f-2", pg.Total)
	}

	// 时间范围 [base-150, base-50) 命中 f-2
	pg, err = s.History(1, 20, HTTPLogFilter{FromTS: base - 150, ToTS: base - 50})
	if err != nil {
		t.Fatalf("History by time: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-2" {
		t.Fatalf("time filter total=%d, want 1 f-2", pg.Total)
	}

	// 组合：node-a + 成功 → f-1（recaptcha 的 f-3 也是 node-a+成功，注意 scope 不同）
	f := true
	pg, err = s.History(1, 20, HTTPLogFilter{NodeName: "node-a", Success: &f, Scope: "express"})
	if err != nil {
		t.Fatalf("History combined: %v", err)
	}
	if pg.Total != 1 || pg.Items[0].RequestID != "f-1" {
		t.Fatalf("combined filter total=%d, want 1 f-1: %+v", pg.Total, pg.Items)
	}
}

func TestHTTPLogWithReaderAndExistingRequestIDsFor(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "http-log-rw.db")
	writer, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = writer.Close() }()
	reader, err := OpenReader(dbPath)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer func() { _ = reader.Close() }()

	store := NewHTTPLogStoreWithReader(writer, reader)
	base := time.Now().Unix()

	// 插入 600 条记录以验证跨 500 占位符分块查询。
	recs := make([]HTTPLogRecord, 0, 600)
	for i := range 600 {
		recs = append(recs, HTTPLogRecord{
			TS: base + int64(i), RequestID: fmt.Sprintf("batch-req-%04d", i),
			Scope: "express", StatusCode: 200, Success: true,
		})
	}
	if err := store.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 验证经由 reader 的 History/ByID 查询正常。
	pg, err := store.History(1, 5, HTTPLogFilter{})
	if err != nil || pg.Total != 600 || len(pg.Items) != 5 {
		t.Fatalf("History via reader failed: total=%d len=%d err=%v", pg.Total, len(pg.Items), err)
	}
	if _, found, err := store.ByID(pg.Items[0].ID); err != nil || !found {
		t.Fatalf("ByID via reader failed: found=%v err=%v", found, err)
	}

	// 空输入与纯空串输入。
	if got, err := store.ExistingRequestIDsFor(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty input: got=%v err=%v", got, err)
	}
	if got, err := store.ExistingRequestIDsFor([]string{"", ""}); err != nil || len(got) != 0 {
		t.Fatalf("blank input: got=%v err=%v", got, err)
	}

	// 构造 1100 个查询 ID（覆盖 3 个分块），混入重复、空串、存在与不存在的 ID。
	queryIDs := make([]string, 0, 1105)
	for i := range 1100 {
		queryIDs = append(queryIDs, fmt.Sprintf("batch-req-%04d", i))
	}
	queryIDs = append(queryIDs, "", "batch-req-0001", "batch-req-0599", "missing-id")
	got, err := store.ExistingRequestIDsFor(queryIDs)
	if err != nil {
		t.Fatalf("ExistingRequestIDsFor: %v", err)
	}
	if len(got) != 600 {
		t.Fatalf("ExistingRequestIDsFor count=%d, want 600", len(got))
	}
	if !got["batch-req-0000"] || !got["batch-req-0599"] || got["batch-req-0600"] || got["missing-id"] {
		t.Fatalf("ExistingRequestIDsFor membership mismatch")
	}
}

func TestHTTPLogListByReqID(t *testing.T) {
	SetFailureDiagnosticRetentionDays(DefaultFailureDiagnosticRetentionDays)
	t.Cleanup(func() { SetFailureDiagnosticRetentionDays(DefaultFailureDiagnosticRetentionDays) })
	s := memHTTPLogStore(t)
	now := time.Now().Unix()

	recs := []HTTPLogRecord{
		{TS: now - 10, RequestID: "trace-req-1", Scope: "express", NodeName: "n1", StatusCode: 500, Success: false, Error: "upstream 500", ElapsedMs: 120},
		{TS: now - 5, RequestID: "trace-req-1", Scope: FailureDiagnosticScope, StatusCode: 500, Success: false, ResponseBody: `{"outcome":{"status":500}}`, ElapsedMs: 250},
		{TS: now - 20, RequestID: "trace-req-1", Scope: "express", NodeName: "n0", StatusCode: 429, Success: false, Error: "rate limited", ElapsedMs: 80},
		{TS: now - failureDiagnosticLifetimeSeconds() - 60, RequestID: "trace-req-1", Scope: FailureDiagnosticScope, StatusCode: 502, Success: false},
		{TS: now - 1, RequestID: "trace-req-other", Scope: "express", StatusCode: 200, Success: true},
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	got, err := s.ListByReqID("trace-req-1", 50)
	if err != nil {
		t.Fatalf("ListByReqID: %v", err)
	}
	// 应返回 3 条（排除其他 req_id 与超过保留窗口的过期诊断），且按 ts ASC, id ASC 升序。
	if len(got) != 3 {
		t.Fatalf("len=%d, want 3: %+v", len(got), got)
	}
	if got[0].TS != now-20 || got[0].StatusCode != 429 {
		t.Fatalf("got[0]=%+v, want earliest ts=%d status=429", got[0], now-20)
	}
	if got[1].TS != now-10 || got[1].Scope != "express" {
		t.Fatalf("got[1]=%+v, want middle express log", got[1])
	}
	if got[2].TS != now-5 || got[2].Scope != FailureDiagnosticScope {
		t.Fatalf("got[2]=%+v, want diagnostic log last", got[2])
	}

	// limit 与空参数验证。
	limited, err := s.ListByReqID("trace-req-1", 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limited len=%d err=%v, want 2", len(limited), err)
	}
	empty, err := s.ListByReqID("   ", 10)
	if err != nil || len(empty) != 0 {
		t.Fatalf("blank req_id len=%d err=%v", len(empty), err)
	}
}

func TestHTTPLogPruneOversizedDiagnostics(t *testing.T) {
	s := memHTTPLogStore(t)
	now := time.Now().Unix()

	// 200 个中文字符 = 600 UTF-8 字节（证明按字节而非字符数判定）。
	cnHeavy := string(make([]byte, 0))
	for range 200 {
		cnHeavy += "中"
	}
	recs := []HTTPLogRecord{
		{TS: now, RequestID: "diag-small", Scope: FailureDiagnosticScope, ResponseBody: "small-payload"},
		{TS: now, RequestID: "diag-oversized-cn", Scope: FailureDiagnosticScope, FinalURL: "/api", ResponseBody: cnHeavy},
		{TS: now, RequestID: "express-huge", Scope: "express", ResponseBody: cnHeavy + cnHeavy},
	}
	if err := s.InsertBatch(recs); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// maxBytes <= 0 不删除任何记录。
	if del, freed, err := s.PruneOversizedDiagnostics(0); err != nil || del != 0 || freed != 0 {
		t.Fatalf("maxBytes=0 got del=%d freed=%d err=%v", del, freed, err)
	}

	// 阈值 500 字节：仅命中 diag-oversized-cn (4 + 600 = 604 字节)，不删 diag-small 与 express-huge。
	del, freed, err := s.PruneOversizedDiagnostics(500)
	if err != nil {
		t.Fatalf("PruneOversizedDiagnostics: %v", err)
	}
	if del != 1 || freed != 604 {
		t.Fatalf("got del=%d freed=%d, want 1/604", del, freed)
	}

	pg, err := s.History(1, 20, HTTPLogFilter{})
	if err != nil || pg.Total != 2 {
		t.Fatalf("remaining total=%d err=%v, want 2", pg.Total, err)
	}
	for _, item := range pg.Items {
		if item.RequestID == "diag-oversized-cn" {
			t.Fatal("oversized diagnostic record should have been deleted")
		}
	}
}
