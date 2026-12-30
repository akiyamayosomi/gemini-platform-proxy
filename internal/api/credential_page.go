package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

// applyDiscordGateHeaderSSR 在未登录门禁且关闭「未登录显示顶部栏」时，
// 通过 SSR 直接隐藏顶部导航栏并为 <main> 注入垂直居中类名，避免页面首屏闪烁（FOUC）。
func applyDiscordGateHeaderSSR(data []byte, showHeader bool) []byte {
	if showHeader {
		return data
	}
	data = bytes.Replace(data, []byte(`<header class="public-header glass"`), []byte(`<header class="public-header glass" hidden`), 1)
	if bytes.Contains(data, []byte(`<main>`)) {
		data = bytes.Replace(data, []byte(`<main>`), []byte(`<main class="discord-gate-centered">`), 1)
	} else {
		data = bytes.Replace(data, []byte(`<main `), []byte(`<main class="discord-gate-centered" `), 1)
	}
	return data
}

// buildCredentialsRedirectToStatusURL 构造未登录访问 /credentials 时重定向到 /status 的站内目标地址，
// 固定 return_to=/credentials，并安全透传原请求中的错误提示相关 query 参数。
func buildCredentialsRedirectToStatusURL(r *http.Request) string {
	q := url.Values{}
	q.Set("return_to", "/credentials")
	if r != nil && r.URL != nil {
		origQ := r.URL.Query()
		for _, key := range []string{"discord_error", "discord_reason", "error", "error_description", "reason", "reason_code"} {
			if val := strings.TrimSpace(origQ.Get(key)); val != "" {
				q.Set(key, val)
			}
		}
	}
	return "/status?" + q.Encode()
}

func isCredentialPage(path string) bool {
	return path == "/credentials" || path == "/credentials.js" || path == "/credentials.css" || path == "/credentials-theme.js"
}
func (s *Server) serveCredentialPage(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if r.URL.Path == "/credentials" && r.Method == http.MethodPost {
		if !ps.NicknameBindingEnabled {
			writeJSON(w, http.StatusNotFound, adminErr("not found"))
			return
		}
		s.bindProjectNickname(w, r)
		return
	}
	if !ps.CredentialsPageEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if asset, ok := publicAssetsFor(s.mw.cfg)[r.URL.Path]; ok {
		servePublicAsset(w, r, asset)
		return
	}
	// 当状态页已启用且状态页同样开启 Discord 验证时，先不消费一次性错误闪存 Cookie，
	// 以便未登录触发 302 重定向到 /status 后由状态页门禁卡片完整呈现错误提示。
	shouldRedirectToStatus := ps.DiscordAuth.Enabled && ps.StatusPageEnabled && ps.DiscordAuth.RequireOnStatusPage
	var authState discordAuthPageState
	if s.discordAuth != nil {
		authState = s.discordAuth.resolveBrowserState(w, r, ps, "/credentials", true, false, !shouldRedirectToStatus)
	} else {
		authState = discordAuthPageState{
			Enabled:                       ps.DiscordAuth.Enabled,
			CustomNotice:                  ps.DiscordAuth.CustomNotice,
			LoginURL:                      "/auth/discord/login?return_to=%2Fcredentials",
			RequireOnNicknameBinding:      ps.DiscordAuth.RequireOnNicknameBinding,
			ShowHeaderWhenUnauthenticated: ps.DiscordAuth.ShowHeaderWhenUnauthenticated,
			Timezone:                      tz.Name(),
			TimezoneLabel:                 tz.OffsetLabel(tz.Now()),
		}
	}
	if authState.Timezone == "" {
		authState.Timezone = tz.Name()
	}
	if authState.TimezoneLabel == "" {
		authState.TimezoneLabel = tz.OffsetLabel(tz.Now())
	}
	if ps.DiscordAuth.Enabled && !authState.Verified && shouldRedirectToStatus {
		http.Redirect(w, r, buildCredentialsRedirectToStatusURL(r), http.StatusFound)
		return
	}

	data, err := readPublicPageAsset(s.mw.cfg, "credential-builder.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	appearance := publicAppearance(s.mw.cfg)
	appearance["timezone"] = tz.Name()
	appearance["timezone_label"] = tz.OffsetLabel(tz.Now())
	appearance["status_page_enabled"] = ps.StatusPageEnabled
	appearance["nickname_binding_enabled"] = ps.NicknameBindingEnabled
	appearance["default_server_url"] = ps.DefaultServerURL
	appearance["discord_auth"] = authState
	if ps.DiscordAuth.Enabled && !authState.Verified {
		appearance["public_key"] = ""
	} else {
		appearance["public_key"] = ps.PublicKey
	}
	data = renderPublicPageHTML(data, s.mw.cfg)
	if !ps.StatusPageEnabled {
		data = bytes.Replace(data, []byte(`<a id="navStatusLink"`), []byte(`<a id="navStatusLink" hidden`), 1)
	}
	if ps.DiscordAuth.Enabled && !authState.Verified {
		data = bytes.Replace(data, []byte(`<form id="builder"`), []byte(`<form id="builder" hidden`), 1)
		data = applyDiscordGateHeaderSSR(data, authState.ShowHeaderWhenUnauthenticated)
	}
	encoded, _ := json.Marshal(appearance)
	data = bytes.ReplaceAll(data, []byte("{{PUBLIC_APPEARANCE}}"), encoded)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
}
