package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

// adminExportHTTPLog 导出 http_log 记录（JSON/CSV 下载）。
// query 参数：format（json 默认 / csv）、days（默认按保留窗口）、success、request_id、scope、limit。
func (adm *AdminHandler) adminExportHTTPLog(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "json"
	}
	days := int64(0)
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			days = n
		}
	}
	limit := 100000
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100000 {
			limit = n
		}
	}
	from := int64(0)
	if days > 0 {
		from = time.Now().Unix() - days*86400
	}
	filter := httpLogQueryFilter(r)
	recs, err := store.ExportAll(from, filter, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("导出 HTTP 日志失败: "+err.Error()))
		return
	}

	switch format {
	case "csv":
		adminExportHTTPLogCSV(w, recs)
	default:
		adminExportHTTPLogJSON(w, recs)
	}
}

func adminExportHTTPLogJSON(w http.ResponseWriter, recs []db.HTTPLogRecord) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="http-log-`+tz.Now().Format("20060102-150405")+`.json"`)
	items := nonNilSlice(recs)
	data, err := jsonx.Marshal(map[string]any{"exported_at": time.Now().Unix(), "count": len(items), "items": items})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

func adminExportHTTPLogCSV(w http.ResponseWriter, recs []db.HTTPLogRecord) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="http-log-`+tz.Now().Format("20060102-150405")+`.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "ts", "time", "request_id", "scope", "node_uri", "node_name", "peer_ip",
		"tcp_reused", "http_version", "http_status_code", "http_result", "error",
		"response_code", "response_result", "response_error_type", "response_error_message",
		"elapsed_ms", "final_url"})
	for _, rec := range recs {
		httpResult := "0"
		if rec.Success {
			httpResult = "1"
		}
		_ = cw.Write([]string{
			strconv.FormatInt(rec.ID, 10),
			strconv.FormatInt(rec.TS, 10),
			tz.Unix(rec.TS).Format("2006-01-02 15:04:05"),
			rec.RequestID, rec.Scope, rec.NodeURI, rec.NodeName, rec.PeerIP,
			boolStr(rec.TCPReused), rec.HTTPVersion,
			strconv.Itoa(rec.StatusCode), httpResult, rec.Error,
			strconv.Itoa(rec.ResponseCode), rec.ResponseResult, rec.ResponseErrorType, rec.ResponseErrorMessage,
			strconv.FormatInt(rec.ElapsedMs, 10), rec.FinalURL,
		})
	}
	cw.Flush()
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// adminImportHTTPLog 导入 http_log JSON（用于合并分析）。按 request_id 幂等跳过已存在记录。
// 请求体：{"items":[ {record 字段...}, ... ]} 或直接 [ {record...} ]。
func (adm *AdminHandler) adminImportHTTPLog(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}
	const maxImportBytes = 32 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, maxImportBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("读取导入内容失败: "+err.Error()))
		return
	}
	if len(body) > maxImportBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, adminErr("导入文件不能超过 32MB"))
		return
	}
	if len(body) == 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("导入内容为空"))
		return
	}

	// 支持 {items:[...]} 与顶层数组两种格式。
	items, err := httpLogImportItems(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("解析导入 JSON 失败: "+err.Error()))
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("导入记录列表为空"))
		return
	}
	if len(items) > 5000 {
		writeJSON(w, http.StatusBadRequest, adminErr("单次最多导入 5000 条记录"))
		return
	}

	// 按候选 request_id 集合分批查重，跳过已存在的记录。
	candidateIDs := make([]string, 0, len(items))
	for i := range items {
		if items[i].RequestID == "" {
			items[i].RequestID = fmt.Sprintf("import-%d-%d", time.Now().UnixNano(), i)
		}
		candidateIDs = append(candidateIDs, items[i].RequestID)
	}
	existing, err := store.ExistingRequestIDsFor(candidateIDs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("检查已存在日志记录失败: "+err.Error()))
		return
	}
	inserted := 0
	skipped := 0
	batch := make([]db.HTTPLogRecord, 0, len(items))
	seenInBatch := make(map[string]bool, len(items))
	for _, rec := range items {
		if existing[rec.RequestID] || seenInBatch[rec.RequestID] {
			skipped++
			continue
		}
		seenInBatch[rec.RequestID] = true
		if rec.TS == 0 {
			rec.TS = time.Now().Unix()
		}
		batch = append(batch, rec)
		inserted++
	}
	if len(batch) > 0 {
		if err := store.InsertBatch(batch); err != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("写入导入日志失败: "+err.Error()))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "inserted": inserted, "skipped": skipped})
}

// httpLogImportItems 解析导入 JSON，支持 {items:[...]} 与顶层数组格式。
func httpLogImportItems(body []byte) ([]db.HTTPLogRecord, error) {
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		var arr []db.HTTPLogRecord
		if err := json.Unmarshal(body, &arr); err != nil {
			return nil, err
		}
		return arr, nil
	}
	var wrapper struct {
		Items []db.HTTPLogRecord `json:"items"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Items, nil
}

// httpLogQueryFilter 从请求 query 构造 HTTP 日志过滤条件（导出/列表共用）。
func httpLogQueryFilter(r *http.Request) db.HTTPLogFilter {
	filter := db.HTTPLogFilter{
		RequestID: r.URL.Query().Get("request_id"),
		Scope:     r.URL.Query().Get("scope"),
		NodeName:  r.URL.Query().Get("node"),
		PeerIP:    r.URL.Query().Get("peer_ip"),
		ErrorType: r.URL.Query().Get("error_type"),
	}
	if v := r.URL.Query().Get("success"); v == "1" {
		b := true
		filter.Success = &b
	} else if v == "0" {
		b := false
		filter.Success = &b
	}
	if v := r.URL.Query().Get("http_status"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filter.HTTPStatus = n
		}
	}
	if v := r.URL.Query().Get("response_code"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filter.ResponseCode = n
		}
	}
	if v := r.URL.Query().Get("from"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			filter.FromTS = n
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			filter.ToTS = n
		}
	}
	return filter
}

// adminPruneOversizedDiagnostics 清理体积超过指定上限（KB）的历史失败诊断记录。
// 可选请求体：{ "max_kb": N }（缺省读取当前配置 FailureDiagnosticMaxKB()）。
func (adm *AdminHandler) adminPruneOversizedDiagnostics(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}

	maxKB := stats.FailureDiagnosticMaxKB()
	if adm.cfg != nil {
		maxKB = adm.cfg.FailureDiagnosticMaxKB()
	} else if adm.deps.Cfg != nil {
		maxKB = adm.deps.Cfg.FailureDiagnosticMaxKB()
	}

	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4096+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("读取请求体失败"))
			return
		}
		if len(raw) > 4096 {
			writeJSON(w, http.StatusBadRequest, adminErr("请求体过大"))
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			var body struct {
				MaxKB *float64 `json:"max_kb"`
			}
			if err := json.Unmarshal(trimmed, &body); err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
				return
			}
			if body.MaxKB != nil {
				v := *body.MaxKB
				if math.Trunc(v) != v || math.IsNaN(v) || math.IsInf(v, 0) || v > 1048576 {
					writeJSON(w, http.StatusBadRequest, adminErr("max_kb 必须是有效整数"))
					return
				}
				if v < 0 {
					writeJSON(w, http.StatusBadRequest, adminErr("max_kb 不能为负数"))
					return
				}
				maxKB = int(v)
			}
		}
	}

	if maxKB <= 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("当前诊断体积上限设为不限制，请先设置正数上限再清理"))
		return
	}

	deleted, freedBytes, err := store.PruneOversizedDiagnostics(maxKB * 1024)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("清理超限诊断记录失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"max_kb":      maxKB,
		"deleted":     deleted,
		"freed_bytes": freedBytes,
	})
}
