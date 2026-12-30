package api

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const (
	ipBlacklistMaxBatchSize = 200
	ipBlacklistMaxNoteRunes = 500
	ipBlacklistMaxTTLSec    = 10 * 365 * 86400
)

type adminIPBlacklistSummary struct {
	Total     int   `json:"total"`
	Active    int   `json:"active"`
	Expired   int   `json:"expired"`
	TotalHits int64 `json:"total_hits"`
}

func (adm *AdminHandler) ipBlacklistNow() int64 {
	if adm != nil && adm.ipBlacklist != nil {
		return adm.ipBlacklist.nowUnix()
	}
	return time.Now().Unix()
}

// isIPCurrentlyBlocked 实时判断某 IP 当前是否命中有效黑名单规则（不增加命中统计）。
func (adm *AdminHandler) isIPCurrentlyBlocked(ctx context.Context, rawIP string) bool {
	if strings.TrimSpace(rawIP) == "" {
		return false
	}
	if adm != nil && adm.ipBlacklist != nil {
		return adm.ipBlacklist.IsBlocked(rawIP)
	}
	if adm == nil || adm.deps.Stats == nil {
		return false
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	blocked, err := adm.deps.Stats.IsIPBlocked(queryCtx, rawIP, time.Now().Unix())
	return err == nil && blocked
}

func (adm *AdminHandler) adminGetIPBlacklist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	if adm.ipBlacklist != nil {
		_ = adm.ipBlacklist.FlushHits(r.Context())
	}

	now := adm.ipBlacklistNow()
	entries, err := store.ListIPBlacklist(r.Context(), now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询 IP 黑名单失败: "+err.Error()))
		return
	}

	var summary adminIPBlacklistSummary
	for _, e := range entries {
		summary.Total++
		if e.Active {
			summary.Active++
		} else {
			summary.Expired++
		}
		summary.TotalHits += e.HitCount
	}

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	filtered := make([]db.IPBlacklistEntry, 0, len(entries))
	for _, e := range entries {
		switch status {
		case "active":
			if !e.Active {
				continue
			}
		case "expired":
			if e.Active {
				continue
			}
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(e.Target), q) &&
				!strings.Contains(strings.ToLower(e.Note), q) {
				continue
			}
		}
		filtered = append(filtered, e)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"items":    filtered,
		"summary":  summary,
		"admin_ip": requestClientIP(r),
	})
}

// collectIPBlacklistTargets 解析单条/多行/逗号分隔及 targets 数组输入，返回待校验的原始目标列表。
func collectIPBlacklistTargets(single string, batch []string) []string {
	splitTargetText := func(raw string) []string {
		return strings.FieldsFunc(raw, func(r rune) bool {
			return r == '\n' || r == '\r' || r == ',' || r == '，' || r == ';' || r == '；'
		})
	}
	out := make([]string, 0, len(batch)+1)
	if strings.TrimSpace(single) != "" {
		for _, part := range splitTargetText(single) {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	for _, raw := range batch {
		for _, part := range splitTargetText(raw) {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func (adm *AdminHandler) adminAddIPBlacklist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}

	var body struct {
		Target     string   `json:"target"`
		Targets    []string `json:"targets"`
		Note       string   `json:"note"`
		TTLSeconds *int64   `json:"ttl_seconds"`
		ExpiresAt  *int64   `json:"expires_at"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}

	rawTargets := collectIPBlacklistTargets(body.Target, body.Targets)
	if len(rawTargets) == 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("请填写至少一个目标 IP 或 CIDR 网段"))
		return
	}
	if len(rawTargets) > ipBlacklistMaxBatchSize {
		writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("单次最多批量添加 %d 条 IP 黑名单规则", ipBlacklistMaxBatchSize)))
		return
	}
	if utf8.RuneCountInString(body.Note) > ipBlacklistMaxNoteRunes || containsControlChars(body.Note) {
		writeJSON(w, http.StatusBadRequest, adminErr("备注长度不能超过 500 字符且不能包含控制字符"))
		return
	}

	now := adm.ipBlacklistNow()
	var expiresAt int64
	switch {
	case body.ExpiresAt != nil:
		if *body.ExpiresAt < 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("到期时间不能为负数"))
			return
		}
		if *body.ExpiresAt > 0 && *body.ExpiresAt <= now {
			writeJSON(w, http.StatusBadRequest, adminErr("到期时间必须晚于当前时间"))
			return
		}
		expiresAt = *body.ExpiresAt
	case body.TTLSeconds != nil:
		if *body.TTLSeconds < 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("有效时长不能为负数"))
			return
		}
		if *body.TTLSeconds > ipBlacklistMaxTTLSec {
			writeJSON(w, http.StatusBadRequest, adminErr("有效时长超出最大允许范围"))
			return
		}
		if *body.TTLSeconds > 0 {
			expiresAt = now + *body.TTLSeconds
		}
	}

	type normalizedTarget struct {
		canonical string
		prefix    netip.Prefix
	}
	targets := make([]normalizedTarget, 0, len(rawTargets))
	seen := make(map[string]struct{}, len(rawTargets))
	for _, raw := range rawTargets {
		canonical, prefix, _, err := db.NormalizeIPBlacklistTarget(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
			return
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		targets = append(targets, normalizedTarget{canonical: canonical, prefix: prefix})
	}

	saved := make([]db.IPBlacklistEntry, 0, len(targets))
	prefixes := make([]netip.Prefix, 0, len(targets))
	for _, item := range targets {
		entry, err := store.UpsertIPBlacklist(r.Context(), item.canonical, body.Note, expiresAt, now)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("保存 IP 黑名单失败: "+err.Error()))
			return
		}
		saved = append(saved, entry)
		prefixes = append(prefixes, item.prefix)
	}

	if adm.ipBlacklist != nil {
		_ = adm.ipBlacklist.Reload(r.Context())
	}

	adminIP := requestClientIP(r)
	matchesSelf := false
	stoppedInflight := 0
	isEffective := expiresAt == 0 || now < expiresAt
	if isEffective && len(prefixes) > 0 {
		matcher := func(rawIP string) bool {
			addr, valid := db.ParseClientIP(rawIP)
			if !valid || addr.IsLoopback() {
				return false
			}
			for _, p := range prefixes {
				if p.Contains(addr) {
					return true
				}
			}
			return false
		}
		if adminIP != "" && matcher(adminIP) {
			matchesSelf = true
		}
		stoppedInflight = adm.stopInflightByIPMatcher(matcher)
	}

	resp := map[string]any{
		"ok":               true,
		"items":            saved,
		"stopped_inflight": stoppedInflight,
		"matches_self":     matchesSelf,
		"admin_ip":         adminIP,
	}
	if len(saved) > 0 {
		resp["item"] = saved[0]
	}
	writeJSON(w, http.StatusOK, resp)
}

func (adm *AdminHandler) adminDeleteIPBlacklist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}

	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		var body struct {
			Target string `json:"target"`
		}
		if err := decodeOptionalJSON(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
			return
		}
		target = strings.TrimSpace(body.Target)
	}
	if target == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少要解除拉黑的 target"))
		return
	}

	canonical, deleted, err := store.DeleteIPBlacklist(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("解除 IP 拉黑失败: "+err.Error()))
		return
	}
	if adm.ipBlacklist != nil {
		_ = adm.ipBlacklist.Reload(r.Context())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"target":  canonical,
		"deleted": deleted,
	})
}
