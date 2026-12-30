package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const (
	adminGatewayBlocksDefaultLimit = 50
	adminGatewayBlocksMaxLimit     = 200
)

type adminGatewayBlockItemView struct {
	db.GatewayBlockEvent
	IPBlocked bool `json:"ip_blocked"`
}

func parseGatewayBlockBoolParam(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func normalizedGatewayBlockCounts(raw map[string]int64) map[string]int64 {
	out := map[string]int64{
		db.GatewayBlockCatAuth:        0,
		db.GatewayBlockCatDiscord:     0,
		db.GatewayBlockCatIPBlacklist: 0,
		db.GatewayBlockCatProbe:       0,
		db.GatewayBlockCatRateLimit:   0,
		db.GatewayBlockCatNoise:       0,
	}
	for k, v := range raw {
		out[k] = v
	}
	return out
}

func (adm *AdminHandler) adminGetGatewayBlocks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	if adm.gatewayBlocks != nil {
		_ = adm.gatewayBlocks.Flush(r.Context())
	}

	qValues := r.URL.Query()
	category := strings.ToLower(strings.TrimSpace(qValues.Get("category")))
	if category != "" && !isValidGatewayBlockCategory(category) {
		writeJSON(w, http.StatusBadRequest, adminErr("无效的拦截分类，仅支持 auth、discord、ip_blacklist、probe、rate_limit 或 noise"))
		return
	}
	includeNoise := parseGatewayBlockBoolParam(qValues.Get("include_noise"))
	if category == db.GatewayBlockCatNoise {
		includeNoise = true
	}

	limit := adminGatewayBlocksDefaultLimit
	if rawLimit := strings.TrimSpace(qValues.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("limit 必须为正整数"))
			return
		}
		limit = min(n, adminGatewayBlocksMaxLimit)
	}
	offset := 0
	if rawOffset := strings.TrimSpace(qValues.Get("offset")); rawOffset != "" {
		n, err := strconv.Atoi(rawOffset)
		if err != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("offset 必须为非负整数"))
			return
		}
		offset = n
	}

	res, err := store.ListGatewayBlockEvents(r.Context(), db.GatewayBlockQuery{
		Category:     category,
		IncludeNoise: includeNoise,
		IP:           strings.TrimSpace(qValues.Get("ip")),
		Keyword:      strings.TrimSpace(qValues.Get("q")),
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询门外拦截记录失败: "+err.Error()))
		return
	}

	blockedCache := make(map[string]bool, len(res.Items))
	items := make([]adminGatewayBlockItemView, 0, len(res.Items))
	for _, ev := range res.Items {
		ip := strings.TrimSpace(ev.ClientIP)
		blocked := false
		if ip != "" {
			if cached, exists := blockedCache[ip]; exists {
				blocked = cached
			} else {
				blocked = adm.isIPCurrentlyBlocked(r.Context(), ip)
				blockedCache[ip] = blocked
			}
		}
		items = append(items, adminGatewayBlockItemView{
			GatewayBlockEvent: ev,
			IPBlocked:         blocked,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"items":  items,
		"total":  res.Total,
		"counts": normalizedGatewayBlockCounts(res.Counts),
		"limit":  limit,
		"offset": offset,
	})
}

func (adm *AdminHandler) adminClearGatewayBlocks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	if adm.gatewayBlocks != nil {
		_ = adm.gatewayBlocks.Flush(r.Context())
	}

	category := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("category")))
	if category == "" && r.Body != nil {
		var body struct {
			Category string `json:"category"`
		}
		if err := decodeOptionalJSON(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
			return
		}
		category = strings.ToLower(strings.TrimSpace(body.Category))
	}
	if category != "" && !isValidGatewayBlockCategory(category) {
		writeJSON(w, http.StatusBadRequest, adminErr("无效的拦截分类，仅支持 auth、discord、ip_blacklist、probe、rate_limit 或 noise"))
		return
	}

	deleted, err := store.ClearGatewayBlockEvents(r.Context(), category)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("清空门外拦截记录失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"category": category,
		"deleted":  deleted,
	})
}
