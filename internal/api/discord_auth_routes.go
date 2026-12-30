package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func isDiscordAuthPath(p string) bool {
	switch p {
	case "/auth/discord/login",
		"/auth/discord/callback",
		"/auth/discord/logout",
		"/auth/discord/me",
		"/auth/discord/rotate-pass":
		return true
	default:
		return false
	}
}

// checkDiscordAuthRateLimit 按真实客户端 IP 执行登录/回调入口滑动窗口限流；
// 超限时返回 HTTP 429 与 Retry-After 头，并在同一 IP 窗口内最多记录 1 次 rate_limited 审计事件。
func (s *Server) checkDiscordAuthRateLimit(w http.ResponseWriter, r *http.Request, returnTo string) bool {
	if s.discordAuth == nil {
		return true
	}
	clientIP := discordClientIP(r)
	allowed, retryAfter, shouldAudit := s.discordAuth.allowAuthRequest(clientIP)
	if allowed {
		return true
	}
	if shouldAudit {
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "rate_limited",
			Success:    false,
			ReasonCode: "rate_limited",
			Detail:     fmt.Sprintf("%s rate limit exceeded (retry_after=%ds)", r.URL.Path, retryAfter),
			IP:         clientIP,
		})
	}
	if retryAfter < 1 {
		retryAfter = 1
	}
	safeBack := sanitizeDiscordReturnTo(returnTo)
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>请求过于频繁 · Discord 登录验证</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:#111827;color:#f3f4f6;padding:24px;box-sizing:border-box}.box{max-width:440px;width:100%%;background:rgba(31,41,55,.92);border:1px solid rgba(255,255,255,.12);border-radius:16px;padding:28px;text-align:center}h1{margin:0 0 12px;font-size:20px}p{margin:0 0 20px;line-height:1.6;color:#d1d5db;font-size:14px}a{display:inline-block;padding:10px 18px;border-radius:10px;background:#5865f2;color:#fff;text-decoration:none;font-weight:600;font-size:14px}</style></head><body><div class="box"><h1>请求过于频繁</h1><p>当前 IP 请求 Discord 登录入口过于频繁，请等待约 %d 秒后再试。</p><a href="%s">返回上一页</a></div></body></html>`, retryAfter, safeBack)
	return false
}

func (s *Server) handleDiscordAuthLogin(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	returnTo := sanitizeDiscordReturnTo(r.URL.Query().Get("return_to"))
	da := ps.DiscordAuth
	if !da.Enabled {
		http.Redirect(w, r, returnTo, http.StatusFound)
		return
	}
	if !s.checkDiscordAuthRateLimit(w, r, returnTo) {
		return
	}
	if !da.IsConfigured() || s.discordAuth == nil || s.discordAuth.store == nil {
		s.redirectDiscordWithNotice(w, r, returnTo, "not_configured", discordReasonText("not_configured"))
		return
	}

	redirectURI := da.EffectiveRedirectURL(ps.DefaultServerURL, requestOriginForNotice(r))
	if redirectURI == "" {
		s.redirectDiscordWithNotice(w, r, returnTo, "not_configured", "无法推导 Discord OAuth2 回调地址，请在后台配置回调地址或默认站点 URL")
		return
	}

	stateToken, nonce, err := s.discordAuth.issueState(returnTo, redirectURI)
	if err != nil {
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", "生成登录状态失败，请重试")
		return
	}
	setDiscordCookie(w, r, discordStateCookie, stateToken, int(discordStateTTL.Seconds()))

	q := url.Values{}
	q.Set("client_id", da.ClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "identify guilds.members.read")
	q.Set("state", nonce)
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("prompt")), "none") {
		q.Set("prompt", "none")
	}

	target := s.discordAuth.authURL() + "?" + q.Encode()
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) redirectDiscordWithNotice(w http.ResponseWriter, r *http.Request, returnTo, reasonCode, reason string) {
	reasonCode = publicDiscordReasonCode(reasonCode)
	if reasonCode == "identity_not_met" {
		reason = discordReasonText(reasonCode)
	}
	if s.discordAuth != nil {
		if tok, err := s.discordAuth.issueNotice(reasonCode, reason); err == nil {
			setDiscordCookie(w, r, discordNoticeCookie, tok, int(discordNoticeTTL.Seconds()))
		}
	}
	http.Redirect(w, r, sanitizeDiscordReturnTo(returnTo), http.StatusFound)
}

func (s *Server) redirectDiscordWithUnverifiedSession(
	w http.ResponseWriter,
	r *http.Request,
	returnTo string,
	userID, username, globalName, guildNick, avatarHash, reasonCode, reason string,
) {
	reasonCode = publicDiscordReasonCode(reasonCode)
	if reasonCode == "identity_not_met" {
		guildNick = ""
		reason = discordReasonText(reasonCode)
	}
	if s.discordAuth != nil {
		now := s.discordAuth.now()
		tok, err := s.discordAuth.issueSession(discordSessionPayload{
			UserID:     userID,
			Username:   username,
			GlobalName: globalName,
			GuildNick:  guildNick,
			AvatarHash: avatarHash,
			Verified:   false,
			ReasonCode: reasonCode,
			Reason:     reason,
			IssuedAt:   now.Unix(),
			ExpiresAt:  now.Add(discordUnverifiedTTL).Unix(),
		})
		if err == nil {
			setDiscordCookie(w, r, discordSessionCookie, tok, int(discordUnverifiedTTL.Seconds()))
		}
		clearDiscordCookie(w, r, discordNoticeCookie)
	}
	http.Redirect(w, r, sanitizeDiscordReturnTo(returnTo), http.StatusFound)
}

type discordTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
}

type discordMeResp struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
	Avatar     string `json:"avatar"`
}

type discordGuildMemberResp struct {
	Nick  string   `json:"nick"`
	Roles []string `json:"roles"`
}

func (s *Server) handleDiscordAuthCallback(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	da := ps.DiscordAuth
	if da.Enabled && !s.checkDiscordAuthRateLimit(w, r, "/credentials") {
		return
	}

	// 读取并立刻清除 state Cookie，防止重放。
	var statePayload discordStatePayload
	stateValid := false
	hasStateCookie := false
	if c, err := r.Cookie(discordStateCookie); err == nil {
		if strings.TrimSpace(c.Value) != "" {
			hasStateCookie = true
			if s.discordAuth != nil {
				if parsed, ok := s.discordAuth.parseState(c.Value); ok {
					statePayload = parsed
					stateValid = true
				}
			}
		}
		clearDiscordCookie(w, r, discordStateCookie)
	}
	returnTo := "/credentials"
	if stateValid {
		returnTo = statePayload.ReturnTo
	}

	if !da.Enabled {
		http.Redirect(w, r, returnTo, http.StatusFound)
		return
	}
	if !da.IsConfigured() || s.discordAuth == nil || s.discordAuth.store == nil {
		s.redirectDiscordWithNotice(w, r, returnTo, "not_configured", discordReasonText("not_configured"))
		return
	}

	clientIP := discordClientIP(r)
	if oauthErr := strings.TrimSpace(r.URL.Query().Get("error")); oauthErr != "" {
		reasonCode := "oauth_denied"
		reason := discordReasonText("oauth_denied")
		if oauthErr != "access_denied" {
			reasonCode = "oauth_failed"
			reason = "Discord 授权失败（" + oauthErr + "），请重试"
		}
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: reasonCode,
			Detail:     "oauth error=" + oauthErr,
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, reasonCode, reason)
		return
	}

	queryState := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" || queryState == "" || !stateValid ||
		subtle.ConstantTimeCompare([]byte(queryState), []byte(statePayload.Nonce)) != 1 {
		detail := "state_mismatch"
		switch {
		case code == "" || queryState == "":
			detail = "missing_query_params"
		case !hasStateCookie:
			detail = "missing_state_cookie"
		default:
			detail = "state_mismatch"
		}
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: "invalid_state",
			Detail:     detail,
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "invalid_state", discordReasonText("invalid_state"))
		return
	}

	redirectURI := strings.TrimSpace(statePayload.RedirectURI)
	if redirectURI == "" {
		redirectURI = da.EffectiveRedirectURL(ps.DefaultServerURL, requestOriginForNotice(r))
	}

	ctx, cancel := context.WithTimeout(r.Context(), discordHTTPTimeout*2)
	defer cancel()

	// 1. 使用 authorization_code 换取 access_token
	form := url.Values{}
	form.Set("client_id", da.ClientID)
	form.Set("client_secret", da.ClientSecret)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)

	tokenStatus, tokenBody, _, err := s.discordAuth.doDiscordHTTP(
		ctx,
		da.OutboundMode,
		http.MethodPost,
		s.discordAuth.apiBase()+"/oauth2/token",
		map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Accept":       "application/json",
		},
		[]byte(form.Encode()),
	)
	if err != nil || tokenStatus != http.StatusOK {
		detail := fmt.Sprintf("token exchange HTTP %d", tokenStatus)
		if err != nil {
			detail = "token exchange failed: " + err.Error()
		}
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: "oauth_failed",
			Detail:     detail,
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
		return
	}

	var tokenResp discordTokenResp
	if err := json.Unmarshal(tokenBody, &tokenResp); err != nil || strings.TrimSpace(tokenResp.AccessToken) == "" {
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: "oauth_failed",
			Detail:     "invalid token response payload",
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
		return
	}

	authHeader := map[string]string{
		"Authorization": "Bearer " + tokenResp.AccessToken,
		"Accept":        "application/json",
	}

	// 2. 获取 Discord 用户基础信息 GET /users/@me
	meStatus, meBody, _, err := s.discordAuth.doDiscordHTTP(
		ctx,
		da.OutboundMode,
		http.MethodGet,
		s.discordAuth.apiBase()+"/users/@me",
		authHeader,
		nil,
	)
	if err != nil || meStatus != http.StatusOK {
		detail := fmt.Sprintf("users/@me HTTP %d", meStatus)
		if err != nil {
			detail = "users/@me failed: " + err.Error()
		}
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: "oauth_failed",
			Detail:     detail,
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
		return
	}

	var me discordMeResp
	if err := json.Unmarshal(meBody, &me); err != nil || strings.TrimSpace(me.ID) == "" {
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			EventType:  "login_denied",
			Success:    false,
			ReasonCode: "oauth_failed",
			Detail:     "invalid users/@me response",
			IP:         clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
		return
	}
	me.ID = strings.TrimSpace(me.ID)
	me.Username = strings.TrimSpace(me.Username)
	me.GlobalName = strings.TrimSpace(me.GlobalName)
	me.Avatar = strings.TrimSpace(me.Avatar)

	// 3. 校验规则 1：先检查是否已被拉黑
	if existing, found, err := s.discordAuth.store.GetDiscordUser(ctx, me.ID); err == nil && found && existing.Status == db.DiscordUserStatusBanned {
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: me.ID,
			Username:      me.Username,
			EventType:     "login_denied",
			Success:       false,
			ReasonCode:    "banned",
			Detail:        "banned user attempted login",
			IP:            clientIP,
		})
		s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, existing.GuildNick, me.Avatar, "banned", discordReasonText("banned"))
		return
	}

	// 4. 校验规则 2：非 banned 用户的 OAuth2 令牌立即加密备存（含后续 denied / active / 白名单分支）
	var oauthAccessEnc, oauthRefreshEnc string
	var oauthTokenExpiresAt int64
	if tokenResp.ExpiresIn > 0 {
		oauthTokenExpiresAt = s.discordAuth.now().Unix() + tokenResp.ExpiresIn
	}
	if aEnc, rEnc, encErr := s.discordAuth.encryptOAuthTokenPair(tokenResp.AccessToken, tokenResp.RefreshToken); encErr != nil {
		log.Printf("[DiscordAuth] 加密 OAuth2 令牌失败 (uid=%s): %v", me.ID, encErr)
	} else {
		oauthAccessEnc = aEnc
		oauthRefreshEnc = rEnc
	}

	// 白名单用户跳过服务器/身份组校验直接通过
	allowlisted := slices.Contains(da.AllowUserIDs, me.ID)
	var guildNick string
	var roles []string

	// 5. 校验规则 3：非白名单时校验服务器与身份组配置及成员资格（防止配置了身份组却漏填 guild_id 时 fail-open）
	if !allowlisted && da.GuildID == "" && len(da.AllowedRoleIDs) > 0 {
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: me.ID,
			Username:      me.Username,
			EventType:     "login_denied",
			Success:       false,
			ReasonCode:    "not_configured",
			Detail:        "allowed_role_ids configured without guild_id",
			IP:            clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "not_configured", discordReasonText("not_configured"))
		return
	}
	if !allowlisted && da.GuildID != "" {
		memberURL := s.discordAuth.apiBase() + "/users/@me/guilds/" + url.PathEscape(da.GuildID) + "/member"
		mStatus, mBody, _, err := s.discordAuth.doDiscordHTTP(ctx, da.OutboundMode, http.MethodGet, memberURL, authHeader, nil)
		if err != nil {
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "oauth_failed",
				Detail:        "guild member lookup failed: " + err.Error(),
				IP:            clientIP,
			})
			s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
			return
		}
		if mStatus == http.StatusNotFound {
			nowDenied := s.discordAuth.now().Unix()
			if _, upsertErr := s.discordAuth.store.UpsertDiscordUserDenied(ctx, db.DiscordUserDeniedInput{
				DiscordUserID:        me.ID,
				Username:             me.Username,
				GlobalName:           me.GlobalName,
				GuildNick:            "",
				AvatarHash:           me.Avatar,
				Roles:                nil,
				DenyReason:           "not_in_guild",
				At:                   nowDenied,
				OAuthAccessTokenEnc:  oauthAccessEnc,
				OAuthRefreshTokenEnc: oauthRefreshEnc,
				OAuthTokenExpiresAt:  oauthTokenExpiresAt,
			}); errors.Is(upsertErr, db.ErrDiscordUserBanned) {
				s.discordAuth.evictUser(me.ID)
				s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
					DiscordUserID: me.ID,
					Username:      me.Username,
					EventType:     "login_denied",
					Success:       false,
					ReasonCode:    "banned",
					Detail:        "banned user rejected during guild lookup",
					IP:            clientIP,
				})
				s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, "", me.Avatar, "banned", discordReasonText("banned"))
				return
			}
			s.discordAuth.evictUser(me.ID)
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "not_in_guild",
				Detail:        "not a member of guild " + da.GuildID,
				IP:            clientIP,
			})
			s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, "", me.Avatar, "identity_not_met", discordReasonText("identity_not_met"))
			return
		}
		if mStatus != http.StatusOK {
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "oauth_failed",
				Detail:        fmt.Sprintf("guild member HTTP %d", mStatus),
				IP:            clientIP,
			})
			s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
			return
		}
		var member discordGuildMemberResp
		if err := json.Unmarshal(mBody, &member); err != nil {
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "oauth_failed",
				Detail:        "invalid guild member json",
				IP:            clientIP,
			})
			s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", discordReasonText("oauth_failed"))
			return
		}
		guildNick = strings.TrimSpace(member.Nick)
		roles = member.Roles
		if !discordMatchRoles(roles, da.AllowedRoleIDs, da.RoleMatchMode) {
			nowDenied := s.discordAuth.now().Unix()
			if _, upsertErr := s.discordAuth.store.UpsertDiscordUserDenied(ctx, db.DiscordUserDeniedInput{
				DiscordUserID:        me.ID,
				Username:             me.Username,
				GlobalName:           me.GlobalName,
				GuildNick:            guildNick,
				AvatarHash:           me.Avatar,
				Roles:                roles,
				DenyReason:           "missing_role",
				At:                   nowDenied,
				OAuthAccessTokenEnc:  oauthAccessEnc,
				OAuthRefreshTokenEnc: oauthRefreshEnc,
				OAuthTokenExpiresAt:  oauthTokenExpiresAt,
			}); errors.Is(upsertErr, db.ErrDiscordUserBanned) {
				s.discordAuth.evictUser(me.ID)
				s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
					DiscordUserID: me.ID,
					Username:      me.Username,
					EventType:     "login_denied",
					Success:       false,
					ReasonCode:    "banned",
					Detail:        "banned user rejected during role check",
					IP:            clientIP,
				})
				s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, guildNick, me.Avatar, "banned", discordReasonText("banned"))
				return
			}
			s.discordAuth.evictUser(me.ID)
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "missing_role",
				Detail:        fmt.Sprintf("role match (%s) failed", da.RoleMatchMode),
				IP:            clientIP,
			})
			s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, "", me.Avatar, "identity_not_met", discordReasonText("identity_not_met"))
			return
		}
	}

	// 6. 校验通过：落库并签发浏览器会话 Cookie
	nowUnix := s.discordAuth.now().Unix()
	var expiresAt int64
	if da.PassTTLDays > 0 {
		expiresAt = nowUnix + int64(da.PassTTLDays)*86400
	}
	saved, err := s.discordAuth.store.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID:        me.ID,
		Username:             me.Username,
		GlobalName:           me.GlobalName,
		GuildNick:            guildNick,
		AvatarHash:           me.Avatar,
		Roles:                roles,
		VerifiedAt:           nowUnix,
		ExpiresAt:            expiresAt,
		OAuthAccessTokenEnc:  oauthAccessEnc,
		OAuthRefreshTokenEnc: oauthRefreshEnc,
		OAuthTokenExpiresAt:  oauthTokenExpiresAt,
	})
	if err != nil {
		if errors.Is(err, db.ErrDiscordUserBanned) {
			s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
				DiscordUserID: me.ID,
				Username:      me.Username,
				EventType:     "login_denied",
				Success:       false,
				ReasonCode:    "banned",
				Detail:        "banned user rejected during upsert",
				IP:            clientIP,
			})
			s.redirectDiscordWithUnverifiedSession(w, r, returnTo, me.ID, me.Username, me.GlobalName, guildNick, me.Avatar, "banned", discordReasonText("banned"))
			return
		}
		s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
			DiscordUserID: me.ID,
			Username:      me.Username,
			EventType:     "login_denied",
			Success:       false,
			ReasonCode:    "oauth_failed",
			Detail:        "save discord user failed",
			IP:            clientIP,
		})
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", "保存验证信息失败，请稍后重试")
		return
	}

	s.discordAuth.evictUser(saved.DiscordUserID)

	detail := "verified"
	if allowlisted {
		detail = "allowlist bypass"
	} else if da.GuildID != "" {
		detail = "guild verified"
	}
	s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
		DiscordUserID: saved.DiscordUserID,
		Username:      saved.Username,
		EventType:     "login",
		Success:       true,
		ReasonCode:    "",
		Detail:        detail,
		IP:            clientIP,
	})

	sessionMaxAge := da.SessionTTLDays * 86400
	if sessionMaxAge < 86400 {
		sessionMaxAge = 86400
	}
	sessTok, err := s.discordAuth.issueSession(discordSessionPayload{
		UserID:       saved.DiscordUserID,
		TokenVersion: saved.TokenVersion,
		PassEpoch:    da.PassEpoch,
		Username:     saved.Username,
		GlobalName:   saved.GlobalName,
		GuildNick:    saved.GuildNick,
		AvatarHash:   saved.AvatarHash,
		Verified:     true,
		IssuedAt:     nowUnix,
		ExpiresAt:    nowUnix + int64(sessionMaxAge),
	})
	if err != nil {
		s.redirectDiscordWithNotice(w, r, returnTo, "oauth_failed", "签发会话失败，请重试")
		return
	}
	setDiscordCookie(w, r, discordSessionCookie, sessTok, sessionMaxAge)
	clearDiscordCookie(w, r, discordNoticeCookie)
	http.Redirect(w, r, returnTo, http.StatusFound)
}

func (s *Server) handleDiscordAuthLogout(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !checkAdminSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, adminErr("拒绝跨站写请求"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	clearDiscordCookie(w, r, discordSessionCookie)
	clearDiscordCookie(w, r, discordStateCookie)
	clearDiscordCookie(w, r, discordNoticeCookie)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDiscordAuthMe(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		return
	}

	returnTo := sanitizeDiscordReturnTo(r.URL.Query().Get("return_to"))
	includePass := returnTo != "/status"
	state := s.discordAuth.resolveBrowserState(w, r, ps, returnTo, includePass, returnTo == "/status", false)
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleDiscordAuthRotatePass(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !checkAdminSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, adminErr("拒绝跨站写请求"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	da := ps.DiscordAuth
	if !da.Enabled {
		writeJSON(w, http.StatusBadRequest, adminErr("当前未开启 Discord 身份验证"))
		return
	}
	if s.discordAuth == nil || s.discordAuth.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, adminErr("身份存储暂不可用"))
		return
	}

	state := s.discordAuth.resolveBrowserState(nil, r, ps, "/credentials", false, false, false)
	if !state.Verified || state.User == nil {
		code := http.StatusUnauthorized
		if state.ReasonCode == "banned" {
			code = http.StatusForbidden
		}
		msg := state.Reason
		if msg == "" {
			msg = discordReasonText("not_logged_in")
		}
		writeJSON(w, code, map[string]any{
			"error": map[string]any{
				"message":     msg,
				"code":        "discord_auth_required",
				"reason_code": state.ReasonCode,
			},
		})
		return
	}

	nextVer, err := s.discordAuth.store.RotateDiscordUserTokenVersion(r.Context(), state.User.ID, false)
	if err != nil {
		if errors.Is(err, db.ErrDiscordUserBanned) {
			s.discordAuth.evictUser(state.User.ID)
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{
					"message":     discordReasonText("banned"),
					"code":        "discord_auth_required",
					"reason_code": "banned",
				},
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("重置通行证失败，请稍后重试"))
		return
	}

	// 立刻驱逐该用户内存缓存并中止旧代理密码正在进行的在途请求，实现真正的一键清场。
	s.discordAuth.evictUser(state.User.ID)
	stopped := 0
	if s.admin != nil {
		stopped = s.admin.stopDiscordUserInflight(state.User.ID)
	} else {
		stopped = s.discordAuth.cancelInflightContexts(state.User.ID)
	}

	user, found, err := s.discordAuth.store.GetDiscordUser(r.Context(), state.User.ID)
	if err != nil || !found {
		writeJSON(w, http.StatusInternalServerError, adminErr("读取更新后的用户状态失败"))
		return
	}

	nowUnix := s.discordAuth.now().Unix()
	pass, err := s.discordAuth.issuePass(user.DiscordUserID, nextVer, da.PassEpoch, nowUnix, user.ExpiresAt)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("签发新通行证失败"))
		return
	}

	sessionMaxAge := da.SessionTTLDays * 86400
	if sessionMaxAge < 86400 {
		sessionMaxAge = 86400
	}
	if sessTok, err := s.discordAuth.issueSession(discordSessionPayload{
		UserID:       user.DiscordUserID,
		TokenVersion: nextVer,
		PassEpoch:    da.PassEpoch,
		Username:     user.Username,
		GlobalName:   user.GlobalName,
		GuildNick:    user.GuildNick,
		AvatarHash:   user.AvatarHash,
		Verified:     true,
		IssuedAt:     nowUnix,
		ExpiresAt:    nowUnix + int64(sessionMaxAge),
	}); err == nil {
		setDiscordCookie(w, r, discordSessionCookie, sessTok, sessionMaxAge)
	}

	s.discordAuth.recordEvent(r.Context(), db.DiscordAuthEvent{
		DiscordUserID: user.DiscordUserID,
		Username:      user.Username,
		EventType:     "rotate_pass",
		Success:       true,
		Detail:        fmt.Sprintf("user rotated token_version -> %d, stopped_inflight=%d", nextVer, stopped),
		IP:            discordClientIP(r),
	})

	passIssuedAt := user.PassIssuedAt
	if passIssuedAt <= 0 {
		passIssuedAt = nowUnix
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"pass":           pass,
		"token_version":  nextVer,
		"pass_issued_at": passIssuedAt,
		"expires_at":     user.ExpiresAt,
	})
}
