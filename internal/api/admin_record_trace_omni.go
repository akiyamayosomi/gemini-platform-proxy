package api

import (
	"cmp"
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

const (
	traceModeIP     = "ip"
	traceModeNode   = "node"
	traceModeGlobal = "global"

	traceKindIP     = "ip"
	traceKindNode   = "node"
	traceKindGlobal = "global"

	traceIPGatewayBlocksLimit       = 50
	traceIPDiscordEventsLimit       = 50
	traceIdentityDiscordEventsLimit = 30

	errTraceFullNetworkCIDR = "不支持查询全网段（0.0.0.0/0 或 ::/0），请缩小网段范围或改用全局条件筛选模式"
)

type traceIPTarget struct {
	Target string
	IsCIDR bool
	Addr   netip.Addr
	Prefix netip.Prefix
}

func (t traceIPTarget) matchesIP(rawIP string) bool {
	addr, ok := db.ParseClientIP(rawIP)
	if !ok {
		return false
	}
	if !t.IsCIDR {
		return addr == t.Addr
	}
	return t.Prefix.Contains(addr)
}

// parseTraceIPTarget 解析单 IPv4/IPv6（含方括号与 ::ffff: 归一）或合法 CIDR 网段（允许查询回环，拒绝全网段 /0）。
func parseTraceIPTarget(raw string) (traceIPTarget, bool, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return traceIPTarget{}, false, "IP 地址或网段不能为空"
	}
	if strings.Contains(trimmed, "/") {
		p, err := netip.ParsePrefix(trimmed)
		if err != nil || !p.IsValid() || p.Addr().Zone() != "" {
			return traceIPTarget{}, false, "无效的 CIDR 网段格式（例如 198.51.100.0/24 或 2001:db8::/32）"
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		p = p.Masked()
		if p.Bits() == 0 {
			return traceIPTarget{}, false, errTraceFullNetworkCIDR
		}
		return traceIPTarget{
			Target: p.String(),
			IsCIDR: true,
			Prefix: p,
		}, true, ""
	}
	addr, ok := db.ParseClientIP(trimmed)
	if !ok {
		return traceIPTarget{}, false, "无效的 IP 地址或 CIDR 网段格式"
	}
	return traceIPTarget{
		Target: addr.String(),
		IsCIDR: false,
		Addr:   addr,
		Prefix: netip.PrefixFrom(addr, addr.BitLen()),
	}, true, ""
}

func resolveTraceTimeWindow(rangeRaw string, fromTS, toTS int64, defaultCIDR7d bool, nowUnix int64) (effRange string, effFrom int64, effTo int64) {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	if fromTS > 0 || toTS > 0 {
		effFrom = fromTS
		effTo = toTS
		if effFrom == 0 && rangeRaw != "" && rangeRaw != "all" {
			effFrom = traceRangeStartTS(rangeRaw, nowUnix)
		}
		return "custom", effFrom, effTo
	}
	switch rangeRaw {
	case "1h", "24h", "7d", "30d":
		return rangeRaw, traceRangeStartTS(rangeRaw, nowUnix), 0
	case "all":
		return "all", 0, 0
	default:
		if defaultCIDR7d {
			return "7d", traceRangeStartTS("7d", nowUnix), 0
		}
		return "all", 0, 0
	}
}

func traceRangeStartTS(rangeKey string, nowUnix int64) int64 {
	switch rangeKey {
	case "1h":
		return max(int64(0), nowUnix-3600)
	case "24h":
		return max(int64(0), nowUnix-86400)
	case "7d":
		return max(int64(0), nowUnix-7*86400)
	case "30d":
		return max(int64(0), nowUnix-30*86400)
	default:
		return 0
	}
}

func buildTraceListQuery(params recordTraceParams, resolvedMode, effRange string, effFrom, effTo int64) recordTraceIdentityQuery {
	return recordTraceIdentityQuery{
		Raw:            params.Raw,
		Mode:           resolvedMode,
		Range:          params.Range,
		EffectiveRange: effRange,
		FromTS:         effFrom,
		ToTS:           effTo,
		Outcome:        params.Outcome,
		OnlyFailed:     params.OnlyFailed,
		StatusCode:     params.StatusCode,
		Model:          params.Model,
		ErrorQ:         params.ErrorQ,
		IncludeNoise:   params.IncludeNoise,
		Limit:          params.Limit,
		Offset:         params.Offset,
	}
}

func traceStatsFromSummary(s db.TraceUsageSummary) recordTraceIdentityStats {
	return recordTraceIdentityStats{
		Total:         s.Total,
		Success:       s.Success,
		Errors:        s.Errors,
		Canceled:      s.Canceled,
		Intercepted:   s.Intercepted,
		Total429:      s.Total429,
		AvgFirstMs:    s.AvgFirstMs,
		TruncatedScan: s.TruncatedScan,
	}
}

func activeMatchesTraceFilters(item stats.ActiveRequest, params recordTraceParams, effFrom, effTo int64) bool {
	if effFrom > 0 && item.StartedAt > 0 && item.StartedAt < effFrom {
		return false
	}
	if effTo > 0 && item.StartedAt > 0 && item.StartedAt > effTo {
		return false
	}
	if params.Model != "" {
		kw := strings.ToLower(params.Model)
		if !strings.Contains(strings.ToLower(item.Model), kw) &&
			!strings.Contains(strings.ToLower(item.RawModel), kw) {
			return false
		}
	}
	if params.ErrorQ != "" {
		if !strings.Contains(strings.ToLower(item.ErrorReason), strings.ToLower(params.ErrorQ)) {
			return false
		}
	}
	if params.StatusCode > 0 {
		code := item.FinalStatus
		if code == 0 {
			code = item.ExpressHTTPStatus
		}
		if code != params.StatusCode {
			return false
		}
	}
	isIntercept := item.Status == "请求非法"
	isCanceled := !isIntercept && (item.FinalStatus == 499 || item.Status == "已取消" || item.Status == "取消出字")
	isFailed := item.Success != nil && !*item.Success
	switch params.Outcome {
	case "failed":
		if !isFailed {
			return false
		}
	case "upstream_failed":
		if !isFailed || isIntercept || isCanceled {
			return false
		}
	case "intercepted":
		if !isIntercept {
			return false
		}
	case "canceled":
		if !isCanceled {
			return false
		}
	default:
		if params.OnlyFailed && !isFailed {
			return false
		}
	}
	return true
}

func (adm *AdminHandler) enrichTraceActiveAndRecords(
	ctx context.Context,
	store *db.UsageStore,
	rawActive []stats.ActiveRequest,
	rawRecords []db.UsageRecord,
	extraDiscordUsers map[string]db.DiscordUser,
) ([]recordTraceIdentityActiveView, []recordTraceIdentityRecordView, map[string]string, func(string) bool) {
	lookupProjIDs := make([]string, 0, len(rawActive)*2+len(rawRecords))
	lookupDiscordIDs := make([]string, 0, len(rawActive)+len(rawRecords))
	for _, act := range rawActive {
		if act.UseID != "" {
			lookupProjIDs = append(lookupProjIDs, act.UseID)
		}
		if act.ExpressProject != "" {
			lookupProjIDs = append(lookupProjIDs, act.ExpressProject)
		}
		if act.DiscordUserID != "" {
			lookupDiscordIDs = append(lookupDiscordIDs, act.DiscordUserID)
		}
	}
	for _, rec := range rawRecords {
		if rec.UseID != "" {
			lookupProjIDs = append(lookupProjIDs, rec.UseID)
		}
		if rec.DiscordUserID != "" {
			lookupDiscordIDs = append(lookupDiscordIDs, rec.DiscordUserID)
		}
	}
	nicknames, dcDisplay := adm.batchLookupDisplayNames(ctx, store, lookupProjIDs, lookupDiscordIDs)

	ipBlockedCache := make(map[string]bool)
	checkIPBlocked := func(rawIP string) bool {
		ip := strings.TrimSpace(rawIP)
		if ip == "" {
			return false
		}
		if cached, ok := ipBlockedCache[ip]; ok {
			return cached
		}
		blocked := adm.isIPCurrentlyBlocked(ctx, ip)
		ipBlockedCache[ip] = blocked
		return blocked
	}

	resolveDiscord := func(uid string) (string, string) {
		if uid == "" {
			return "", ""
		}
		if info, ok := dcDisplay[uid]; ok {
			return discordDisplayName(info.Username, info.GlobalName, info.GuildNick, info.DiscordUserID), info.Username
		}
		if extraDiscordUsers != nil {
			if u, ok := extraDiscordUsers[uid]; ok {
				return discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID), u.Username
			}
		}
		return "", ""
	}

	activeViews := make([]recordTraceIdentityActiveView, 0, len(rawActive))
	for _, item := range rawActive {
		view := adminActiveRequestView{ActiveRequest: item}
		if nick := nicknames[item.UseID]; nick != "" {
			view.ProjectNickname = nick
		} else if nick := nicknames[item.ExpressProject]; nick != "" {
			view.ProjectNickname = nick
		}
		view.DiscordDisplayName, view.DiscordUsername = resolveDiscord(item.DiscordUserID)
		activeViews = append(activeViews, recordTraceIdentityActiveView{
			adminActiveRequestView: view,
			IPBlocked:              checkIPBlocked(item.ClientIP),
		})
	}

	recordViews := make([]recordTraceIdentityRecordView, 0, len(rawRecords))
	for _, rec := range rawRecords {
		mapped := toTraceUsageRecord(rec)
		dcName, dcUser := resolveDiscord(rec.DiscordUserID)
		recordViews = append(recordViews, recordTraceIdentityRecordView{
			recordTraceUsageRecord: mapped,
			ProjectNickname:        nicknames[rec.UseID],
			DiscordDisplayName:     dcName,
			DiscordUsername:        dcUser,
			IPBlocked:              checkIPBlocked(rec.ClientIP),
		})
	}
	return activeViews, recordViews, nicknames, checkIPBlocked
}

type recordTraceBlacklistRule struct {
	Target    string `json:"target"`
	IsCIDR    bool   `json:"is_cidr"`
	Note      string `json:"note"`
	ExpiresAt int64  `json:"expires_at"`
	Active    bool   `json:"active"`
	HitCount  int64  `json:"hit_count"`
	LastHitAt int64  `json:"last_hit_at"`
	CreatedAt int64  `json:"created_at"`
}

type recordTraceIPSummary struct {
	Target              string                           `json:"target"`
	IsCIDR              bool                             `json:"is_cidr"`
	Blocked             bool                             `json:"blocked"`
	BlacklistRules      []recordTraceBlacklistRule       `json:"blacklist_rules"`
	EffectiveRange      string                           `json:"effective_range"`
	MatchedProjects     []recordTraceIdentityProject     `json:"matched_projects"`
	MatchedDiscordUsers []recordTraceIdentityDiscordUser `json:"matched_discord_users"`
	RecentIPs           []recordTraceIdentityIP          `json:"recent_ips"`
	Stats               recordTraceIdentityStats         `json:"stats"`
	BlockCounts         map[string]int64                 `json:"block_counts"`
	BlockTotal          int                              `json:"block_total"`
	DiscordEventTotal   int                              `json:"discord_event_total"`
}

type recordTraceIPResponse struct {
	OK             bool                            `json:"ok"`
	Found          bool                            `json:"found"`
	Kind           string                          `json:"kind"`
	Message        string                          `json:"message"`
	Query          recordTraceIdentityQuery        `json:"query"`
	IPSummary      recordTraceIPSummary            `json:"ip_summary"`
	ActiveRequests []recordTraceIdentityActiveView `json:"active_requests"`
	Records        []recordTraceIdentityRecordView `json:"records"`
	Total          int                             `json:"total"`
	Limit          int                             `json:"limit"`
	Offset         int                             `json:"offset"`
	GatewayBlocks  []adminGatewayBlockItemView     `json:"gateway_blocks"`
	DiscordEvents  []db.DiscordAuthEvent           `json:"discord_events"`
}

type recordTraceNodeSummary struct {
	Keyword      string                   `json:"keyword"`
	MatchedNodes []string                 `json:"matched_nodes"`
	Stats        recordTraceIdentityStats `json:"stats"`
}

type recordTraceNodeResponse struct {
	OK             bool                            `json:"ok"`
	Found          bool                            `json:"found"`
	Kind           string                          `json:"kind"`
	Message        string                          `json:"message"`
	Query          recordTraceIdentityQuery        `json:"query"`
	NodeSummary    recordTraceNodeSummary          `json:"node_summary"`
	ActiveRequests []recordTraceIdentityActiveView `json:"active_requests"`
	Records        []recordTraceIdentityRecordView `json:"records"`
	Total          int                             `json:"total"`
	Limit          int                             `json:"limit"`
	Offset         int                             `json:"offset"`
}

type recordTraceGlobalSummary struct {
	Stats recordTraceIdentityStats `json:"stats"`
}

type recordTraceGlobalResponse struct {
	OK             bool                            `json:"ok"`
	Found          bool                            `json:"found"`
	Kind           string                          `json:"kind"`
	Message        string                          `json:"message"`
	Query          recordTraceIdentityQuery        `json:"query"`
	GlobalSummary  recordTraceGlobalSummary        `json:"global_summary"`
	ActiveRequests []recordTraceIdentityActiveView `json:"active_requests"`
	Records        []recordTraceIdentityRecordView `json:"records"`
	Total          int                             `json:"total"`
	Limit          int                             `json:"limit"`
	Offset         int                             `json:"offset"`
}

func (adm *AdminHandler) matchIPBlacklistRulesForTrace(
	ctx context.Context,
	store *db.UsageStore,
	target traceIPTarget,
	nowUnix int64,
) ([]recordTraceBlacklistRule, bool) {
	rules := []recordTraceBlacklistRule{}
	blocked := false
	if store == nil {
		if !target.IsCIDR {
			blocked = adm.isIPCurrentlyBlocked(ctx, target.Target)
		}
		return rules, blocked
	}
	entries, err := store.ListIPBlacklist(ctx, nowUnix)
	if err != nil {
		if !target.IsCIDR {
			blocked = adm.isIPCurrentlyBlocked(ctx, target.Target)
		}
		return rules, blocked
	}
	for _, entry := range entries {
		_, rulePrefix, _, normErr := db.NormalizeIPBlacklistTarget(entry.Target)
		if normErr != nil {
			continue
		}
		matched := false
		if !target.IsCIDR {
			matched = rulePrefix.Contains(target.Addr)
		} else {
			matched = rulePrefix.Overlaps(target.Prefix)
		}
		if !matched {
			continue
		}
		rules = append(rules, recordTraceBlacklistRule{
			Target:    entry.Target,
			IsCIDR:    entry.IsCIDR,
			Note:      entry.Note,
			ExpiresAt: entry.ExpiresAt,
			Active:    entry.Active,
			HitCount:  entry.HitCount,
			LastHitAt: entry.LastHitAt,
			CreatedAt: entry.CreatedAt,
		})
		if entry.Active && rulePrefix.Contains(target.Prefix.Addr()) && rulePrefix.Bits() <= target.Prefix.Bits() {
			blocked = true
		}
	}
	if !blocked && !target.IsCIDR {
		blocked = adm.isIPCurrentlyBlocked(ctx, target.Target)
	}
	return rules, blocked
}

func (adm *AdminHandler) executeIPRecordTrace(ctx context.Context, params recordTraceParams) (recordTraceIPResponse, int, string) {
	target := params.IPTarget
	if target.Target == "" {
		parsed, ok, errMsg := parseTraceIPTarget(params.Raw)
		if !ok {
			return recordTraceIPResponse{}, http.StatusBadRequest, errMsg
		}
		target = parsed
	}

	store := adm.usageStore()
	nowUnix := time.Now().Unix()
	effRange, effFrom, effTo := resolveTraceTimeWindow(params.Range, params.FromTS, params.ToTS, target.IsCIDR, nowUnix)

	if adm.gatewayBlocks != nil {
		_ = adm.gatewayBlocks.Flush(ctx)
	}
	if adm.ipBlacklist != nil {
		_ = adm.ipBlacklist.FlushHits(ctx)
	}

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// 1. 黑名单规则匹配与状态判定
	blacklistRules, targetBlocked := adm.matchIPBlacklistRulesForTrace(queryCtx, store, target, nowUnix)

	// 2. 命中该 IP/CIDR 的在途请求
	rawActiveList := adm.mergedActiveRequests()
	matchedRawActive := make([]stats.ActiveRequest, 0)
	for _, item := range rawActiveList {
		if !target.matchesIP(item.ClientIP) {
			continue
		}
		if !activeMatchesTraceFilters(item, params, effFrom, effTo) {
			continue
		}
		matchedRawActive = append(matchedRawActive, item)
	}

	// 3. 业务请求历史（QueryTraceUsage）
	usageFilter := db.TraceUsageFilter{
		FromTS:       effFrom,
		ToTS:         effTo,
		Outcome:      params.Outcome,
		OnlyFailed:   params.OnlyFailed,
		StatusCode:   params.StatusCode,
		ModelKeyword: params.Model,
		ErrorKeyword: params.ErrorQ,
		Limit:        params.Limit,
		Offset:       params.Offset,
	}
	if target.IsCIDR {
		usageFilter.ClientCIDR = target.Target
	} else {
		usageFilter.ClientIP = target.Target
	}
	var (
		rawRecords []db.UsageRecord
		total      int
		summary    db.TraceUsageSummary
	)
	if store != nil {
		var err error
		rawRecords, total, summary, err = store.QueryTraceUsage(queryCtx, usageFilter)
		if err != nil {
			return recordTraceIPResponse{}, http.StatusInternalServerError, "查询 IP 业务请求记录失败: " + err.Error()
		}
	}

	// 4. 门外拦截记录（单 IP 走精确索引匹配，CIDR 走网段包含匹配）
	gbItems := []adminGatewayBlockItemView{}
	blockCounts := normalizedGatewayBlockCounts(nil)
	blockTotal := 0
	if store != nil {
		gbQuery := db.GatewayBlockQuery{
			IncludeNoise: params.IncludeNoise,
			FromTS:       effFrom,
			ToTS:         effTo,
			Limit:        traceIPGatewayBlocksLimit,
			Offset:       0,
		}
		if target.IsCIDR {
			gbQuery.ClientCIDR = target.Target
		} else {
			gbQuery.IP = target.Target
		}
		gbRes, err := store.ListGatewayBlockEvents(queryCtx, gbQuery)
		if err != nil {
			return recordTraceIPResponse{}, http.StatusInternalServerError, "查询 IP 门外拦截记录失败: " + err.Error()
		}
		blockCounts = normalizedGatewayBlockCounts(gbRes.Counts)
		blockTotal = gbRes.Total
		gbItems = make([]adminGatewayBlockItemView, 0, len(gbRes.Items))
		gbBlockedCache := make(map[string]bool, len(gbRes.Items))
		for _, ev := range gbRes.Items {
			ip := strings.TrimSpace(ev.ClientIP)
			isBlk := false
			if ip != "" {
				if cached, exists := gbBlockedCache[ip]; exists {
					isBlk = cached
				} else {
					isBlk = adm.isIPCurrentlyBlocked(ctx, ip)
					gbBlockedCache[ip] = isBlk
				}
			}
			gbItems = append(gbItems, adminGatewayBlockItemView{
				GatewayBlockEvent: ev,
				IPBlocked:         isBlk,
			})
		}
	}

	// 5. Discord 认证审计事件
	dcEvents := []db.DiscordAuthEvent{}
	dcEventTotal := 0
	if store != nil {
		dcFilter := db.DiscordAuthEventFilter{
			FromTS: effFrom,
			ToTS:   effTo,
			Limit:  traceIPDiscordEventsLimit,
		}
		if target.IsCIDR {
			dcFilter.ClientCIDR = target.Target
		} else {
			dcFilter.ClientIP = target.Target
		}
		events, evTotal, err := store.ListDiscordAuthEventsFiltered(queryCtx, dcFilter)
		if err != nil {
			return recordTraceIPResponse{}, http.StatusInternalServerError, "查询 IP 关联 Discord 审计事件失败: " + err.Error()
		}
		dcEvents = nonNilSlice(events)
		dcEventTotal = evTotal
	}

	// 6. 反查关联项目与关联 Discord 用户
	projectSet := make(map[string]struct{})
	discordIDSet := make(map[string]struct{})
	addProj := func(pid string) {
		pid = strings.TrimSpace(pid)
		if pid == "" || strings.EqualFold(pid, "anonymous") {
			return
		}
		projectSet[pid] = struct{}{}
	}
	addUser := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid != "" {
			discordIDSet[uid] = struct{}{}
		}
	}
	for _, pid := range summary.AssociatedProjects {
		addProj(pid)
	}
	for _, uid := range summary.AssociatedUsers {
		addUser(uid)
	}
	for _, act := range matchedRawActive {
		addProj(act.UseID)
		addProj(act.ExpressProject)
		addUser(act.DiscordUserID)
	}
	for _, rec := range rawRecords {
		addProj(rec.UseID)
		addUser(rec.DiscordUserID)
	}
	for _, ev := range dcEvents {
		addUser(ev.DiscordUserID)
	}

	projList := make([]string, 0, len(projectSet))
	for pid := range projectSet {
		projList = append(projList, pid)
	}
	slices.Sort(projList)

	projNickMap := map[string]string{}
	projDiscordMap := map[string][]string{}
	discordUserMap := make(map[string]db.DiscordUser, len(discordIDSet))
	if store != nil {
		if len(projList) > 0 {
			if nicks, err := store.ProjectNicknamesByIDs(queryCtx, projList); err == nil {
				projNickMap = nicks
			}
			if usersByProj, err := store.ListDiscordUsersByProjectIDs(queryCtx, projList); err == nil {
				projDiscordMap = usersByProj
				for _, uids := range usersByProj {
					for _, uid := range uids {
						addUser(uid)
					}
				}
			}
		}
		dcUIDList := make([]string, 0, len(discordIDSet))
		for uid := range discordIDSet {
			dcUIDList = append(dcUIDList, uid)
		}
		slices.Sort(dcUIDList)
		for i, uid := range dcUIDList {
			if i >= traceIdentitySearchLimit {
				break
			}
			if u, found, err := store.GetDiscordUser(queryCtx, uid); err == nil && found {
				discordUserMap[uid] = u
			}
		}
	}

	matchedProjects := make([]recordTraceIdentityProject, 0, len(projList))
	for _, pid := range projList {
		dcUID := ""
		if uids := projDiscordMap[pid]; len(uids) > 0 {
			dcUID = uids[0]
		}
		matchedProjects = append(matchedProjects, recordTraceIdentityProject{
			ProjectID:     pid,
			Nickname:      projNickMap[pid],
			DiscordUserID: dcUID,
		})
	}

	matchedDiscordUsers := make([]recordTraceIdentityDiscordUser, 0, len(discordUserMap))
	for _, u := range discordUserMap {
		matchedDiscordUsers = append(matchedDiscordUsers, recordTraceIdentityDiscordUser{
			DiscordUserID:   u.DiscordUserID,
			Username:        u.Username,
			GlobalName:      u.GlobalName,
			GuildNick:       u.GuildNick,
			DisplayName:     discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID),
			Status:          u.Status,
			EffectiveStatus: u.EffectiveStatus(nowUnix),
			DenyReason:      u.DenyReason,
			Note:            u.Note,
			VerifiedAt:      u.VerifiedAt,
			ExpiresAt:       u.ExpiresAt,
			LastSeenAt:      u.LastSeenAt,
		})
	}
	slices.SortFunc(matchedDiscordUsers, func(a, b recordTraceIdentityDiscordUser) int {
		if c := cmp.Compare(b.LastSeenAt, a.LastSeenAt); c != 0 {
			return c
		}
		return cmp.Compare(a.DiscordUserID, b.DiscordUserID)
	})

	activeViews, recordViews, _, checkIPBlocked := adm.enrichTraceActiveAndRecords(ctx, store, matchedRawActive, rawRecords, discordUserMap)

	recentIPs := make([]recordTraceIdentityIP, 0, len(summary.RecentIPs)+1)
	seenIP := make(map[string]struct{}, len(summary.RecentIPs)+len(matchedRawActive)+len(gbItems))
	addRecentIP := func(rawIP string) {
		ip := strings.TrimSpace(rawIP)
		if ip == "" || len(recentIPs) >= 20 {
			return
		}
		if _, dup := seenIP[ip]; dup {
			return
		}
		seenIP[ip] = struct{}{}
		recentIPs = append(recentIPs, recordTraceIdentityIP{IP: ip, Blocked: checkIPBlocked(ip)})
	}
	for _, act := range matchedRawActive {
		addRecentIP(act.ClientIP)
	}
	for _, ip := range summary.RecentIPs {
		addRecentIP(ip)
	}
	for _, ev := range gbItems {
		addRecentIP(ev.ClientIP)
	}
	for _, ev := range dcEvents {
		addRecentIP(ev.IP)
	}

	found := len(blacklistRules) > 0 ||
		len(activeViews) > 0 ||
		total > 0 ||
		summary.Total > 0 ||
		blockTotal > 0 ||
		dcEventTotal > 0 ||
		len(matchedProjects) > 0 ||
		len(matchedDiscordUsers) > 0

	message := ""
	if !found {
		message = "该 IP 或网段在当前时间范围与筛选条件下暂无业务请求、门外拦截、黑名单规则或 Discord 审计记录"
	}

	return recordTraceIPResponse{
		OK:      true,
		Found:   found,
		Kind:    traceKindIP,
		Message: message,
		Query:   buildTraceListQuery(params, traceModeIP, effRange, effFrom, effTo),
		IPSummary: recordTraceIPSummary{
			Target:              target.Target,
			IsCIDR:              target.IsCIDR,
			Blocked:             targetBlocked,
			BlacklistRules:      blacklistRules,
			EffectiveRange:      effRange,
			MatchedProjects:     matchedProjects,
			MatchedDiscordUsers: matchedDiscordUsers,
			RecentIPs:           recentIPs,
			Stats:               traceStatsFromSummary(summary),
			BlockCounts:         blockCounts,
			BlockTotal:          blockTotal,
			DiscordEventTotal:   dcEventTotal,
		},
		ActiveRequests: activeViews,
		Records:        recordViews,
		Total:          total,
		Limit:          params.Limit,
		Offset:         params.Offset,
		GatewayBlocks:  gbItems,
		DiscordEvents:  dcEvents,
	}, http.StatusOK, ""
}

func (adm *AdminHandler) executeNodeRecordTrace(ctx context.Context, params recordTraceParams) (recordTraceNodeResponse, int, string) {
	store := adm.usageStore()
	kw := strings.TrimSpace(params.Raw)
	lowerKW := strings.ToLower(kw)
	nowUnix := time.Now().Unix()
	effRange, effFrom, effTo := resolveTraceTimeWindow(params.Range, params.FromTS, params.ToTS, false, nowUnix)

	queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	// 1. 预收集出口池中按名称或 URI 命中的节点名，以便在途请求也能通过 URI 关键词命中
	poolMatchedNames := make(map[string]struct{})
	if adm.deps.Exit != nil {
		for _, n := range adm.deps.Exit.LoadNodes() {
			if strings.Contains(strings.ToLower(n.Name), lowerKW) || strings.Contains(strings.ToLower(n.RawURI), lowerKW) {
				if name := strings.TrimSpace(n.Name); name != "" {
					poolMatchedNames[name] = struct{}{}
				}
			}
		}
	}

	// 2. 筛选命中节点名或已匹配 URI 对应节点的在途请求
	rawActiveList := adm.mergedActiveRequests()
	matchedRawActive := make([]stats.ActiveRequest, 0)
	for _, item := range rawActiveList {
		_, byURI := poolMatchedNames[strings.TrimSpace(item.NodeName)]
		if !byURI && !strings.Contains(strings.ToLower(item.NodeName), lowerKW) {
			continue
		}
		if !activeMatchesTraceFilters(item, params, effFrom, effTo) {
			continue
		}
		matchedRawActive = append(matchedRawActive, item)
	}

	// 3. 分页查询业务历史与聚合统计
	var (
		rawRecords []db.UsageRecord
		total      int
		summary    db.TraceUsageSummary
	)
	if store != nil {
		var err error
		rawRecords, total, summary, err = store.QueryTraceUsage(queryCtx, db.TraceUsageFilter{
			NodeKeyword:  kw,
			FromTS:       effFrom,
			ToTS:         effTo,
			Outcome:      params.Outcome,
			OnlyFailed:   params.OnlyFailed,
			StatusCode:   params.StatusCode,
			ModelKeyword: params.Model,
			ErrorKeyword: params.ErrorQ,
			Limit:        params.Limit,
			Offset:       params.Offset,
		})
		if err != nil {
			return recordTraceNodeResponse{}, http.StatusInternalServerError, "查询节点请求记录失败: " + err.Error()
		}
	}

	// 4. 汇总去重匹配节点名列表
	nodeSet := make(map[string]struct{}, len(poolMatchedNames))
	addNode := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" {
			nodeSet[name] = struct{}{}
		}
	}
	for name := range poolMatchedNames {
		addNode(name)
	}
	for _, act := range matchedRawActive {
		addNode(act.NodeName)
	}
	for _, rec := range rawRecords {
		addNode(rec.NodeName)
	}
	matchedNodes := make([]string, 0, len(nodeSet))
	for name := range nodeSet {
		matchedNodes = append(matchedNodes, name)
	}
	slices.Sort(matchedNodes)

	activeViews, recordViews, _, _ := adm.enrichTraceActiveAndRecords(ctx, store, matchedRawActive, rawRecords, nil)

	found := len(activeViews) > 0 || total > 0 || summary.Total > 0 || len(matchedNodes) > 0
	message := ""
	if !found {
		message = "未查询到匹配该出口节点的在途或历史请求记录"
	}

	return recordTraceNodeResponse{
		OK:      true,
		Found:   found,
		Kind:    traceKindNode,
		Message: message,
		Query:   buildTraceListQuery(params, traceModeNode, effRange, effFrom, effTo),
		NodeSummary: recordTraceNodeSummary{
			Keyword:      kw,
			MatchedNodes: matchedNodes,
			Stats:        traceStatsFromSummary(summary),
		},
		ActiveRequests: activeViews,
		Records:        recordViews,
		Total:          total,
		Limit:          params.Limit,
		Offset:         params.Offset,
	}, http.StatusOK, ""
}

func (adm *AdminHandler) executeGlobalRecordTrace(ctx context.Context, params recordTraceParams) (recordTraceGlobalResponse, int, string) {
	store := adm.usageStore()
	nowUnix := time.Now().Unix()
	effRange, effFrom, effTo := resolveTraceTimeWindow(params.Range, params.FromTS, params.ToTS, false, nowUnix)

	queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	// 1. 按筛选条件过滤在途请求
	rawActiveList := adm.mergedActiveRequests()
	matchedRawActive := make([]stats.ActiveRequest, 0)
	for _, item := range rawActiveList {
		if !activeMatchesTraceFilters(item, params, effFrom, effTo) {
			continue
		}
		matchedRawActive = append(matchedRawActive, item)
	}

	// 2. 全局组合条件查询
	var (
		rawRecords []db.UsageRecord
		total      int
		summary    db.TraceUsageSummary
	)
	if store != nil {
		var err error
		rawRecords, total, summary, err = store.QueryTraceUsage(queryCtx, db.TraceUsageFilter{
			FromTS:       effFrom,
			ToTS:         effTo,
			Outcome:      params.Outcome,
			OnlyFailed:   params.OnlyFailed,
			StatusCode:   params.StatusCode,
			ModelKeyword: params.Model,
			ErrorKeyword: params.ErrorQ,
			Limit:        params.Limit,
			Offset:       params.Offset,
		})
		if err != nil {
			return recordTraceGlobalResponse{}, http.StatusInternalServerError, "全局条件查询请求记录失败: " + err.Error()
		}
	}

	activeViews, recordViews, _, _ := adm.enrichTraceActiveAndRecords(ctx, store, matchedRawActive, rawRecords, nil)

	found := len(activeViews) > 0 || total > 0 || summary.Total > 0
	message := ""
	if !found {
		message = "在当前全局筛选条件下未查询到匹配的在途或历史请求记录"
	}

	return recordTraceGlobalResponse{
		OK:      true,
		Found:   found,
		Kind:    traceKindGlobal,
		Message: message,
		Query:   buildTraceListQuery(params, traceModeGlobal, effRange, effFrom, effTo),
		GlobalSummary: recordTraceGlobalSummary{
			Stats: traceStatsFromSummary(summary),
		},
		ActiveRequests: activeViews,
		Records:        recordViews,
		Total:          total,
		Limit:          params.Limit,
		Offset:         params.Offset,
	}, http.StatusOK, ""
}
