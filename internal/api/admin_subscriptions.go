package api

import (
	"bytes"
	"encoding/json"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func safeSubscriptionError(err error, rawURL string) string {
	return strings.ReplaceAll(err.Error(), rawURL, "[订阅地址]")
}
func (adm *AdminHandler) adminSubscriptions(w http.ResponseWriter, r *http.Request) {
	if adm.deps.Stats == nil || adm.subscriptions == nil {
		writeJSON(w, 503, adminErr("订阅存储未初始化"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		sources, err := adm.deps.Stats.Subscriptions()
		if err != nil {
			writeJSON(w, 500, adminErr("读取订阅列表失败"))
			return
		}
		next := map[int64]int64{}
		settings := config.Subscription(adm.cfg)
		if settings.AutoRefresh {
			nextRun := nextSubscriptionRun(time.Now(), settings.DailyTimes).Unix()
			for _, source := range sources {
				if source.Enabled {
					next[source.ID] = nextRun
				}
			}
		}
		writeJSON(w, 200, map[string]any{
			"sources":    sources,
			"next_fetch": next,
			"settings": map[string]any{
				"auto_refresh":     settings.AutoRefresh,
				"daily_time":       settings.DailyTime,
				"daily_times":      nonNilSlice(settings.DailyTimes),
				"enable_and_test":  settings.EnableAndTest,
				"delete_threshold": settings.DeleteThreshold,
				"delete_mode":      settings.DeleteMode,
			},
		})
	case http.MethodPost, http.MethodPut:
		rawBody, errRead := io.ReadAll(r.Body)
		if errRead != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("请求体读取失败"))
			return
		}
		if r.Method == http.MethodPut && isSubscriptionSettingsPayload(rawBody) {
			adm.adminPutSubscriptionSettings(w, rawBody)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(rawBody))
		var source db.SubscriptionSource
		if !adm.decodeAdminBody(w, r, &source) {
			return
		}
		source.Name = strings.TrimSpace(source.Name)
		source.URL = strings.TrimSpace(source.URL)
		parsed, err := url.Parse(source.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			writeJSON(w, 400, adminErr("订阅地址须为 HTTP/HTTPS URL"))
			return
		}
		parsed.Fragment = ""
		source.URL = parsed.String()
		if source.Name == "" {
			source.Name = parsed.Hostname()
		}
		if source.ID < 0 {
			writeJSON(w, 400, adminErr("无效订阅编号"))
			return
		}
		adm.subscriptions.sourceMu.Lock()
		id, err := adm.deps.Stats.SaveSubscription(source)
		adm.subscriptions.sourceMu.Unlock()
		if err != nil {
			writeJSON(w, 400, adminErr("保存失败：地址重复、编号不存在或数据库错误"))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "id": id})
	case http.MethodDelete:
		var body struct {
			ID int64 `json:"id"`
		}
		if !adm.decodeAdminBody(w, r, &body) {
			return
		}
		if body.ID < 1 {
			writeJSON(w, 400, adminErr("无效订阅编号"))
			return
		}
		adm.subscriptions.sourceMu.Lock()
		err := adm.deps.Stats.DeleteSubscription(body.ID)
		adm.subscriptions.sourceMu.Unlock()
		if err != nil {
			writeJSON(w, 500, adminErr("删除订阅源失败"))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		adm.adminMethodNotAllowed(w)
	}
}

func isSubscriptionSettingsPayload(rawBody []byte) bool {
	var m map[string]any
	if json.Unmarshal(rawBody, &m) != nil || len(m) == 0 {
		return false
	}
	if _, hasURL := m["url"]; hasURL {
		return false
	}
	for _, k := range []string{
		"settings", "daily_times", "daily_time",
		"subscription_daily_times", "subscription_daily_time",
		"auto_refresh", "enable_and_test", "delete_threshold", "delete_mode",
	} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func (adm *AdminHandler) adminPutSubscriptionSettings(w http.ResponseWriter, rawBody []byte) {
	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求参数格式无效"))
		return
	}
	if nested, ok := payload["settings"].(map[string]any); ok {
		payload = nested
	}
	updates := map[string]any{}
	if rawAuto, exists := payload["auto_refresh"]; exists {
		b, ok := rawAuto.(bool)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("auto_refresh 必须是布尔值"))
			return
		}
		updates["subscription_auto_refresh"] = b
	} else if rawAuto, exists := payload["subscription_auto_refresh"]; exists {
		b, ok := rawAuto.(bool)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("subscription_auto_refresh 必须是布尔值"))
			return
		}
		updates["subscription_auto_refresh"] = b
	}
	if rawEnable, exists := payload["enable_and_test"]; exists {
		b, ok := rawEnable.(bool)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("enable_and_test 必须是布尔值"))
			return
		}
		updates["subscription_enable_and_test"] = b
	} else if rawEnable, exists := payload["subscription_enable_and_test"]; exists {
		b, ok := rawEnable.(bool)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("subscription_enable_and_test 必须是布尔值"))
			return
		}
		updates["subscription_enable_and_test"] = b
	}
	if rawThr, exists := payload["delete_threshold"]; exists {
		f, ok := rawThr.(float64)
		if !ok || math.Trunc(f) != f || math.IsInf(f, 0) || f < 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("delete_threshold 必须是非负整数"))
			return
		}
		updates["probe_delete_threshold"] = int(f)
	} else if rawThr, exists := payload["probe_delete_threshold"]; exists {
		f, ok := rawThr.(float64)
		if !ok || math.Trunc(f) != f || math.IsInf(f, 0) || f < 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("probe_delete_threshold 必须是非负整数"))
			return
		}
		updates["probe_delete_threshold"] = int(f)
	}
	if rawMode, exists := payload["delete_mode"]; exists {
		s, ok := rawMode.(string)
		if !ok || (s != "total" && s != "consecutive") {
			writeJSON(w, http.StatusBadRequest, adminErr("测速失败删除口径必须为 total 或 consecutive"))
			return
		}
		updates["probe_delete_mode"] = s
	} else if rawMode, exists := payload["probe_delete_mode"]; exists {
		s, ok := rawMode.(string)
		if !ok || (s != "total" && s != "consecutive") {
			writeJSON(w, http.StatusBadRequest, adminErr("测速失败删除口径必须为 total 或 consecutive"))
			return
		}
		updates["probe_delete_mode"] = s
	}

	rawTimesVal, hasDailyTimes := payload["daily_times"]
	if !hasDailyTimes {
		rawTimesVal, hasDailyTimes = payload["subscription_daily_times"]
	}
	if hasDailyTimes {
		list, ok := rawTimesVal.([]any)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("每日订阅拉取时间必须是字符串数组"))
			return
		}
		times, err := parseStrictSubscriptionDailyTimes(list)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
			return
		}
		updates["subscription_daily_times"] = times
		updates["subscription_daily_time"] = times[0]
	}

	rawSingleVal, hasDailyTime := payload["daily_time"]
	if !hasDailyTime {
		rawSingleVal, hasDailyTime = payload["subscription_daily_time"]
	}
	if hasDailyTime {
		s, ok := rawSingleVal.(string)
		if !ok {
			writeJSON(w, http.StatusBadRequest, adminErr("订阅拉取时间必须是字符串"))
			return
		}
		trimmed := strings.TrimSpace(s)
		if !config.ValidSubscriptionDailyTime(trimmed) {
			writeJSON(w, http.StatusBadRequest, adminErr("订阅拉取时间须为 HH:MM（00:00 至 23:59）"))
			return
		}
		if !hasDailyTimes {
			updates["subscription_daily_time"] = trimmed
			updates["subscription_daily_times"] = []string{trimmed}
		}
	}

	if len(updates) == 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少有效的订阅配置字段"))
		return
	}
	if err := config.WriteSettings(updates); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存订阅设置失败"))
		return
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}
	if enabled, changed := updates["subscription_auto_refresh"].(bool); changed && !enabled {
		adm.cancelAutomaticSubscription()
	}
	settings := config.Subscription(adm.cfg)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"settings": map[string]any{
			"auto_refresh":     settings.AutoRefresh,
			"daily_time":       settings.DailyTime,
			"daily_times":      nonNilSlice(settings.DailyTimes),
			"enable_and_test":  settings.EnableAndTest,
			"delete_threshold": settings.DeleteThreshold,
			"delete_mode":      settings.DeleteMode,
		},
	})
}
func (adm *AdminHandler) adminRunSubscriptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	if adm.deps.Stats == nil || adm.subscriptions == nil {
		writeJSON(w, 503, adminErr("订阅存储未初始化"))
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	sources, err := adm.deps.Stats.Subscriptions()
	if err != nil {
		writeJSON(w, 500, adminErr("读取订阅列表失败"))
		return
	}
	wanted := map[int64]bool{}
	for _, id := range body.IDs {
		wanted[id] = true
	}
	chosen := []db.SubscriptionSource{}
	for _, source := range sources {
		if source.Enabled && (len(wanted) == 0 || wanted[source.ID]) {
			chosen = append(chosen, source)
		}
	}
	if len(chosen) == 0 {
		writeJSON(w, 400, adminErr("没有已启用的订阅源"))
		return
	}
	if !adm.startSubscriptionJob(chosen) {
		writeJSON(w, 409, adminErr("已有订阅拉取或批量测速任务正在运行"))
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "sources": len(chosen)})
}
func (adm *AdminHandler) adminResetProbeCounts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	if adm.deps.Stats == nil {
		writeJSON(w, 503, adminErr("测速统计存储未初始化"))
		return
	}
	// 获取测速任务互斥锁，避免重置操作与正在进行的测速结果写入交错。
	_, finish, ok := adm.beginNodeTestTask(adm.subscriptionContext(), 0)
	if !ok {
		writeJSON(w, 409, adminErr("请在测速任务结束后重置记录"))
		return
	}
	defer finish()
	if err := adm.deps.Stats.ResetProbeCounts(); err != nil {
		writeJSON(w, 500, adminErr("重置测速记录失败"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": "已重置测速失败计数及自动清理记录；下次订阅允许重新导入"})
}
