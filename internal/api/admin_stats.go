package api

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

var (
	//nolint:gochecknoglobals // 未注入统计存储时使用的内存存储实例
	memStoreOnce sync.Once
	memStore     *db.UsageStore
)

// nonNilSlice 确保空切片在 JSON 序列化时输出 [] 而非 null。
func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// adminGetStats 返回统计聚合：实时快照 + 今日/累计/所选窗口汇总 + 按模型/Key/节点分组 + 趋势序列。
// 支持可选查询参数 ?days=N（默认 30 天，0 表示全部保留窗口，支持 1、7、14、30、90 等）。
func (adm *AdminHandler) adminGetStats(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	days := int64(30)
	if r != nil && r.URL != nil {
		if v := strings.TrimSpace(r.URL.Query().Get("days")); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n <= 3650 {
				days = n
			}
		}
	}

	now := tz.Now()
	startOfToday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	to := now.Unix() + 1

	allFrom := now.Unix() - int64(stats.RetentionDays())*86400
	if allFrom < 0 {
		allFrom = 0
	}
	from := allFrom
	if days > 0 {
		from = now.Unix() - days*86400
		if from < 0 {
			from = 0
		}
	}

	today, errToday := store.Aggregate(startOfToday, to)
	if errToday != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询今日统计失败: "+errToday.Error()))
		return
	}
	all, errAll := store.Aggregate(allFrom, to)
	if errAll != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询累计统计失败: "+errAll.Error()))
		return
	}
	windowSummary := all
	if from != allFrom {
		var errWin error
		windowSummary, errWin = store.Aggregate(from, to)
		if errWin != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("查询区间汇总失败: "+errWin.Error()))
			return
		}
	}
	byModel, errModel := store.ByModel(from, to)
	if errModel != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("按模型查询统计失败: "+errModel.Error()))
		return
	}
	byKey, errKey := store.ByKey(from, to)
	if errKey != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("按密钥查询统计失败: "+errKey.Error()))
		return
	}
	byNode, errNode := store.ByNode(from, to)
	if errNode != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("按节点查询统计失败: "+errNode.Error()))
		return
	}
	adm.enrichNodeRows(byNode)
	bucketSec := int64(86400)
	if r != nil && r.URL != nil && strings.EqualFold(r.URL.Query().Get("bucket"), "hour") {
		bucketSec = 3600
	} else if days == 1 {
		bucketSec = 3600
	}
	history, errHist := store.DailySeriesInLocation(from, to, bucketSec, tz.Location())
	if errHist != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询统计趋势失败: "+errHist.Error()))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"days":           days,
		"bucket":         bucketSec,
		"realtime":       stats.Snapshot(),
		"runtime":        metricsBody(),
		"today":          today,
		"all":            all,
		"window_summary": windowSummary,
		"by_model":       nonNilSlice(byModel),
		"by_key":         nonNilSlice(byKey),
		"by_node":        nonNilSlice(byNode),
		"history":        nonNilSlice(history),
	})
}

// nodeFlagSets 一次性返回当前处于防删锁 / 禁用状态的节点 URI 集合，
// 供统计接口把行内状态带给前端（概览表里可直接在行内防删、禁用）。
// 节点池未注入时两者均为 nil（nil map 读取恒为 false，等价"未置位"）。
func (adm *AdminHandler) nodeFlagSets() (locked, disabled map[string]bool) {
	if adm.deps.Exit == nil {
		return nil, nil
	}
	for _, n := range adm.deps.Exit.LoadNodes() {
		if n.Locked {
			if locked == nil {
				locked = make(map[string]bool)
			}
			locked[n.RawURI] = true
		}
		if n.Disabled {
			if disabled == nil {
				disabled = make(map[string]bool)
			}
			disabled[n.RawURI] = true
		}
	}
	return locked, disabled
}

// enrichNodeRows 为按节点分组的统计行补齐 raw_uri、锁定状态与禁用状态；记录中无 URI 时按节点名称反查。
func (adm *AdminHandler) enrichNodeRows(rows []db.UsageRow) {
	if adm.deps.Exit == nil {
		return
	}
	locked, disabled := adm.nodeFlagSets()
	for i := range rows {
		if rows[i].RawURI == "" {
			rows[i].RawURI = adm.deps.Exit.URIForName(rows[i].Name)
		}
		rows[i].Locked = locked[rows[i].RawURI]
		rows[i].Disabled = disabled[rows[i].RawURI]
	}
}

// adminGetNodeStats 返回指定时间窗口内按代理节点聚合的请求统计（含防删锁状态），
// 供概览「节点统计」子标签使用。query 参数 days：0 或缺省表示"全部"
// （下界取保留期，与 adminGetStats 的累计口径一致）。
func (adm *AdminHandler) adminGetNodeStats(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	days := int64(0)
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n <= 3650 {
			days = n
		}
	}
	now := time.Now()
	var from int64
	if days > 0 {
		from = now.Unix() - days*86400
	} else {
		from = now.Unix() - int64(stats.RetentionDays())*86400
		if from < 0 {
			from = 0
		}
	}
	byNode, err := store.ByNode(from, now.Unix()+1)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询节点统计失败: "+err.Error()))
		return
	}
	adm.enrichNodeRows(byNode)
	writeJSON(w, http.StatusOK, map[string]any{
		"days":    days,
		"by_node": nonNilSlice(byNode),
	})
}

// nodeStatKey 返回节点统计分组键：优先使用记录中的 URI，缺失时按节点名反查，仍未命中则使用节点名。
func (adm *AdminHandler) nodeStatKey(name, uri string) string {
	if uri != "" {
		return uri
	}
	if adm.deps.Exit != nil && name != "" {
		if u := adm.deps.Exit.URIForName(name); u != "" {
			return u
		}
	}
	return name
}

// adminResetStats 清空全部统计记录。
func (adm *AdminHandler) adminResetStats(w http.ResponseWriter, _ *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	n, err := store.ResetAll()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("重置统计失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

// adminGetStatsHistory 返回按天/按小时聚合的趋势序列。
// query 参数 days 控制窗口天数（默认 30）；bucket 控制桶粒度：hour 或 day（默认 day）。
func (adm *AdminHandler) adminGetStatsHistory(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	days := int64(30)
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 3650 {
			days = n
		}
	}
	bucketSec := int64(86400)
	if strings.EqualFold(r.URL.Query().Get("bucket"), "hour") {
		bucketSec = 3600
	}
	now := tz.Now()
	from := now.Unix() - days*86400
	series, err := store.DailySeriesInLocation(from, now.Unix()+1, bucketSec, tz.Location())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询统计趋势失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"series": nonNilSlice(series), "bucket": bucketSec})
}

// calcRecordStartedAt 根据完成时间戳 ts（Unix 秒）与总耗时 totalMs（毫秒）推导请求发起时间（Unix 秒），
// 采用四舍五入并保证结果非负且不超过 ts。
func calcRecordStartedAt(ts, totalMs int64) int64 {
	if ts <= 0 {
		return 0
	}
	if totalMs <= 0 {
		return ts
	}
	durSec := (totalMs + 500) / 1000
	if durSec >= ts {
		return 0
	}
	return ts - durSec
}

// adminGetHistoryRecords 返回按时间倒序分页的请求记录列表。
// query 参数：page（从 1 起，默认 1）、limit（默认 20，上限 200）。
func (adm *AdminHandler) adminGetHistoryRecords(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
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
	pg, err := store.History(page, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询请求记录失败: "+err.Error()))
		return
	}

	// 单次批量补齐本页项目昵称与 Discord 展示名（零 N+1）。
	projectIDs := make([]string, 0, len(pg.Items))
	discordIDs := make([]string, 0, len(pg.Items))
	for _, it := range pg.Items {
		if it.UseID != "" {
			projectIDs = append(projectIDs, it.UseID)
		}
		if it.DiscordUserID != "" {
			discordIDs = append(discordIDs, it.DiscordUserID)
		}
	}
	nicknames, dcUsers := adm.batchLookupDisplayNames(r.Context(), store, projectIDs, discordIDs)

	items := make([]map[string]any, 0, len(pg.Items))
	for _, it := range pg.Items {
		projectNick := nicknames[it.UseID]
		dcDisplayName := ""
		dcUsername := ""
		if it.DiscordUserID != "" {
			if info, found := dcUsers[it.DiscordUserID]; found {
				dcDisplayName = discordDisplayName(info.Username, info.GlobalName, info.GuildNick, info.DiscordUserID)
				dcUsername = info.Username
			}
		}
		items = append(items, map[string]any{
			"id":                      it.ID,
			"ts":                      it.TS,
			"started_at":              calcRecordStartedAt(it.TS, it.TotalMs),
			"req_id":                  it.ReqID,
			"model":                   it.Model,
			"requested_model":         it.RequestedModel,
			"family":                  it.Family,
			"api_key_name":            it.APIKeyName,
			"useid":                   it.UseID,
			"client_ip":               it.ClientIP,
			"discord_user_id":         it.DiscordUserID,
			"project_nickname":        projectNick,
			"discord_display_name":    dcDisplayName,
			"discord_username":        dcUsername,
			"node_name":               it.NodeName,
			"node_uri":                it.NodeURI,
			"streaming":               it.Streaming,
			"response_mode":           it.ResponseMode,
			"anti_truncate":           it.AntiTruncate,
			"anti_truncate_transport": it.AntiTruncateTransport,
			"tool_transport_audit":    it.ToolTransportAudit,
			"integrity":               it.Integrity,
			"success":                 it.Success,
			"status_code":             it.StatusCode,
			"error_reason":            it.ErrorReason,
			"local_intercept":         it.LocalIntercept,
			"prompt_tokens":           it.PromptTokens,
			"candidates_tokens":       it.CandidatesTokens,
			"total_tokens":            it.TotalTokens,
			"total_ms":                it.TotalMs,
			"ttfb_ms":                 it.TTFBMs,
			"upstream_ttfb_ms":        it.UpstreamTTFBMs,
			"attempt_ttfb_ms":         it.AttemptTTFBMs,
			"finish_reason":           it.FinishReason,
			"continuation_triggered":  it.ContinuationTriggered,
			"continuation_segments":   it.ContinuationSegments,
			"output_ms":               it.OutputMs,
			"channel":                 it.Channel,
			"usage_source":            it.UsageSource,
			"cached_tokens":           it.CachedTokens,
			"thought_tokens":          it.ThoughtTokens,
			"tool_input_tokens":       it.ToolInputTokens,
			"usage_metadata":          it.UsageMetadata,
			"cost_usd":                it.CostUSD,
			"cost_details":            it.CostDetails,
			"cost_cny":                it.CostCNY,
			"exchange_rate":           it.ExchangeRate,
			"personal_direct":         it.PersonalDirect,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": pg.Total,
		"page":  pg.Page,
		"limit": pg.Limit,
	})
}

// adminGetRacingStats 返回竞速统计：按节点聚合 + 按时间桶的成功率序列。
// query 参数：days（窗口天数，默认 1；0 表示"全部"，下界取保留期）、bucket（hour|day，默认 hour）。
// 口径：一次批量竞速只有胜出者算成功，其余候选（lost/collect/timeout/error）一律视为不成功，
// 故成功率 = wins / attempts。用途：判断各节点竞速胜率，并结合时间区间定位高胜率时段。
func (adm *AdminHandler) adminGetRacingStats(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	days := int64(1)
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n <= 3650 {
			days = n
		}
	}
	bucketSec := int64(3600)
	if strings.EqualFold(r.URL.Query().Get("bucket"), "day") {
		bucketSec = 86400
	}
	now := time.Now()
	var from int64
	if days > 0 {
		from = now.Unix() - days*86400
	} else {
		// days=0 表示"全部"：下界取保留期，与节点统计口径一致。
		from = now.Unix() - int64(stats.RetentionDays())*86400
		if from < 0 {
			from = 0
		}
	}
	to := now.Unix() + 1

	byNode, err := store.RaceByNode(from, to)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询节点竞速统计失败: "+err.Error()))
		return
	}
	series, err := store.RaceSeries(from, to, bucketSec)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询竞速趋势统计失败: "+err.Error()))
		return
	}
	// 竞速按节点行同样补上防删锁/禁用状态，供概览 Racing 面板的行内操作使用。
	locked, disabled := adm.nodeFlagSets()
	rows := make([]map[string]any, 0, len(byNode))
	var totAttempts, totWins, totLost, totCollects, totTimeouts, totErrors int
	for _, st := range byNode {
		totAttempts += st.Attempts
		totWins += st.Wins
		totLost += st.Lost
		totCollects += st.Collects
		totTimeouts += st.Timeouts
		totErrors += st.Errors
		rows = append(rows, map[string]any{
			"name":     st.Name,
			"raw_uri":  st.RawURI,
			"locked":   locked[st.RawURI],
			"disabled": disabled[st.RawURI],
			"attempts": st.Attempts,
			"wins":     st.Wins,
			"lost":     st.Lost,
			"collects": st.Collects,
			"timeouts": st.Timeouts,
			"errors":   st.Errors,
			"avg_ms":   st.AvgMs,
		})
	}
	pts := make([]map[string]any, 0, len(series))
	for _, p := range series {
		pts = append(pts, map[string]any{
			"ts":       p.Ts,
			"attempts": p.Attempts,
			"wins":     p.Wins,
			"lost":     p.Lost,
			"collects": p.Collects,
			"timeouts": p.Timeouts,
			"errors":   p.Errors,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"days":   days,
		"bucket": bucketSec,
		"summary": map[string]any{
			"attempts": totAttempts,
			"wins":     totWins,
			"lost":     totLost,
			"collects": totCollects,
			"timeouts": totTimeouts,
			"errors":   totErrors,
		},
		"by_node":  rows,
		"series":   pts,
		"realtime": stats.Snapshot(),
	})
}

// adminResetRacingStats 清空竞速统计记录。
func (adm *AdminHandler) adminResetRacingStats(w http.ResponseWriter, _ *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	n, err := store.ResetRaceAll()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("重置竞速统计失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

// usageStore 返回注入的统计存储；未注入时使用进程内内存存储实例。
func (adm *AdminHandler) usageStore() *db.UsageStore {
	if s := adm.deps.Stats; s != nil {
		return s
	}
	memStoreOnce.Do(func() {
		if m, err := db.NewMemoryStore(); err == nil {
			memStore = m
		}
	})
	return memStore
}

// requireUsageStore 检查统计存储是否可用；不可用时写入 500 并返回 false。
func (adm *AdminHandler) requireUsageStore(w http.ResponseWriter) (*db.UsageStore, bool) {
	s := adm.usageStore()
	if s == nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("统计存储未初始化"))
		return nil, false
	}
	return s, true
}
