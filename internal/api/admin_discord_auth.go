package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type adminDiscordUserView struct {
	DiscordUserID    string                  `json:"discord_user_id"`
	Username         string                  `json:"username"`
	GlobalName       string                  `json:"global_name"`
	GuildNick        string                  `json:"guild_nick"`
	DisplayName      string                  `json:"display_name"`
	AvatarHash       string                  `json:"avatar_hash"`
	AvatarURL        string                  `json:"avatar_url"`
	Roles            []string                `json:"roles"`
	Status           string                  `json:"status"`
	EffectiveStatus  string                  `json:"effective_status"`
	TokenVersion     int                     `json:"token_version"`
	PassIssuedAt     int64                   `json:"pass_issued_at"`
	DenyReason       string                  `json:"deny_reason"`
	VerifiedAt       int64                   `json:"verified_at"`
	ExpiresAt        int64                   `json:"expires_at"`
	LastSeenAt       int64                   `json:"last_seen_at"`
	CreatedAt        int64                   `json:"created_at"`
	UpdatedAt        int64                   `json:"updated_at"`
	Note             string                  `json:"note"`
	HasOAuthToken    bool                    `json:"has_oauth_token"`
	ActiveConcurrent int                     `json:"active_concurrent"`
	ProjectCount     int                     `json:"project_count"`
	Projects         []db.DiscordUserProject `json:"projects"`
	Nicknames        []string                `json:"nicknames"`
	Requests24h      int64                   `json:"requests_24h"`
	TotalRequests    int64                   `json:"total_requests"`
	CostUSD24h       float64                 `json:"cost_usd_24h"`
	CostCNY24h       float64                 `json:"cost_cny_24h"`
	TotalCostUSD     float64                 `json:"total_cost_usd"`
	TotalCostCNY     float64                 `json:"total_cost_cny"`
}

func (adm *AdminHandler) buildAdminDiscordUserView(it db.DiscordUserListItem) adminDiscordUserView {
	activeConc := 0
	if adm.discordAuth != nil {
		activeConc = adm.discordAuth.activeConcurrent(it.DiscordUserID)
	}
	return adminDiscordUserView{
		DiscordUserID:    it.DiscordUserID,
		Username:         it.Username,
		GlobalName:       it.GlobalName,
		GuildNick:        it.GuildNick,
		DisplayName:      discordDisplayName(it.Username, it.GlobalName, it.GuildNick, it.DiscordUserID),
		AvatarHash:       it.AvatarHash,
		AvatarURL:        discordAvatarURL(it.DiscordUserID, it.AvatarHash),
		Roles:            nonNilSlice(it.Roles),
		Status:           it.Status,
		EffectiveStatus:  it.EffectiveStatus,
		TokenVersion:     it.TokenVersion,
		PassIssuedAt:     it.PassIssuedAt,
		DenyReason:       it.DenyReason,
		VerifiedAt:       it.VerifiedAt,
		ExpiresAt:        it.ExpiresAt,
		LastSeenAt:       it.LastSeenAt,
		CreatedAt:        it.CreatedAt,
		UpdatedAt:        it.UpdatedAt,
		Note:             it.Note,
		HasOAuthToken:    it.HasOAuthToken,
		ActiveConcurrent: activeConc,
		ProjectCount:     it.ProjectCount,
		Projects:         nonNilSlice(it.Projects),
		Nicknames:        nonNilSlice(it.Nicknames),
		Requests24h:      it.Requests24h,
		TotalRequests:    it.TotalRequests,
		CostUSD24h:       floatValOrZero(it.CostUSD24h),
		CostCNY24h:       floatValOrZero(it.CostCNY24h),
		TotalCostUSD:     floatValOrZero(it.TotalCostUSD),
		TotalCostCNY:     floatValOrZero(it.TotalCostCNY),
	}
}

func floatValOrZero(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func (adm *AdminHandler) requireDiscordStore(w http.ResponseWriter) (*db.UsageStore, bool) {
	store := adm.deps.Stats
	if store == nil && adm.discordAuth != nil {
		store = adm.discordAuth.store
	}
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("统计数据库未初始化"))
		return nil, false
	}
	return store, true
}

func (adm *AdminHandler) adminDiscordAuthUsers(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort_by"))
	sortDir := strings.TrimSpace(r.URL.Query().Get("sort_dir"))
	page, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page")))
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}

	var nowUnix int64
	if adm.discordAuth != nil {
		nowUnix = adm.discordAuth.now().Unix()
	} else {
		nowUnix = time.Now().Unix()
	}

	var activeConcMap map[string]int
	if strings.EqualFold(sortBy, "active_concurrent") && adm.discordAuth != nil {
		activeConcMap = adm.discordAuth.snapshotActiveConcurrent()
	}

	res, err := store.ListDiscordUsersPage(r.Context(), db.DiscordUsersQuery{
		Search:           q,
		Status:           status,
		SortBy:           sortBy,
		SortDir:          sortDir,
		ActiveConcurrent: activeConcMap,
		Page:             page,
		Limit:            limit,
		Now:              nowUnix,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("查询 Discord 用户列表失败: "+err.Error()))
		return
	}

	users := make([]adminDiscordUserView, 0, len(res.Items))
	for _, it := range res.Items {
		users = append(users, adm.buildAdminDiscordUserView(it))
	}

	passEpoch := config.DefaultDiscordPassEpoch
	if adm.cfg != nil {
		passEpoch = adm.cfg.PublicService().DiscordAuth.PassEpoch
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                          true,
		"users":                       users,
		"total":                       res.Total,
		"page":                        res.Page,
		"limit":                       res.Limit,
		"pass_epoch":                  passEpoch,
		"summary":                     res.Summary,
		"default_refresh_interval_ms": discordRefreshDefaultIntervalMs,
	})
}

func (adm *AdminHandler) stopDiscordUserInflight(uid string) int {
	if uid == "" {
		return 0
	}
	// 先通过 stats/PeerBridge 置 stopped=true 并取消已登记在途请求，保证错误准确归类为「管理员取消」；
	// 再通过 discordAuth.cancelInflightContexts 兜底掐断尚在读请求体阶段的早期请求。
	stopped := 0
	if adm.peer != nil {
		stopped = adm.peer.StopRequestsByDiscordUser(uid)
	} else {
		stopped = stats.CancelReqsByDiscordUser(uid)
	}
	if adm.discordAuth != nil {
		if ctxStopped := adm.discordAuth.cancelInflightContexts(uid); ctxStopped > stopped {
			stopped = ctxStopped
		}
	}
	return stopped
}

func (adm *AdminHandler) stopAllDiscordInflight() int {
	stopped := 0
	if adm.peer != nil {
		stopped = adm.peer.StopAllDiscordRequests()
	} else {
		stopped = stats.CancelAllDiscordReqs()
	}
	if adm.discordAuth != nil {
		if ctxStopped := adm.discordAuth.cancelAllInflightContexts(); ctxStopped > stopped {
			stopped = ctxStopped
		}
	}
	return stopped
}

func (adm *AdminHandler) adminDiscordAuthRevokeUser(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	var body struct {
		DiscordUserID string `json:"discord_user_id"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	uid := strings.TrimSpace(body.DiscordUserID)
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 discord_user_id"))
		return
	}
	nextVer, err := store.RotateDiscordUserTokenVersion(r.Context(), uid, true)
	if err != nil {
		if errors.Is(err, db.ErrDiscordUserNotFound) {
			writeJSON(w, http.StatusNotFound, adminErr("未找到该 Discord 用户"))
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("吊销用户通行证失败: "+err.Error()))
		return
	}
	if adm.discordAuth != nil {
		adm.discordAuth.evictUser(uid)
	}
	stopped := adm.stopDiscordUserInflight(uid)
	if adm.discordAuth != nil {
		username := ""
		if u, found, _ := store.GetDiscordUser(r.Context(), uid); found {
			username = u.Username
		}
		adm.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: uid,
			Username:      username,
			EventType:     "admin_revoke",
			Success:       true,
			Detail:        fmt.Sprintf("admin revoked user, token_version -> %d, stopped_inflight=%d", nextVer, stopped),
			IP:            discordClientIP(r),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token_version": nextVer, "stopped_inflight": stopped})
}

func (adm *AdminHandler) adminDiscordAuthBanUser(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	var body struct {
		DiscordUserID string  `json:"discord_user_id"`
		Banned        bool    `json:"banned"`
		Note          *string `json:"note"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	uid := strings.TrimSpace(body.DiscordUserID)
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 discord_user_id"))
		return
	}
	if body.Note != nil {
		if utf8.RuneCountInString(*body.Note) > 500 || containsControlChars(*body.Note) {
			writeJSON(w, http.StatusBadRequest, adminErr("备注长度不能超过 500 字符且不能包含控制字符"))
			return
		}
	}
	if err := store.SetDiscordUserBanned(r.Context(), uid, body.Banned, body.Note); err != nil {
		if errors.Is(err, db.ErrDiscordUserNotFound) {
			writeJSON(w, http.StatusNotFound, adminErr("未找到该 Discord 用户"))
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("更新拉黑状态失败: "+err.Error()))
		return
	}
	if adm.discordAuth != nil {
		adm.discordAuth.evictUser(uid)
	}
	stopped := 0
	if body.Banned {
		stopped = adm.stopDiscordUserInflight(uid)
	}
	if adm.discordAuth != nil {
		username := ""
		if u, found, _ := store.GetDiscordUser(r.Context(), uid); found {
			username = u.Username
		}
		evType := "admin_unban"
		detail := "admin unbanned user (status -> revoked)"
		if body.Banned {
			evType = "admin_ban"
			detail = fmt.Sprintf("admin banned user, stopped_inflight=%d", stopped)
		}
		adm.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: uid,
			Username:      username,
			EventType:     evType,
			Success:       true,
			Detail:        detail,
			IP:            discordClientIP(r),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped_inflight": stopped})
}

func (adm *AdminHandler) adminDiscordAuthSetNote(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	var body struct {
		DiscordUserID string `json:"discord_user_id"`
		Note          string `json:"note"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	uid := strings.TrimSpace(body.DiscordUserID)
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 discord_user_id"))
		return
	}
	if utf8.RuneCountInString(body.Note) > 500 || containsControlChars(body.Note) {
		writeJSON(w, http.StatusBadRequest, adminErr("备注长度不能超过 500 字符且不能包含控制字符"))
		return
	}
	if err := store.SetDiscordUserNote(r.Context(), uid, body.Note); err != nil {
		if errors.Is(err, db.ErrDiscordUserNotFound) {
			writeJSON(w, http.StatusNotFound, adminErr("未找到该 Discord 用户"))
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("更新备注失败: "+err.Error()))
		return
	}
	if adm.discordAuth != nil {
		adm.discordAuth.evictUser(uid)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminDiscordAuthResetProjects(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	var body struct {
		DiscordUserID string `json:"discord_user_id"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	uid := strings.TrimSpace(body.DiscordUserID)
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 discord_user_id"))
		return
	}
	if err := store.ResetDiscordUserProjects(r.Context(), uid); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("清空关联项目失败: "+err.Error()))
		return
	}
	if adm.discordAuth != nil {
		adm.discordAuth.evictUser(uid)
		username := ""
		if u, found, _ := store.GetDiscordUser(r.Context(), uid); found {
			username = u.Username
		}
		adm.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: uid,
			Username:      username,
			EventType:     "admin_reset_projects",
			Success:       true,
			Detail:        "admin reset associated projects",
			IP:            discordClientIP(r),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) resolveAdminDiscordAuthConfig() config.EffectiveDiscordAuth {
	raw := config.Load().PublicService
	return config.ResolveDiscordAuth(raw.DiscordAuth, true)
}

func (adm *AdminHandler) adminDiscordAuthRefreshUser(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	if adm.discordAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("Discord 验证服务未初始化"))
		return
	}
	var body struct {
		DiscordUserID string `json:"discord_user_id"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	uid := strings.TrimSpace(body.DiscordUserID)
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 discord_user_id"))
		return
	}

	da := adm.resolveAdminDiscordAuthConfig()
	outcome, err := adm.discordAuth.refreshDiscordUser(
		r.Context(),
		da,
		uid,
		adm.stopDiscordUserInflight,
		true,
		discordClientIP(r),
	)
	if err != nil {
		if errors.Is(err, db.ErrDiscordUserNotFound) {
			writeJSON(w, http.StatusNotFound, adminErr("未找到该 Discord 用户"))
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("刷新 Discord 用户状态失败: "+err.Error()))
		return
	}

	nowUnix := adm.discordAuth.now().Unix()
	var userView *adminDiscordUserView
	if item, found, itemErr := store.GetDiscordUserListItem(r.Context(), uid, nowUnix); itemErr == nil && found {
		v := adm.buildAdminDiscordUserView(item)
		userView = &v
	}

	okResult := outcome.Outcome == discordRefreshOutcomeUpdated ||
		outcome.Outcome == discordRefreshOutcomeDemoted ||
		outcome.Outcome == discordRefreshOutcomeRecoveredEligible

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 okResult,
		"discord_user_id":    outcome.DiscordUserID,
		"outcome":            outcome.Outcome,
		"updated":            outcome.Updated,
		"demoted":            outcome.Demoted,
		"recovered_eligible": outcome.RecoveredEligible,
		"stopped_inflight":   outcome.StoppedInflight,
		"deny_reason":        outcome.DenyReason,
		"message":            outcome.Message,
		"user":               userView,
	})
}

type adminDiscordRefreshAllSummary struct {
	Total             int  `json:"total"`
	Processed         int  `json:"processed"`
	Updated           int  `json:"updated"`
	Demoted           int  `json:"demoted"`
	RecoveredEligible int  `json:"recovered_eligible"`
	NoToken           int  `json:"no_token"`
	RevokedGrant      int  `json:"revoked_grant"`
	Failed            int  `json:"failed"`
	StoppedInflight   int  `json:"stopped_inflight"`
	Cancelled         bool `json:"cancelled"`
	AbortedRateLimit  bool `json:"aborted_rate_limit"`
	IntervalMs        int  `json:"interval_ms"`
}

func (adm *AdminHandler) adminDiscordAuthRefreshAll(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	if adm.discordAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("Discord 验证服务未初始化"))
		return
	}

	// 解析可选 JSON 请求体 {"interval_ms": 2000}，兼容老调用不传 body 或传空 JSON {}。
	var reqBody struct {
		IntervalMs *int `json:"interval_ms"`
	}
	if r.Body != nil {
		rawBody, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if readErr != nil {
			writeJSON(w, http.StatusBadRequest, adminErr("读取刷新参数失败"))
			return
		}
		if trimmed := bytes.TrimSpace(rawBody); len(trimmed) > 0 {
			if unmarshalErr := json.Unmarshal(trimmed, &reqBody); unmarshalErr != nil {
				writeJSON(w, http.StatusBadRequest, adminErr("请求参数格式无效"))
				return
			}
		}
	}
	throttle := adm.discordAuth.refreshThrottle
	intervalMs := int(throttle / time.Millisecond)
	if reqBody.IntervalMs != nil {
		if *reqBody.IntervalMs < discordRefreshMinIntervalMs || *reqBody.IntervalMs > discordRefreshMaxIntervalMs {
			writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("用户间查询间隔须在 %d 到 %d 毫秒之间", discordRefreshMinIntervalMs, discordRefreshMaxIntervalMs)))
			return
		}
		intervalMs = *reqBody.IntervalMs
		throttle = time.Duration(intervalMs) * time.Millisecond
	}

	if !adm.discordAuth.refreshAllRunning.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusConflict, adminErr("全员刷新任务正在进行中，请等待当前任务完成"))
		return
	}
	defer adm.discordAuth.refreshAllRunning.Store(false)

	uids, err := store.ListAllDiscordUserIDs(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("读取 Discord 用户列表失败: "+err.Error()))
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	writeLine := func(v any) bool {
		if encodeErr := enc.Encode(v); encodeErr != nil {
			return false
		}
		_ = rc.Flush()
		return true
	}

	da := adm.resolveAdminDiscordAuthConfig()
	clientIP := discordClientIP(r)
	ctx := r.Context()

	summary := adminDiscordRefreshAllSummary{
		Total:      len(uids),
		IntervalMs: intervalMs,
	}
	prevUsedAPI := false
	consecutive429 := 0

	for i, uid := range uids {
		if ctx.Err() != nil {
			summary.Cancelled = true
			break
		}
		if prevUsedAPI && throttle > 0 {
			if sleepErr := adm.discordAuth.sleepCtx(ctx, throttle); sleepErr != nil {
				summary.Cancelled = true
				break
			}
		}

		res, refreshErr := adm.discordAuth.refreshDiscordUser(
			ctx,
			da,
			uid,
			adm.stopDiscordUserInflight,
			false,
			clientIP,
		)
		if ctx.Err() != nil {
			summary.Cancelled = true
			break
		}
		if refreshErr != nil {
			if errors.Is(refreshErr, db.ErrDiscordUserNotFound) {
				prevUsedAPI = false
				continue
			}
			res = discordUserRefreshOutcome{
				DiscordUserID: uid,
				Outcome:       discordRefreshOutcomeFailed,
				Message:       "刷新失败: " + refreshErr.Error(),
			}
		}
		prevUsedAPI = res.UsedDiscordAPI
		summary.Processed++
		summary.StoppedInflight += res.StoppedInflight
		switch res.Outcome {
		case discordRefreshOutcomeUpdated:
			summary.Updated++
		case discordRefreshOutcomeDemoted:
			summary.Demoted++
		case discordRefreshOutcomeRecoveredEligible:
			summary.RecoveredEligible++
		case discordRefreshOutcomeNoToken:
			summary.NoToken++
		case discordRefreshOutcomeRevokedGrant:
			summary.RevokedGrant++
		default:
			summary.Failed++
		}

		if res.UsedDiscordAPI {
			if res.Hit429 {
				consecutive429++
			} else {
				consecutive429 = 0
			}
		}

		if !writeLine(map[string]any{
			"type":               "progress",
			"done":               i + 1,
			"total":              summary.Total,
			"discord_user_id":    res.DiscordUserID,
			"username":           res.Username,
			"outcome":            res.Outcome,
			"updated":            res.Updated,
			"demoted":            res.Demoted,
			"recovered_eligible": res.RecoveredEligible,
			"stopped_inflight":   res.StoppedInflight,
			"hit_429":            res.Hit429,
			"message":            res.Message,
		}) {
			summary.Cancelled = true
			break
		}

		if consecutive429 >= discordRefreshConsecutive429Abort {
			summary.AbortedRateLimit = true
			break
		}
	}

	auditCtx, auditCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer auditCancel()
	auditReasonCode := ""
	if summary.AbortedRateLimit {
		auditReasonCode = "rate_limited"
	}
	adm.discordAuth.recordEvent(auditCtx, db.DiscordAuthEvent{
		EventType:  "admin_refresh_all",
		Success:    !summary.Cancelled && !summary.AbortedRateLimit,
		ReasonCode: auditReasonCode,
		Detail: fmt.Sprintf(
			"total=%d, processed=%d, updated=%d, demoted=%d, recovered_eligible=%d, no_token=%d, revoked_grant=%d, failed=%d, stopped_inflight=%d, interval_ms=%d, aborted_rate_limit=%t, cancelled=%t",
			summary.Total, summary.Processed, summary.Updated, summary.Demoted,
			summary.RecoveredEligible, summary.NoToken, summary.RevokedGrant,
			summary.Failed, summary.StoppedInflight, summary.IntervalMs,
			summary.AbortedRateLimit, summary.Cancelled,
		),
		IP: clientIP,
	})

	if !summary.Cancelled {
		_ = writeLine(map[string]any{
			"type":    "done",
			"summary": summary,
		})
	}
}

func (adm *AdminHandler) adminDiscordAuthApplyPassTTL(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	var body struct {
		PassTTLDays *int `json:"pass_ttl_days"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if body.PassTTLDays == nil {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少 pass_ttl_days"))
		return
	}
	days := *body.PassTTLDays
	if days < 0 || days > config.MaxDiscordPassTTLDays {
		writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("代理密码有效期天数须在 0 到 %d 之间", config.MaxDiscordPassTTLDays)))
		return
	}

	ps := config.Load().PublicService
	ps.DiscordAuth.PassTTLDays = config.IntPtr(days)
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存代理密码有效期失败: "+err.Error()))
		return
	}

	var nowUnix int64
	if adm.discordAuth != nil {
		nowUnix = adm.discordAuth.now().Unix()
	} else {
		nowUnix = time.Now().Unix()
	}

	recalc, err := store.RecalculateDiscordActiveUsersExpiry(r.Context(), days, nowUnix)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("批量更新用户有效期失败: "+err.Error()))
		return
	}

	if adm.discordAuth != nil {
		adm.discordAuth.evictAll()
		label := "长期有效"
		if days > 0 {
			label = fmt.Sprintf("%d 天", days)
		}
		adm.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType: "admin_apply_pass_ttl",
			Success:   true,
			Detail:    fmt.Sprintf("pass_ttl_days=%s, updated=%d, active=%d, expired=%d", label, recalc.Updated, recalc.ActiveCount, recalc.ExpiredCount),
			IP:        discordClientIP(r),
		})
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"pass_ttl_days": days,
		"updated":       recalc.Updated,
		"active":        recalc.ActiveCount,
		"expired":       recalc.ExpiredCount,
	})
}

func (adm *AdminHandler) adminDiscordAuthRevokeAll(w http.ResponseWriter, r *http.Request) {
	ps := config.Load().PublicService
	nextEpoch := ps.DiscordAuth.PassEpoch
	if nextEpoch < config.DefaultDiscordPassEpoch {
		nextEpoch = config.DefaultDiscordPassEpoch
	}
	nextEpoch++
	ps.DiscordAuth.PassEpoch = nextEpoch
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存全局通行证版本失败: "+err.Error()))
		return
	}
	if adm.discordAuth != nil {
		adm.discordAuth.evictAll()
	}
	stopped := adm.stopAllDiscordInflight()
	if adm.discordAuth != nil {
		adm.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType: "admin_revoke_all",
			Success:   true,
			Detail:    fmt.Sprintf("pass_epoch -> %d, stopped_inflight=%d", nextEpoch, stopped),
			IP:        discordClientIP(r),
		})
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pass_epoch": nextEpoch, "stopped_inflight": stopped})
}

func (adm *AdminHandler) adminDiscordAuthEvents(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireDiscordStore(w)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if limit <= 0 {
		limit = 50
	}
	if limit > db.DiscordAuthEventsMaxRows {
		limit = db.DiscordAuthEventsMaxRows
	}
	events, err := store.ListDiscordAuthEvents(r.Context(), limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("读取认证审计日志失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"events": nonNilSlice(events),
	})
}

type adminDiscordCheckItem struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (adm *AdminHandler) adminDiscordAuthCheck(w http.ResponseWriter, r *http.Request) {
	raw := config.Load().PublicService
	da := config.ResolveDiscordAuth(raw.DiscordAuth, true)
	effRedirect := da.EffectiveRedirectURL(strings.TrimSpace(raw.DefaultServerURL), requestOriginForNotice(r))

	checks := make([]adminDiscordCheckItem, 0, 4)

	// 1. Client ID 与 Client Secret 检查
	switch {
	case da.ClientID == "" && !da.ClientSecretConfigured:
		checks = append(checks, adminDiscordCheckItem{
			Key: "config_basic", Label: "Client ID 与 Client Secret", OK: false,
			Message: "尚未填写 Client ID 与 Client Secret",
		})
	case da.ClientID == "":
		checks = append(checks, adminDiscordCheckItem{
			Key: "config_basic", Label: "Client ID 与 Client Secret", OK: false,
			Message: "尚未填写 Client ID",
		})
	case !config.ValidDiscordSnowflake(da.ClientID):
		checks = append(checks, adminDiscordCheckItem{
			Key: "config_basic", Label: "Client ID 与 Client Secret", OK: false,
			Message: "Client ID 不是合法的 17–20 位纯数字 Discord Snowflake",
		})
	case !da.ClientSecretConfigured:
		checks = append(checks, adminDiscordCheckItem{
			Key: "config_basic", Label: "Client ID 与 Client Secret", OK: false,
			Message: "尚未配置 Client Secret",
		})
	default:
		checks = append(checks, adminDiscordCheckItem{
			Key: "config_basic", Label: "Client ID 与 Client Secret", OK: true,
			Message: "已配置（Secret: " + config.MaskDiscordClientSecret(da.ClientSecret) + "）",
		})
	}

	// 2. 回调地址与 HTTPS 检查
	if effRedirect == "" {
		checks = append(checks, adminDiscordCheckItem{
			Key: "redirect_url", Label: "回调地址与 HTTPS 检查", OK: false,
			Message: "无法推导回调地址，请填写 Redirect URL 或默认站点地址",
		})
	} else if u, err := url.Parse(effRedirect); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		checks = append(checks, adminDiscordCheckItem{
			Key: "redirect_url", Label: "回调地址与 HTTPS 检查", OK: false,
			Message: "回调地址格式无效: " + effRedirect,
		})
	} else {
		host := strings.ToLower(u.Hostname())
		isLocal := host == "localhost" || host == "127.0.0.1" || host == "::1"
		if u.Scheme == "https" {
			checks = append(checks, adminDiscordCheckItem{
				Key: "redirect_url", Label: "回调地址与 HTTPS 检查", OK: true,
				Message: "HTTPS 回调地址有效: " + effRedirect,
			})
		} else if isLocal {
			checks = append(checks, adminDiscordCheckItem{
				Key: "redirect_url", Label: "回调地址与 HTTPS 检查", OK: true,
				Message: "本地调试回调地址: " + effRedirect + "（上线公网请务必使用 HTTPS）",
			})
		} else {
			checks = append(checks, adminDiscordCheckItem{
				Key: "redirect_url", Label: "回调地址与 HTTPS 检查", OK: false,
				Message: "公网回调地址建议使用 HTTPS，当前为 HTTP: " + effRedirect,
			})
		}
	}

	// 3. 服务器与身份组规则检查
	guildOK := true
	guildMsg := "未限定 Discord 服务器（任意 Discord 账号登录即通过）"
	if da.GuildID != "" {
		if !config.ValidDiscordSnowflake(da.GuildID) {
			guildOK = false
			guildMsg = "服务器 ID 不是合法的 17–20 位纯数字 Snowflake"
		} else if len(da.AllowedRoleIDs) == 0 {
			guildMsg = fmt.Sprintf("已限定服务器 %s（不限身份组，在群即可通过）", da.GuildID)
		} else {
			invalidRole := ""
			for _, rid := range da.AllowedRoleIDs {
				if !config.ValidDiscordSnowflake(rid) {
					invalidRole = rid
					break
				}
			}
			if invalidRole != "" {
				guildOK = false
				guildMsg = "存在非法的身份组 ID: " + invalidRole
			} else {
				guildMsg = fmt.Sprintf("已限定服务器 %s，需匹配 %d 个身份组（模式: %s）", da.GuildID, len(da.AllowedRoleIDs), da.RoleMatchMode)
			}
		}
	} else if len(da.AllowedRoleIDs) > 0 {
		guildOK = false
		guildMsg = "已填写允许的身份组 ID，但尚未配置服务器 ID（guild_id）"
	}
	checks = append(checks, adminDiscordCheckItem{
		Key: "guild_roles", Label: "服务器与身份组规则", OK: guildOK, Message: guildMsg,
	})

	// 4. Discord API 连通性探测（GET /gateway）
	apiOK := false
	apiMsg := "Discord 验证服务未初始化"
	if adm.discordAuth != nil {
		probeCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		start := time.Now()
		status, _, via, err := adm.discordAuth.doDiscordHTTP(
			probeCtx,
			da.OutboundMode,
			http.MethodGet,
			adm.discordAuth.apiBase()+"/gateway",
			map[string]string{"Accept": "application/json"},
			nil,
		)
		elapsed := time.Since(start).Milliseconds()
		cancel()
		if err != nil {
			apiMsg = fmt.Sprintf("探测失败（出站: %s, %dms）: %v", via, elapsed, err)
		} else if status >= 200 && status < 300 {
			apiOK = true
			apiMsg = fmt.Sprintf("连通正常（HTTP %d, %dms, 出站: %s）", status, elapsed, via)
		} else {
			apiMsg = fmt.Sprintf("Discord API 返回异常状态 HTTP %d（%dms, 出站: %s）", status, elapsed, via)
		}
	}
	checks = append(checks, adminDiscordCheckItem{
		Key: "discord_api", Label: "Discord API 连通性", OK: apiOK, Message: apiMsg,
	})

	allOK := true
	for _, c := range checks {
		if !c.OK {
			allOK = false
			break
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     allOK,
		"effective_redirect_url": effRedirect,
		"checks":                 checks,
	})
}
