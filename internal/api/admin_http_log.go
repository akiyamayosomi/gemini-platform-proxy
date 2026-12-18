package api

import (
	"net/http"
	"strconv"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

// adminGetHTTPLog 返回 http_log 分页列表（时间倒序），支持按成功/失败、request_id、scope 筛选。
// query 参数：page（默认 1）、limit（默认 20，上限 200）、success（1/0）、request_id、scope。
func (adm *AdminHandler) adminGetHTTPLog(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}
	page := 1
	limit := 20
	if v := r.URL.Query().Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	filter := httpLogQueryFilter(r)

	pg, err := store.History(page, limit, filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询 HTTP 日志失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNilSlice(pg.Items),
		"total": pg.Total,
		"page":  pg.Page,
		"limit": pg.Limit,
	})
}

// adminResetHTTPLog 一键清空 http_log 全部记录。
func (adm *AdminHandler) adminResetHTTPLog(w http.ResponseWriter, _ *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}
	n, err := store.ResetAll()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("清空 HTTP 日志失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

// adminGetHTTPLogDetail 返回单条 http-log 完整详情（含 URL/headers/body）。
func (adm *AdminHandler) adminGetHTTPLogDetail(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireHTTPLogStore(w)
	if !ok {
		return
	}
	idStr := r.URL.Query().Get("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少有效的 id 参数"))
		return
	}
	rec, found, err := store.ByID(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询 HTTP 日志详情失败: "+err.Error()))
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, adminErr("HTTP 日志记录不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": rec})
}

// requireHTTPLogStore 检查 HTTP 日志存储是否已初始化；未初始化时写入 500 并返回 false。
func (adm *AdminHandler) requireHTTPLogStore(w http.ResponseWriter) (*db.HTTPLogStore, bool) {
	if adm.deps.HTTPLog == nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("HTTP 日志存储未初始化"))
		return nil, false
	}
	return adm.deps.HTTPLog, true
}
