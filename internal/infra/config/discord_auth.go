package config

import (
	"slices"
	"strings"
)

const (
	DiscordRoleMatchAny = "any"
	DiscordRoleMatchAll = "all"

	DiscordOutboundDirect = "direct"
	DiscordOutboundProxy  = "proxy"

	DefaultDiscordPassTTLDays    = 30
	MaxDiscordPassTTLDays        = 3650
	DefaultDiscordSessionTTLDays = 7
	MinDiscordSessionTTLDays     = 1
	MaxDiscordSessionTTLDays     = 365
	DefaultDiscordPassEpoch      = 1
)

// DiscordAuthSettings 配置可选的 Discord 社区身份验证持久化项。
type DiscordAuthSettings struct {
	Enabled                  *bool    `json:"enabled,omitempty"`
	ClientID                 string   `json:"client_id,omitempty"`
	ClientSecret             string   `json:"client_secret,omitempty"`
	RedirectURL              string   `json:"redirect_url,omitempty"`
	GuildID                  string   `json:"guild_id,omitempty"`
	AllowedRoleIDs           []string `json:"allowed_role_ids,omitempty"`
	RoleMatchMode            string   `json:"role_match_mode,omitempty"`
	RequireOnStatusPage           *bool    `json:"require_on_status_page,omitempty"`
	RequireOnNicknameBinding      *bool    `json:"require_on_nickname_binding,omitempty"`
	ShowHeaderWhenUnauthenticated *bool    `json:"show_header_when_unauthenticated,omitempty"`
	PassTTLDays              *int     `json:"pass_ttl_days,omitempty"`
	SessionTTLDays           *int     `json:"session_ttl_days,omitempty"`
	AllowUserIDs             []string `json:"allow_user_ids,omitempty"`
	OutboundMode             string   `json:"outbound_mode,omitempty"`
	MaxConcurrentPerUser     *int     `json:"max_concurrent_per_user,omitempty"`
	MaxProjectsPerUser       *int     `json:"max_projects_per_user,omitempty"`
	CustomNotice             string   `json:"custom_notice,omitempty"`
	PassEpoch                int      `json:"pass_epoch,omitempty"`
}

// EffectiveDiscordAuth 是归一化后的 Discord 身份验证运行配置快照。
// ClientSecret 标记 json:"-" 以防意外序列化泄露给前端或日志。
type EffectiveDiscordAuth struct {
	Enabled                  bool     `json:"enabled"`
	ClientID                 string   `json:"client_id"`
	ClientSecret             string   `json:"-"`
	ClientSecretConfigured   bool     `json:"client_secret_configured"`
	RedirectURL              string   `json:"redirect_url"`
	GuildID                  string   `json:"guild_id"`
	AllowedRoleIDs           []string `json:"allowed_role_ids"`
	RoleMatchMode            string   `json:"role_match_mode"`
	RequireOnStatusPage           bool     `json:"require_on_status_page"`
	RequireOnNicknameBinding      bool     `json:"require_on_nickname_binding"`
	ShowHeaderWhenUnauthenticated bool     `json:"show_header_when_unauthenticated"`
	PassTTLDays              int      `json:"pass_ttl_days"`
	SessionTTLDays           int      `json:"session_ttl_days"`
	AllowUserIDs             []string `json:"allow_user_ids"`
	OutboundMode             string   `json:"outbound_mode"`
	MaxConcurrentPerUser     int      `json:"max_concurrent_per_user"`
	MaxProjectsPerUser       int      `json:"max_projects_per_user"`
	CustomNotice             string   `json:"custom_notice"`
	PassEpoch                int      `json:"pass_epoch"`
}

// DefaultDiscordAuthSettings 返回默认关闭的 Discord 身份验证配置。
func DefaultDiscordAuthSettings() DiscordAuthSettings {
	return DiscordAuthSettings{
		Enabled:                  BoolPtr(false),
		AllowedRoleIDs:           []string{},
		RoleMatchMode:            DiscordRoleMatchAny,
		RequireOnStatusPage:           BoolPtr(false),
		RequireOnNicknameBinding:      BoolPtr(true),
		ShowHeaderWhenUnauthenticated: BoolPtr(true),
		PassTTLDays:              IntPtr(DefaultDiscordPassTTLDays),
		SessionTTLDays:           IntPtr(DefaultDiscordSessionTTLDays),
		AllowUserIDs:             []string{},
		OutboundMode:             DiscordOutboundDirect,
		MaxConcurrentPerUser:     IntPtr(0),
		MaxProjectsPerUser:       IntPtr(0),
		PassEpoch:                DefaultDiscordPassEpoch,
	}
}

// CloneDiscordAuthSettings 深拷贝 DiscordAuthSettings，避免修改请求误改原配置指针与切片。
func CloneDiscordAuthSettings(src DiscordAuthSettings) DiscordAuthSettings {
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	cloneInt := func(p *int) *int {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return DiscordAuthSettings{
		Enabled:                  cloneBool(src.Enabled),
		ClientID:                 src.ClientID,
		ClientSecret:             src.ClientSecret,
		RedirectURL:              src.RedirectURL,
		GuildID:                  src.GuildID,
		AllowedRoleIDs:           slices.Clone(src.AllowedRoleIDs),
		RoleMatchMode:            src.RoleMatchMode,
		RequireOnStatusPage:           cloneBool(src.RequireOnStatusPage),
		RequireOnNicknameBinding:      cloneBool(src.RequireOnNicknameBinding),
		ShowHeaderWhenUnauthenticated: cloneBool(src.ShowHeaderWhenUnauthenticated),
		PassTTLDays:              cloneInt(src.PassTTLDays),
		SessionTTLDays:           cloneInt(src.SessionTTLDays),
		AllowUserIDs:             slices.Clone(src.AllowUserIDs),
		OutboundMode:             src.OutboundMode,
		MaxConcurrentPerUser:     cloneInt(src.MaxConcurrentPerUser),
		MaxProjectsPerUser:       cloneInt(src.MaxProjectsPerUser),
		CustomNotice:             src.CustomNotice,
		PassEpoch:                src.PassEpoch,
	}
}

// ValidDiscordSnowflake 校验字符串是否为 17–20 位纯 ASCII 数字的 Discord Snowflake ID。
func ValidDiscordSnowflake(s string) bool {
	if len(s) < 17 || len(s) > 20 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// NormalizeDiscordIDList 对 ID 列表做两端去空白、去空与保序去重，始终返回非 nil 切片。
// 注意：此处不静默丢弃格式异常的非空项，避免 AllowedRoleIDs 意外变空导致 fail-open；
// Snowflake 格式合法性由 ValidDiscordSnowflake 在保存/自检阶段显式校验。
func NormalizeDiscordIDList(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// ValidDiscordRoleMatchMode 判断身份组匹配模式是否合法（any / all）。
func ValidDiscordRoleMatchMode(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case DiscordRoleMatchAny, DiscordRoleMatchAll:
		return true
	default:
		return false
	}
}

// NormalizeDiscordRoleMatchMode 归一化身份组匹配模式，默认返回 "any"。
func NormalizeDiscordRoleMatchMode(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), DiscordRoleMatchAll) {
		return DiscordRoleMatchAll
	}
	return DiscordRoleMatchAny
}

// ValidDiscordOutboundMode 判断 Discord API 出站模式是否合法（direct / proxy）。
func ValidDiscordOutboundMode(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case DiscordOutboundDirect, DiscordOutboundProxy:
		return true
	default:
		return false
	}
}

// NormalizeDiscordOutboundMode 归一化 Discord API 出站模式，默认返回 "direct"。
func NormalizeDiscordOutboundMode(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), DiscordOutboundProxy) {
		return DiscordOutboundProxy
	}
	return DiscordOutboundDirect
}

// MaskDiscordClientSecret 生成用于管理界面展示的 Client Secret 掩码。
func MaskDiscordClientSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= 8 {
		return "****"
	}
	return string(runes[:4]) + "****" + string(runes[len(runes)-4:])
}

func clampDiscordInt(p *int, def, lo, hi int) int {
	if p == nil {
		return def
	}
	v := *p
	if v < lo {
		return lo
	}
	if hi > 0 && v > hi {
		return hi
	}
	return v
}

// ResolveDiscordAuth 将持久化的 DiscordAuthSettings 归一化为运行快照。
// 当 publicServiceEnabled 为 false 时，返回的 Enabled 强制为 false（与其它公共服务子开关一致）。
func ResolveDiscordAuth(src DiscordAuthSettings, publicServiceEnabled bool) EffectiveDiscordAuth {
	clientSecret := strings.TrimSpace(src.ClientSecret)
	passEpoch := src.PassEpoch
	if passEpoch < DefaultDiscordPassEpoch {
		passEpoch = DefaultDiscordPassEpoch
	}
	return EffectiveDiscordAuth{
		Enabled:                  publicServiceEnabled && boolOr(src.Enabled, false),
		ClientID:                 strings.TrimSpace(src.ClientID),
		ClientSecret:             clientSecret,
		ClientSecretConfigured:   clientSecret != "",
		RedirectURL:              strings.TrimSpace(src.RedirectURL),
		GuildID:                  strings.TrimSpace(src.GuildID),
		AllowedRoleIDs:           NormalizeDiscordIDList(src.AllowedRoleIDs),
		RoleMatchMode:            NormalizeDiscordRoleMatchMode(src.RoleMatchMode),
		RequireOnStatusPage:           boolOr(src.RequireOnStatusPage, false),
		RequireOnNicknameBinding:      boolOr(src.RequireOnNicknameBinding, true),
		ShowHeaderWhenUnauthenticated: boolOr(src.ShowHeaderWhenUnauthenticated, true),
		PassTTLDays:              clampDiscordInt(src.PassTTLDays, DefaultDiscordPassTTLDays, 0, MaxDiscordPassTTLDays),
		SessionTTLDays:           clampDiscordInt(src.SessionTTLDays, DefaultDiscordSessionTTLDays, MinDiscordSessionTTLDays, MaxDiscordSessionTTLDays),
		AllowUserIDs:             NormalizeDiscordIDList(src.AllowUserIDs),
		OutboundMode:             NormalizeDiscordOutboundMode(src.OutboundMode),
		MaxConcurrentPerUser:     clampDiscordInt(src.MaxConcurrentPerUser, 0, 0, 0),
		MaxProjectsPerUser:       clampDiscordInt(src.MaxProjectsPerUser, 0, 0, 0),
		CustomNotice:             strings.TrimSpace(src.CustomNotice),
		PassEpoch:                passEpoch,
	}
}

// IsConfigured 返回 Discord OAuth2 必填凭据（ClientID 与 ClientSecret）是否均已配置。
func (d EffectiveDiscordAuth) IsConfigured() bool {
	return d.ClientID != "" && d.ClientSecretConfigured
}

// EffectiveRedirectURL 按优先级推导生效的 OAuth2 回调地址：
// 显式 RedirectURL -> defaultServerURL + "/auth/discord/callback" -> requestOrigin + "/auth/discord/callback"。
func (d EffectiveDiscordAuth) EffectiveRedirectURL(defaultServerURL, requestOrigin string) string {
	if u := strings.TrimSpace(d.RedirectURL); u != "" {
		return u
	}
	if base := strings.TrimRight(strings.TrimSpace(defaultServerURL), "/"); base != "" {
		return base + "/auth/discord/callback"
	}
	if origin := strings.TrimRight(strings.TrimSpace(requestOrigin), "/"); origin != "" {
		return origin + "/auth/discord/callback"
	}
	return ""
}
