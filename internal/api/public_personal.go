package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

type personalDataCacheEntry struct {
	at          time.Time
	summary     db.PublicPersonalSummary
	history     []map[string]any
	historyTot  int64
	historyPage int
	todayRanks  map[string]any
}

type publicPersonalRequest struct {
	Queries []string `json:"queries"`
	Range   string   `json:"range"`
	Page    int      `json:"page"`
	Limit   int      `json:"limit"`
}

type personalIdentityView struct {
	Label     string `json:"label"`
	Nickname  string `json:"nickname,omitempty"`
	MatchedBy string `json:"matched_by"`
}

func refreshNicknamesLocked(cache *publicStatusCache, store *db.UsageStore, now time.Time) {
	if now.Sub(cache.nicknamesAt) < 5*time.Second {
		return
	}
	cache.nicknamesAt = now
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if names, err := store.ProjectNicknames(ctx); err == nil {
		cache.nicknames = names
	}
}

func showPublicUser(cfg config.ConfigProvider) bool {
	return slices.Contains(config.PublicFields(cfg, true), "username") ||
		slices.Contains(config.PublicFields(cfg, false), "username")
}

func formatPublicActiveRow(item stats.ActiveRequest, id string, activeColumns []config.PublicField, nodeFilter string, nicknames map[string]string) map[string]any {
	row := map[string]any{
		"id":              id,
		"model":           publicModel(item.Model),
		"state":           publicPVPStatus(item),
		"elapsed_ms":      item.ElapsedMs,
		"first_ms":        item.UpstreamTTFBMs,
		"attempts":        item.ExpressAttempts,
		"retries":         max(0, item.ExpressAttempts-1),
		"rate_limits":     request429Total(item),
		"upstream_active": item.UpstreamProgress.Active,
		"first_data":      item.UpstreamProgress.FirstData,
		"waiting":         item.UpstreamProgress.Waiting,
		"express_active":  item.UpstreamProgress.ExpressActive,
		"prompt_tokens":   item.PromptTok,
		"output_tokens":   item.CandTok,
		"total_tokens":    item.TotalTok,
		"streaming":       item.Streaming,
		"anti_truncate":   item.AntiTruncate,
	}
	for k, v := range publicActiveExtras(item) {
		row[k] = v
	}
	row = selectPublicFields(row, activeColumns)
	for k, v := range row {
		row[k] = publicDisplayValue(k, v, nodeFilter)
		if k == "username" && nicknames[item.UseID] != "" {
			row[k] = nicknames[item.UseID]
		}
	}
	if item.Status == "请求非法" {
		row["local_intercept"] = true
		pvpLabel := publicPVPStatus(item)
		if _, ok := row["state"]; ok {
			row["state"] = pvpLabel
		}
		if _, ok := row["raw_status"]; ok {
			row["raw_status"] = pvpLabel
		}
		if rawErr, ok := row["error_reason"]; ok {
			row["error_reason"] = formatPublicStatusUnifiedError(item.FinalStatus, item.FinishReason, fmt.Sprint(rawErr), true)
		}
	}
	row["_k"] = id
	return row
}

func parsePublicAuditJSON(raw string) (map[string]any, bool) {
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return nil, false
	}
	var audit map[string]any
	if json.Unmarshal([]byte(raw), &audit) != nil || audit == nil {
		return nil, false
	}
	return audit, true
}

func withPublicInterceptQueryField(fields []string) ([]string, bool) {
	if slices.Contains(fields, "local_intercept") {
		return fields, true
	}
	out := make([]string, len(fields)+1)
	copy(out, fields)
	out[len(fields)] = "local_intercept"
	return out, false
}

func isPublicRowLocalIntercept(row map[string]any) bool {
	if row == nil {
		return false
	}
	switch v := row["local_intercept"].(type) {
	case bool:
		return v
	case int64:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	default:
		return false
	}
}

func extractPublicRowStatus(row map[string]any) int {
	if row == nil {
		return 0
	}
	for _, key := range []string{"status", "http_status"} {
		switch v := row[key].(type) {
		case int:
			if v > 0 {
				return v
			}
		case int64:
			if v > 0 {
				return int(v)
			}
		case float64:
			if v > 0 {
				return int(v)
			}
		}
	}
	return 0
}

func formatPublicHistoryRows(rows []map[string]any, nodeFilter string, nicknames map[string]string, irCaches ...*transport.IRCache) {
	formatPublicHistoryRowsWithIntercept(rows, nodeFilter, nicknames, true, irCaches...)
}

func formatPublicHistoryRowsWithIntercept(rows []map[string]any, nodeFilter string, nicknames map[string]string, keepFalseLocalIntercept bool, irCaches ...*transport.IRCache) {
	var ir *transport.IRCache
	if len(irCaches) > 0 {
		ir = irCaches[0]
	}
	for _, row := range rows {
		isIntercept := isPublicRowLocalIntercept(row)
		if !isIntercept && !keepFalseLocalIntercept {
			delete(row, "local_intercept")
		} else if isIntercept {
			row["local_intercept"] = true
		}
		var (
			parsedAuditRaw   string
			parsedAudit      map[string]any
			parsedAuditReady bool
		)
		getAudit := func(raw string) (map[string]any, bool) {
			if parsedAuditReady && parsedAuditRaw == raw {
				return parsedAudit, parsedAudit != nil
			}
			parsedAuditRaw = raw
			parsedAuditReady = true
			parsedAudit, _ = parsePublicAuditJSON(raw)
			return parsedAudit, parsedAudit != nil
		}
		for key, value := range row {
			if key == "local_intercept" {
				continue
			}
			if raw, ok := value.(string); ok {
				if extracted, handled := extractPublicAuditField(key, raw, getAudit, ir); handled {
					row[key] = extracted
					continue
				}
			}
			row[key] = publicDisplayValue(key, value, nodeFilter)
			if raw, ok := value.(string); key == "username" && ok && nicknames[raw] != "" {
				row[key] = nicknames[raw]
			}
		}
		if isIntercept {
			if _, ok := row["result"]; ok {
				row["result"] = "请求非法"
			}
			if _, ok := row["raw_status"]; ok {
				row["raw_status"] = publicPVPStatus(stats.ActiveRequest{Status: "请求非法"})
			}
			statusCode := extractPublicRowStatus(row)
			if rawErr, ok := row["error_reason"]; ok {
				row["error_reason"] = formatPublicStatusUnifiedError(statusCode, "", fmt.Sprint(rawErr), true)
			}
			if rawFinish, ok := row["finish_reason"]; ok {
				detail := ""
				if m, okMap := rawFinish.(map[string]any); okMap {
					if d, okStr := m["detail"].(string); okStr {
						detail = d
					}
				}
				if detail == "" {
					if rawErr, ok := row["error_reason"]; ok && rawErr != nil {
						detail = fmt.Sprint(rawErr)
					}
				}
				row["finish_reason"] = map[string]any{
					"label":  "请求非法",
					"detail": formatPublicStatusUnifiedError(statusCode, "", detail, true),
				}
			}
		}
	}
}

// extractPublicAuditField 共享每行单次反序列化的 tool_transport_audit，避免一行多列重复 json.Unmarshal。
func extractPublicAuditField(field, raw string, getAudit func(string) (map[string]any, bool), irCaches ...*transport.IRCache) (any, bool) {
	var ir *transport.IRCache
	if len(irCaches) > 0 {
		ir = irCaches[0]
	}
	trimmed := strings.TrimSpace(raw)
	switch field {
	case "express_project", "express_group", "credential_projects":
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return "", true
		}
		var key string
		switch field {
		case "express_project":
			key = "successful_express_project"
		case "express_group":
			key = "last_express_project"
		case "credential_projects":
			key = "credential_projects"
		}
		val := audit[key]
		if field == "express_project" && val == nil {
			val = audit["last_express_project"]
		}
		if val == nil {
			return "", true
		}
		if list, ok := val.([]any); ok {
			items := make([]string, 0, len(list))
			for _, item := range list {
				if str, ok := item.(string); ok {
					items = append(items, str)
				}
			}
			return sanitizePublicValue("audit_value", strings.Join(items, " / ")), true
		}
		return sanitizePublicValue("audit_value", val), true
	case "tried_nodes", "pvp_attempts", "rate_limits":
		if trimmed == "" {
			return nil, true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		if field == "tried_nodes" {
			return audit["node_visits"], true
		}
		return audit[field], true
	case "request_adjusted":
		if trimmed == "" {
			return (*bool)(nil), true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		if adjusted, ok := audit["request_adjusted"].(bool); ok {
			v := adjusted
			return &v, true
		}
		return (*bool)(nil), true
	case "priority_headers", "search_grounding", "thought_keepalive", "signature_fallback":
		if trimmed == "" {
			return (*bool)(nil), true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return (*bool)(nil), true
		}
		if b, ok := audit[field].(bool); ok {
			v := b
			return &v, true
		}
		return (*bool)(nil), true
	case "api_protocol", "express_location":
		if trimmed == "" {
			return nil, true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		if s, ok := audit[field].(string); ok && strings.TrimSpace(s) != "" {
			return sanitizePublicValue("audit_value", strings.TrimSpace(s)), true
		}
		return nil, true
	case "outbound_mode":
		if trimmed == "" {
			return nil, true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		s, _ := audit["outbound_mode"].(string)
		switch strings.TrimSpace(s) {
		case "直连", "direct":
			return "直连", true
		case "代理池", "proxy":
			return "代理池", true
		default:
			return nil, true
		}
	case "node_protocol":
		if rest, hasPrefix := strings.CutPrefix(raw, "__uri__:"); hasPrefix {
			if proto := transport.SafeProtocolOf(rest, ir); proto != "" {
				return proto, true
			}
			return nil, true
		}
		if trimmed == "" {
			return nil, true
		}
		if !strings.HasPrefix(trimmed, "{") {
			if proto := transport.SafeProtocolOf(trimmed, ir); proto != "" {
				return proto, true
			}
			return nil, true
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		if s, ok := audit["node_protocol"].(string); ok {
			if proto := transport.SafeProtocolOf(s, ir); proto != "" {
				return proto, true
			}
		}
		return nil, true
	case "queue_timeout_sec":
		if trimmed == "" {
			return "-", true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return "-", true
		}
		if f, ok := audit["queue_timeout_sec"].(float64); ok {
			sec := int(f)
			return formatQueueTimeoutLabel(sec, true, sec >= 0), true
		}
		return "-", true
	case "credential_count":
		if trimmed == "" {
			return nil, true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		audit, ok := getAudit(raw)
		if !ok {
			return nil, true
		}
		if f, ok := audit["credential_count"].(float64); ok && int(f) > 0 {
			return int(f), true
		}
		if list, ok := audit["credential_projects"].([]any); ok && len(list) > 0 {
			return len(list), true
		}
		return nil, true
	case "cache_hit_rate":
		if trimmed == "" {
			return "-", true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		var pair struct {
			P int64 `json:"p"`
			C int64 `json:"c"`
		}
		if json.Unmarshal([]byte(raw), &pair) == nil {
			return formatCacheHitRate(pair.P, pair.C), true
		}
		return "-", true
	case "thought_ratio":
		if trimmed == "" {
			return "-", true
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false
		}
		var pair struct {
			T int64 `json:"t"`
			O int64 `json:"o"`
		}
		if json.Unmarshal([]byte(raw), &pair) == nil {
			return formatThoughtRatio(pair.T, pair.O), true
		}
		return "-", true
	default:
		return nil, false
	}
}

func parsePersonalRange(raw string, now time.Time) (rangeKey string, fromTS int64, toTS int64, errMsg string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "today":
		todayStart := publicBattleDayStart(now).Unix()
		return "today", todayStart, 0, ""
	case "yesterday":
		todayStartTime := publicBattleDayStart(now)
		return "yesterday", todayStartTime.AddDate(0, 0, -1).Unix(), todayStartTime.Unix(), ""
	case "7d":
		return "7d", now.Unix() - 7*86400, 0, ""
	case "30d":
		return "30d", now.Unix() - 30*86400, 0, ""
	case "all":
		return "all", 0, 0, ""
	default:
		return "", 0, 0, "不支持的时间范围，仅支持 today、yesterday、7d、30d 或 all"
	}
}

func looksLikePersonalSecret(value string) bool {
	if publicSecretPattern.MatchString(value) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lower, "vxe1.") ||
		strings.HasPrefix(lower, "vx1.") ||
		strings.HasPrefix(lower, "vpriv1.") ||
		strings.HasPrefix(lower, "aq.") ||
		strings.HasPrefix(lower, "aiza") ||
		strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "bearer ")
}

func resolvePersonalIdentities(
	queries []string,
	nicknames map[string]string,
	showUser bool,
) (
	resolvedIDs []string,
	identities []personalIdentityView,
	displayNames []string,
	nicknameOnlyIDs map[string]string,
	warnings []string,
	badErr string,
) {
	revNick := make(map[string][]string, len(nicknames))
	for pid, nick := range nicknames {
		if nick != "" {
			revNick[nick] = append(revNick[nick], pid)
		}
	}
	for nick := range revNick {
		slices.Sort(revNick[nick])
	}

	cleaned := make([]string, 0, min(len(queries), 10))
	seenQuery := make(map[string]struct{}, len(queries))
	for _, raw := range queries {
		q := strings.TrimSpace(raw)
		if q == "" {
			continue
		}
		if utf8.RuneCountInString(q) > 128 || strings.IndexFunc(q, unicode.IsControl) >= 0 {
			return nil, nil, nil, nil, nil, "查询标识长度不能超过 128 个字符，且不能包含控制字符"
		}
		if looksLikePersonalSecret(q) {
			return nil, nil, nil, nil, nil, "请仅输入 Project ID 或已绑定昵称，切勿粘贴 Google Key 或代理密码"
		}
		if _, dup := seenQuery[q]; dup {
			continue
		}
		seenQuery[q] = struct{}{}
		cleaned = append(cleaned, q)
		if len(cleaned) > 10 {
			return nil, nil, nil, nil, nil, "一次最多合并查询 10 个 Project ID 或昵称"
		}
	}
	if len(cleaned) == 0 {
		return nil, nil, nil, nil, nil, "请至少输入一个 Project ID 或已绑定昵称"
	}

	resolvedSet := make(map[string]struct{}, len(cleaned))
	directIDs := make(map[string]bool, len(cleaned))
	nicknameOnlyIDs = make(map[string]string)
	identities = make([]personalIdentityView, 0, len(cleaned))
	displaySet := make(map[string]struct{}, len(cleaned)*2)
	displayNames = make([]string, 0, len(cleaned)*2)
	warnings = []string{}

	addDisplay := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := displaySet[name]; ok {
			return
		}
		displaySet[name] = struct{}{}
		displayNames = append(displayNames, name)
	}

	for _, q := range cleaned {
		if strings.EqualFold(q, "anonymous") {
			warnings = append(warnings, "不支持查询 anonymous")
			continue
		}

		// 1. 精确匹配已绑定昵称的 Project ID。
		if nick, ok := nicknames[q]; ok && nick != "" {
			directIDs[q] = true
			if _, exists := resolvedSet[q]; !exists {
				resolvedSet[q] = struct{}{}
				resolvedIDs = append(resolvedIDs, q)
			}
			safeID := fmt.Sprint(sanitizePublicValue("username", q))
			view := personalIdentityView{Label: safeID, MatchedBy: "project_id"}
			if showUser {
				safeNick := fmt.Sprint(sanitizePublicValue("username", nick))
				view.Nickname = safeNick
				addDisplay(safeNick)
			}
			identities = append(identities, view)
			addDisplay(safeID)
			continue
		}

		// 2. 启用公开用户名展示时，支持按已绑定昵称查询。
		if showUser && len(revNick[q]) > 0 {
			matches := revNick[q]
			if len(matches) > 1 {
				warnings = append(warnings, fmt.Sprintf("昵称「%s」存在多位重名选手，请改用 Project ID 精确查询", q))
				continue
			}
			pid := matches[0]
			if _, exists := resolvedSet[pid]; !exists {
				resolvedSet[pid] = struct{}{}
				resolvedIDs = append(resolvedIDs, pid)
			}
			if !directIDs[pid] {
				nicknameOnlyIDs[pid] = q
			}
			identities = append(identities, personalIdentityView{Label: q, MatchedBy: "nickname"})
			addDisplay(q)
			continue
		}

		// 3. 其余输入直接作为 Project ID 查询。
		directIDs[q] = true
		delete(nicknameOnlyIDs, q)
		if _, exists := resolvedSet[q]; !exists {
			resolvedSet[q] = struct{}{}
			resolvedIDs = append(resolvedIDs, q)
		}
		safeLabel := fmt.Sprint(sanitizePublicValue("username", q))
		identities = append(identities, personalIdentityView{Label: safeLabel, MatchedBy: "project_id"})
		addDisplay(safeLabel)
	}

	for pid := range directIDs {
		delete(nicknameOnlyIDs, pid)
	}
	return resolvedIDs, identities, displayNames, nicknameOnlyIDs, warnings, ""
}

func scrubNicknameMatchedRows(rows []map[string]any, nicknameOnlyIDs map[string]string) {
	if len(rows) == 0 || len(nicknameOnlyIDs) == 0 {
		return
	}
	replacements := make([]string, 0, len(nicknameOnlyIDs)*2)
	for pid := range nicknameOnlyIDs {
		replacements = append(replacements, pid, "[已绑定昵称项目]")
	}
	replacer := strings.NewReplacer(replacements...)
	for _, row := range rows {
		for k, v := range row {
			if k == "username" {
				continue
			}
			switch typed := v.(type) {
			case string:
				if typed != "" {
					row[k] = replacer.Replace(typed)
				}
			case map[string]any:
				for mk, mv := range typed {
					if s, ok := mv.(string); ok && s != "" {
						typed[mk] = replacer.Replace(s)
					}
				}
			}
		}
	}
}

func aggregatePersonalModelsForPublic(models []db.PublicPersonalModelStat) []db.PublicPersonalModelStat {
	if len(models) == 0 {
		return []db.PublicPersonalModelStat{}
	}
	type bucket struct {
		count        int
		stat         db.PublicPersonalModelStat
		totalMsSum   float64
		firstMsSum   float64
		firstWeight  float64
		attemptMsSum float64
		attemptWt    float64
		estTPSTok    float64
		estTPSDur    float64
		costUSDSum   float64
		hasCostUSD   bool
		costCNYSum   float64
		hasCostCNY   bool
	}
	buckets := make(map[string]*bucket, len(models))
	order := make([]string, 0, len(models))
	for _, m := range models {
		pub := publicModel(m.Model)
		b := buckets[pub]
		if b == nil {
			b = &bucket{stat: db.PublicPersonalModelStat{Model: pub}}
			buckets[pub] = b
			order = append(order, pub)
		}
		b.count++
		if b.count == 1 {
			b.stat = m
			b.stat.Model = pub
		} else {
			b.stat.Requests += m.Requests
			b.stat.Success += m.Success
			b.stat.Errors += m.Errors
			b.stat.Canceled += m.Canceled
			b.stat.Intercepted += m.Intercepted
			b.stat.PromptTokens += m.PromptTokens
			b.stat.OutputTokens += m.OutputTokens
			b.stat.CachedTokens += m.CachedTokens
			b.stat.ThoughtTokens += m.ThoughtTokens
			b.stat.Tokens += m.Tokens
			b.stat.Total429 += m.Total429
			b.stat.TPSSamples += m.TPSSamples
		}
		b.totalMsSum += m.AvgTotalMs * float64(m.Requests)
		if m.AvgFirstMs > 0 {
			w := float64(max(1, m.Requests))
			b.firstMsSum += m.AvgFirstMs * w
			b.firstWeight += w
		}
		if m.AvgAttemptMs > 0 {
			w := float64(max(1, m.Requests))
			b.attemptMsSum += m.AvgAttemptMs * w
			b.attemptWt += w
		}
		if m.AvgTPS != nil && *m.AvgTPS > 0 && m.OutputTokens > 0 {
			tok := float64(m.OutputTokens)
			b.estTPSTok += tok
			b.estTPSDur += tok / *m.AvgTPS
		}
		if m.CostUSD != nil {
			b.costUSDSum += *m.CostUSD
			b.hasCostUSD = true
		}
		if m.CostCNY != nil {
			b.costCNYSum += *m.CostCNY
			b.hasCostCNY = true
		}
	}

	out := make([]db.PublicPersonalModelStat, 0, len(order))
	for _, key := range order {
		b := buckets[key]
		if b.count > 1 {
			if b.stat.Requests > 0 {
				b.stat.AvgTotalMs = b.totalMsSum / float64(b.stat.Requests)
			}
			if b.firstWeight > 0 {
				b.stat.AvgFirstMs = b.firstMsSum / b.firstWeight
			}
			if b.attemptWt > 0 {
				b.stat.AvgAttemptMs = b.attemptMsSum / b.attemptWt
			}
			b.stat.AvgTPS = nil
			if b.estTPSDur > 0 {
				v := b.estTPSTok / b.estTPSDur
				b.stat.AvgTPS = &v
			}
			b.stat.CostUSD = nil
			if b.hasCostUSD {
				v := b.costUSDSum
				b.stat.CostUSD = &v
			}
			b.stat.CostCNY = nil
			if b.hasCostCNY {
				v := b.costCNYSum
				b.stat.CostCNY = &v
			}
		}
		out = append(out, b.stat)
	}
	slices.SortFunc(out, func(a, b db.PublicPersonalModelStat) int {
		if c := cmp.Compare(b.Requests, a.Requests); c != 0 {
			return c
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return out
}

func computePersonalTodayRanks(players []db.PublicPlayerStats, resolvedUseIDs []string, mostUsedToday string) map[string]any {
	resolvedSet := make(map[string]struct{}, len(resolvedUseIDs))
	for _, id := range resolvedUseIDs {
		resolvedSet[id] = struct{}{}
	}

	others := make([]db.PublicPlayerStats, 0, len(players))
	var merged db.PublicPlayerStats
	matchedCount := 0
	mostUsedCount := int64(0)
	var fallbackMostUsed string

	for _, p := range players {
		if _, ok := resolvedSet[p.RawUser]; !ok {
			others = append(others, p)
			continue
		}
		matchedCount++
		if merged.RawUser == "" || p.RawUser < merged.RawUser {
			merged.RawUser = p.RawUser
		}
		merged.Requests += p.Requests
		merged.Success += p.Success
		merged.Total429 += p.Total429
		merged.MaxSingle429 = max(merged.MaxSingle429, p.MaxSingle429)
		merged.MaxWaitMs = max(merged.MaxWaitMs, p.MaxWaitMs)
		merged.TotalWaitMs += p.TotalWaitMs
		merged.MaxSuccessMs = max(merged.MaxSuccessMs, p.MaxSuccessMs)
		merged.TotalSuccessMs += p.TotalSuccessMs
		if p.MinFirstMs > 0 && (merged.MinFirstMs == 0 || p.MinFirstMs < merged.MinFirstMs ||
			(p.MinFirstMs == merged.MinFirstMs && p.FastestModel != "" && (merged.FastestModel == "" || p.FastestModel < merged.FastestModel))) {
			merged.MinFirstMs = p.MinFirstMs
			merged.FastestModel = p.FastestModel
		}
		if p.HasCostUSD {
			merged.HasCostUSD = true
			merged.CostUSD += p.CostUSD
		}
		if p.HasCostCNY {
			merged.HasCostCNY = true
			merged.CostCNY += p.CostCNY
		}
		if p.MostUsedModel != "" && (p.Requests > mostUsedCount || (p.Requests == mostUsedCount && (fallbackMostUsed == "" || p.MostUsedModel < fallbackMostUsed))) {
			mostUsedCount = p.Requests
			fallbackMostUsed = p.MostUsedModel
		}
	}

	if mostUsedToday != "" {
		merged.MostUsedModel = mostUsedToday
	} else {
		merged.MostUsedModel = fallbackMostUsed
	}

	const personalSentinel = "\x00personal"
	cohort := make([]db.PublicPlayerStats, 0, len(others)+1)
	cohort = append(cohort, others...)
	if matchedCount > 0 {
		tagged := merged
		tagged.RawUser = personalSentinel
		cohort = append(cohort, tagged)
	}

	rankBoard := func(
		eligible func(db.PublicPlayerStats) bool,
		score func(db.PublicPlayerStats) float64,
		ascending bool,
	) (rank int, total int) {
		candidates := make([]db.PublicPlayerStats, 0, len(cohort))
		for _, p := range cohort {
			if eligible(p) {
				candidates = append(candidates, p)
			}
		}
		total = len(candidates)
		if matchedCount == 0 || total == 0 {
			return 0, total
		}
		tieID := merged.RawUser
		slices.SortFunc(candidates, func(leftItem, rightItem db.PublicPlayerStats) int {
			a, b := score(leftItem), score(rightItem)
			if a == b {
				left, right := leftItem.RawUser, rightItem.RawUser
				if left == personalSentinel {
					left = tieID
				}
				if right == personalSentinel {
					right = tieID
				}
				return cmp.Compare(left, right)
			}
			if ascending {
				return cmp.Compare(a, b)
			}
			return cmp.Compare(b, a)
		})
		for i, c := range candidates {
			if c.RawUser == personalSentinel {
				return i + 1, total
			}
		}
		return 0, total
	}

	wRank, wTotal := rankBoard(func(p db.PublicPlayerStats) bool { return p.Success > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.Success) }, false)
	rRank, rTotal := rankBoard(func(p db.PublicPlayerStats) bool { return p.Total429 > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.Total429) }, false)
	fRank, fTotal := rankBoard(func(p db.PublicPlayerStats) bool { return p.MinFirstMs > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.MinFirstMs) }, true)
	hRank, hTotal := rankBoard(func(p db.PublicPlayerStats) bool { return p.Success > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.MaxSuccessMs) }, false)
	sRank, sTotal := rankBoard(func(p db.PublicPlayerStats) bool { return p.HasCostUSD }, func(p db.PublicPlayerStats) float64 { return p.CostUSD }, false)

	mostModel := ""
	if merged.MostUsedModel != "" {
		mostModel = publicModel(merged.MostUsedModel)
	}
	fastModel := ""
	if merged.FastestModel != "" {
		fastModel = publicModel(merged.FastestModel)
	}
	var cnyOut any
	if merged.HasCostCNY {
		cnyOut = merged.CostCNY
	}
	var usdOut any
	if merged.HasCostUSD {
		usdOut = merged.CostUSD
	}

	return map[string]any{
		"winners": map[string]any{
			"rank":            wRank,
			"total":           wTotal,
			"success":         merged.Success,
			"most_used_model": mostModel,
		},
		"rate_limits": map[string]any{
			"rank":           rRank,
			"total":          rTotal,
			"total_429":      merged.Total429,
			"max_single_429": merged.MaxSingle429,
			"requests":       merged.Requests,
			"max_wait_ms":    merged.MaxWaitMs,
			"total_wait_ms":  merged.TotalWaitMs,
		},
		"fastest": map[string]any{
			"rank":     fRank,
			"total":    fTotal,
			"first_ms": merged.MinFirstMs,
			"model":    fastModel,
		},
		"hardest": map[string]any{
			"rank":         hRank,
			"total":        hTotal,
			"max_total_ms": merged.MaxSuccessMs,
			"total_ms_sum": merged.TotalSuccessMs,
		},
		"spending": map[string]any{
			"rank":     sRank,
			"total":    sTotal,
			"cost_usd": usdOut,
			"cost_cny": cnyOut,
		},
	}
}

func cloneHistoryRows(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		cp := make(map[string]any, len(row))
		for k, v := range row {
			if inner, ok := v.(map[string]any); ok {
				icp := make(map[string]any, len(inner))
				for ik, iv := range inner {
					icp[ik] = iv
				}
				cp[k] = icp
			} else {
				cp[k] = v
			}
		}
		out[i] = cp
	}
	return out
}

func (s *Server) handlePublicPersonalStatus(w http.ResponseWriter, r *http.Request) {
	if !s.mw.cfg.PublicService().PersonalStatsEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodPost {
		s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "个人统计接口仅允许 POST")
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	var req publicPersonalRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeJSON(w, http.StatusBadRequest, adminErr("个人查询参数格式无效"))
		return
	}

	now := time.Now()
	tzName := tz.Name()
	tzLabel := tz.OffsetLabel(now)
	rangeName, fromTS, toTS, rangeErr := parsePersonalRange(req.Range, now)
	if rangeErr != "" {
		writeJSON(w, http.StatusBadRequest, adminErr(rangeErr))
		return
	}
	page := max(1, req.Page)
	limit := req.Limit
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	cfg := s.mw.cfg
	store := s.admin.deps.Stats
	cache := s.status

	cache.mu.Lock()
	refreshNicknamesLocked(cache, store, now)
	nicknamesSnapshot := make(map[string]string, len(cache.nicknames))
	for k, v := range cache.nicknames {
		nicknamesSnapshot[k] = v
	}
	nickStamp := cache.nicknamesAt.UnixNano()
	var saltCopy [32]byte
	saltCopy = cache.salt
	cache.mu.Unlock()

	showUser := showPublicUser(cfg)
	resolvedIDs, identities, displayNames, nicknameOnlyIDs, warnings, badErr := resolvePersonalIdentities(req.Queries, nicknamesSnapshot, showUser)
	if badErr != "" {
		writeJSON(w, http.StatusBadRequest, adminErr(badErr))
		return
	}

	nodeFilter := config.PublicNodeNameFilter(cfg)
	activeColumns := config.SelectedPublicColumns(cfg, true)
	historySelected := config.PublicFields(cfg, false)
	historyColumns := config.SelectedPublicColumns(cfg, false)

	if len(resolvedIDs) == 0 {
		emptyResp := map[string]any{
			"found":                         false,
			"timezone":                      tzName,
			"timezone_label":                tzLabel,
			"success_rate_include_canceled": cfg.PublicService().StatusSuccessRateIncludeCanceled,
			"range":                         rangeName,
			"since_ms":        fromTS * 1000,
			"updated_at":      now.UnixMilli(),
			"merged_count":    0,
			"identities":      identities,
			"display_names":   displayNames,
			"warnings":        warnings,
			"summary":         db.PublicPersonalSummary{PublicWindowSummary: db.PublicWindowSummary{Since: fromTS * 1000}, Models: []db.PublicPersonalModelStat{}},
			"today_ranks":     computePersonalTodayRanks(nil, nil, ""),
			"active":          []map[string]any{},
			"active_columns":  activeColumns,
			"active_count":    0,
			"output_count":    0,
			"history":         []map[string]any{},
			"history_total":   0,
			"history_page":    1,
			"history_limit":   limit,
			"history_columns": historyColumns,
		}
		if toTS > 0 {
			emptyResp["until_ms"] = toTS * 1000
		}
		writeJSON(w, http.StatusOK, emptyResp)
		return
	}

	resolvedSet := make(map[string]struct{}, len(resolvedIDs))
	sortedIDs := make([]string, len(resolvedIDs))
	copy(sortedIDs, resolvedIDs)
	slices.Sort(sortedIDs)
	for _, id := range sortedIDs {
		resolvedSet[id] = struct{}{}
	}

	dayStart := publicBattleDayStart(now).Unix()
	var statsRev uint64
	if store != nil {
		statsRev = store.StatsRevision()
	}
	cacheKey := fmt.Sprintf(
		"%s|%s|%s|%d|%d|%d|%d|%s|%s|%d",
		strings.Join(sortedIDs, "\x00"),
		rangeName,
		tzName,
		dayStart,
		statsRev,
		page,
		limit,
		strings.Join(historySelected, ","),
		nodeFilter,
		nickStamp,
	)

	var (
		summary     db.PublicPersonalSummary
		historyRows []map[string]any
		historyTot  int64
		historyPage = 1
		todayRanks  map[string]any
	)

	cache.mu.Lock()
	entry, ok := cache.personalCache[cacheKey]
	if ok && now.Sub(entry.at) < 5*time.Second {
		summary = entry.summary
		historyRows = cloneHistoryRows(entry.history)
		historyTot = entry.historyTot
		historyPage = entry.historyPage
		todayRanks = entry.todayRanks
		cache.mu.Unlock()
	} else {
		players := cache.players
		playersValid := players != nil && cache.playersDayStart == dayStart && now.Sub(cache.summaryAt) < 5*time.Second
		cache.mu.Unlock()

		summary = db.PublicPersonalSummary{
			PublicWindowSummary: db.PublicWindowSummary{Since: fromTS * 1000},
			Models:              []db.PublicPersonalModelStat{},
		}
		if store != nil {
			var err error
			if summary, err = store.PublicPersonalStatsBetween(sortedIDs, fromTS, toTS); err != nil {
				warnings = append(warnings, "个人统计读取失败，请稍后重试")
				summary = db.PublicPersonalSummary{PublicWindowSummary: db.PublicWindowSummary{Since: fromTS * 1000}, Models: []db.PublicPersonalModelStat{}}
			} else {
				if summary.FastestModel != "" {
					summary.FastestModel = publicModel(summary.FastestModel)
				}
				if summary.MostUsedModel != "" {
					summary.MostUsedModel = publicModel(summary.MostUsedModel)
				}
				summary.Models = aggregatePersonalModelsForPublic(summary.Models)
			}

			if len(historySelected) > 0 {
				queryFields, keepInterceptField := withPublicInterceptQueryField(historySelected)
				rows, total, herr := store.PublicPersonalRecentPageBetween(sortedIDs, queryFields, fromTS, toTS, page, limit)
				if herr != nil {
					warnings = append(warnings, "个人历史记录读取失败，请稍后重试")
				} else {
					formatPublicHistoryRowsWithIntercept(rows, nodeFilter, nicknamesSnapshot, keepInterceptField, s.admin.deps.IR)
					historyRows = rows
					historyTot = total
					historyPage = min(page, max(1, int((total+int64(limit)-1)/int64(limit))))
				}
			}

			if !playersValid {
				if freshPlayers, perr := store.PublicPlayerStatsSince(dayStart); perr == nil {
					players = freshPlayers
					cache.mu.Lock()
					if cache.playersDayStart != dayStart || now.Sub(cache.summaryAt) >= 5*time.Second {
						cache.players = freshPlayers
						cache.playersDayStart = dayStart
					}
					cache.mu.Unlock()
				}
			}
		}

		todayMost := ""
		if rangeName == "today" {
			todayMost = summary.MostUsedModel
		}
		todayRanks = computePersonalTodayRanks(players, sortedIDs, todayMost)

		cache.mu.Lock()
		if cache.personalCache == nil || len(cache.personalCache) >= 64 {
			cache.personalCache = make(map[string]personalDataCacheEntry, 16)
		}
		cache.personalCache[cacheKey] = personalDataCacheEntry{
			at:          now,
			summary:     summary,
			history:     cloneHistoryRows(historyRows),
			historyTot:  historyTot,
			historyPage: historyPage,
			todayRanks:  todayRanks,
		}
		cache.mu.Unlock()
	}

	if historyRows == nil {
		historyRows = []map[string]any{}
	}
	scrubNicknameMatchedRows(historyRows, nicknameOnlyIDs)

	allActive := stats.PublicRequests()
	personalActive := make([]map[string]any, 0)
	liveCount, outputCount := 0, 0
	for _, item := range allActive {
		if _, match := resolvedSet[item.UseID]; !match {
			continue
		}
		if item.FinishedAt == 0 {
			liveCount++
			if publicStatusCountsAsOutputting(item) {
				outputCount++
			}
		}
		if len(activeColumns) > 0 {
			hash := hmac.New(sha256.New, saltCopy[:])
			_, _ = hash.Write([]byte(item.ReqID))
			id := hex.EncodeToString(hash.Sum(nil)[:6])
			personalActive = append(personalActive, formatPublicActiveRow(item, id, activeColumns, nodeFilter, nicknamesSnapshot))
		}
	}
	scrubNicknameMatchedRows(personalActive, nicknameOnlyIDs)

	resp := map[string]any{
		"found":                         true,
		"timezone":                      tzName,
		"timezone_label":                tzLabel,
		"success_rate_include_canceled": cfg.PublicService().StatusSuccessRateIncludeCanceled,
		"range":                         rangeName,
		"since_ms":        fromTS * 1000,
		"updated_at":      now.UnixMilli(),
		"merged_count":    len(sortedIDs),
		"identities":      identities,
		"display_names":   displayNames,
		"warnings":        warnings,
		"summary":         summary,
		"today_ranks":     todayRanks,
		"active":          personalActive,
		"active_columns":  activeColumns,
		"active_count":    liveCount,
		"output_count":    outputCount,
		"history":         historyRows,
		"history_total":   historyTot,
		"history_page":    historyPage,
		"history_limit":   limit,
		"history_columns": historyColumns,
	}
	if toTS > 0 {
		resp["until_ms"] = toTS * 1000
	}
	writeJSON(w, http.StatusOK, resp)
}
