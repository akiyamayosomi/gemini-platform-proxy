package config

import "strings"

func BoolPtr(v bool) *bool { return &v }

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// PublicServiceSettings 配置公开共享服务及其各页面、网关入口的开关。
type PublicServiceSettings struct {
	Enabled                *bool  `json:"enabled,omitempty"`
	Mode                   string `json:"mode,omitempty"`
	ProjectRotation        string `json:"project_rotation,omitempty"`
	ExpressGatewayEnabled  *bool  `json:"express_gateway_enabled,omitempty"`
	StatusPageEnabled      *bool  `json:"status_page_enabled,omitempty"`
	PersonalStatsEnabled   *bool  `json:"personal_stats_enabled,omitempty"`
	CredentialsPageEnabled *bool  `json:"credentials_page_enabled,omitempty"`
	NicknameBindingEnabled           *bool               `json:"nickname_binding_enabled,omitempty"`
	RootRedirectToStatus             *bool               `json:"root_redirect_to_status,omitempty"`
	StatusSuccessRateIncludeCanceled *bool               `json:"status_success_rate_include_canceled,omitempty"`
	DefaultServerURL                 string              `json:"default_server_url,omitempty"`
	PrivateKey                       string              `json:"private_key,omitempty"`
	DiscordAuth                      DiscordAuthSettings `json:"discord_auth,omitempty"`
}

// EffectivePublicService 是归一化后的公开服务运行配置快照。
type EffectivePublicService struct {
	Enabled                          bool                 `json:"enabled"`
	Mode                             string               `json:"mode"`
	ProjectRotation                  string               `json:"project_rotation"`
	ExpressGatewayEnabled            bool                 `json:"express_gateway_enabled"`
	StatusPageEnabled                bool                 `json:"status_page_enabled"`
	PersonalStatsEnabled             bool                 `json:"personal_stats_enabled"`
	CredentialsPageEnabled           bool                 `json:"credentials_page_enabled"`
	NicknameBindingEnabled           bool                 `json:"nickname_binding_enabled"`
	RootRedirectToStatus             bool                 `json:"root_redirect_to_status"`
	StatusSuccessRateIncludeCanceled bool                 `json:"status_success_rate_include_canceled"`
	DefaultServerURL                 string               `json:"default_server_url"`
	PrivateKey                       string               `json:"-"`
	PublicKey                        string               `json:"public_key"`
	DiscordAuth                      EffectiveDiscordAuth `json:"discord_auth"`
}

func ValidPublicServiceMode(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "proxy", "direct":
		return true
	default:
		return false
	}
}

func NormalizePublicServiceMode(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), "direct") {
		return "direct"
	}
	return "proxy"
}

func DefaultPublicServiceSettings() PublicServiceSettings {
	privKey, _, err := GeneratePublicServiceKeyPair()
	if err != nil {
		privKey, _ = fallbackPublicKeyPair()
	}
	return PublicServiceSettings{
		Enabled:                BoolPtr(false),
		Mode:                   "direct",
		ProjectRotation:        ProjectRotationSequential,
		ExpressGatewayEnabled:  BoolPtr(true),
		StatusPageEnabled:      BoolPtr(true),
		PersonalStatsEnabled:   BoolPtr(true),
		CredentialsPageEnabled: BoolPtr(true),
		NicknameBindingEnabled:           BoolPtr(true),
		RootRedirectToStatus:             BoolPtr(true),
		StatusSuccessRateIncludeCanceled: BoolPtr(true),
		PrivateKey:                       privKey,
		// DiscordAuth 保留零值以保持与 config.example.json 兼容；
		// 运行时由 ResolveDiscordAuth 归一化为默认关闭及各项安全默认值。
	}
}

func resolvePublicService(c *AppConfig) EffectivePublicService {
	ps := c.PublicService
	// 公共服务默认关闭，仅当显式配置 Enabled=true 时开启。
	enabled := boolOr(ps.Enabled, false)
	mode := NormalizePublicServiceMode(ps.Mode)
	projectRotation := NormalizeProjectRotation(ps.ProjectRotation)
	serverURL := strings.TrimSpace(ps.DefaultServerURL)
	privKey := strings.TrimSpace(ps.PrivateKey)
	pubKey, err := DerivePublicServicePublicKey(privKey)
	if err != nil {
		privKey, pubKey = fallbackPublicKeyPair()
	}
	includeCanceled := boolOr(ps.StatusSuccessRateIncludeCanceled, true)
	if !enabled {
		return EffectivePublicService{
			Enabled:                          false,
			Mode:                             mode,
			ProjectRotation:                  projectRotation,
			StatusSuccessRateIncludeCanceled: includeCanceled,
			DefaultServerURL:                 serverURL,
			PrivateKey:                       privKey,
			PublicKey:                        pubKey,
			DiscordAuth:                      ResolveDiscordAuth(ps.DiscordAuth, false),
		}
	}
	statusOn := boolOr(ps.StatusPageEnabled, true)
	credOn := boolOr(ps.CredentialsPageEnabled, true)
	return EffectivePublicService{
		Enabled:                          true,
		Mode:                             mode,
		ProjectRotation:                  projectRotation,
		ExpressGatewayEnabled:            boolOr(ps.ExpressGatewayEnabled, true),
		StatusPageEnabled:                statusOn,
		PersonalStatsEnabled:             statusOn && boolOr(ps.PersonalStatsEnabled, true),
		CredentialsPageEnabled:           credOn,
		NicknameBindingEnabled:           credOn && boolOr(ps.NicknameBindingEnabled, true),
		RootRedirectToStatus:             statusOn && boolOr(ps.RootRedirectToStatus, true),
		StatusSuccessRateIncludeCanceled: includeCanceled,
		DefaultServerURL:                 serverURL,
		PrivateKey:                       privKey,
		PublicKey:                        pubKey,
		DiscordAuth:                      ResolveDiscordAuth(ps.DiscordAuth, true),
	}
}

func resolvePersonalGatewayEnabled(c *AppConfig) bool {
	return boolOr(c.PersonalGatewayEnabled, true)
}

func resolvePersonalSendPriorityHeaders(c *AppConfig) bool {
	return boolOr(c.PersonalSendPriorityHeaders, false)
}

func (a configAccessor) PublicService() EffectivePublicService {
	return resolvePublicService(a.load())
}
func (a configAccessor) PersonalGatewayEnabled() bool {
	return resolvePersonalGatewayEnabled(a.load())
}
func (a configAccessor) PersonalSendPriorityHeaders() bool {
	return resolvePersonalSendPriorityHeaders(a.load())
}
func (a configAccessor) PersonalProjectRotation() string {
	return NormalizeProjectRotation(a.load().PersonalProjectRotation)
}

// PublicServiceOf 从任意 ConfigProvider 安全读取公开服务生效配置。
func PublicServiceOf(c ConfigProvider) EffectivePublicService {
	if c == nil {
		privKey, pubKey := fallbackPublicKeyPair()
		return EffectivePublicService{
			Mode:                             "proxy",
			ProjectRotation:                  DefaultProjectRotation,
			StatusSuccessRateIncludeCanceled: true,
			PrivateKey:                       privKey,
			PublicKey:                        pubKey,
			DiscordAuth:                      ResolveDiscordAuth(DefaultDiscordAuthSettings(), false),
		}
	}
	return c.PublicService()
}
