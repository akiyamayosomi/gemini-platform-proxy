package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscordAuth_ValidationAndNormalizationHelpers(t *testing.T) {
	validSnowflakes := []string{
		"12345678901234567",    // 17 digits
		"123456789012345678",   // 18 digits
		"1234567890123456789",  // 19 digits
		"12345678901234567890", // 20 digits
	}
	for _, s := range validSnowflakes {
		if !ValidDiscordSnowflake(s) {
			t.Fatalf("ValidDiscordSnowflake(%q) = false, want true", s)
		}
	}

	invalidSnowflakes := []string{
		"",
		"1234567890123456",      // 16 digits
		"123456789012345678901", // 21 digits
		" 123456789012345678 ",  // whitespace
		"12345678901234567a",    // non-digit
		"-12345678901234567",    // sign
		"１２３４５６７８９０１２３４５６７", // full-width digits
	}
	for _, s := range invalidSnowflakes {
		if ValidDiscordSnowflake(s) {
			t.Fatalf("ValidDiscordSnowflake(%q) = true, want false", s)
		}
	}

	// NormalizeDiscordIDList: trim, drop empties, preserve order, deduplicate, non-nil slice.
	if got := NormalizeDiscordIDList(nil); got == nil || len(got) != 0 {
		t.Fatalf("NormalizeDiscordIDList(nil) = %#v, want non-nil empty slice", got)
	}
	gotIDs := NormalizeDiscordIDList([]string{"  ", " 111 ", "222", "111", "", "333\t"})
	wantIDs := []string{"111", "222", "333"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("NormalizeDiscordIDList = %v, want %v", gotIDs, wantIDs)
	}

	// RoleMatchMode
	if !ValidDiscordRoleMatchMode("any") || !ValidDiscordRoleMatchMode(" ALL ") || ValidDiscordRoleMatchMode("none") {
		t.Fatal("ValidDiscordRoleMatchMode unexpected result")
	}
	if NormalizeDiscordRoleMatchMode("") != DiscordRoleMatchAny ||
		NormalizeDiscordRoleMatchMode(" ALL ") != DiscordRoleMatchAll ||
		NormalizeDiscordRoleMatchMode("weird") != DiscordRoleMatchAny {
		t.Fatal("NormalizeDiscordRoleMatchMode unexpected result")
	}

	// OutboundMode
	if !ValidDiscordOutboundMode("direct") || !ValidDiscordOutboundMode(" PROXY ") || ValidDiscordOutboundMode("tor") {
		t.Fatal("ValidDiscordOutboundMode unexpected result")
	}
	if NormalizeDiscordOutboundMode("") != DiscordOutboundDirect ||
		NormalizeDiscordOutboundMode(" Proxy ") != DiscordOutboundProxy ||
		NormalizeDiscordOutboundMode("weird") != DiscordOutboundDirect {
		t.Fatal("NormalizeDiscordOutboundMode unexpected result")
	}

	// MaskDiscordClientSecret
	if got := MaskDiscordClientSecret("   "); got != "" {
		t.Fatalf("MaskDiscordClientSecret empty = %q, want empty", got)
	}
	if got := MaskDiscordClientSecret("short"); got != "****" {
		t.Fatalf("MaskDiscordClientSecret short = %q, want ****", got)
	}
	if got := MaskDiscordClientSecret("12345678"); got != "****" {
		t.Fatalf("MaskDiscordClientSecret 8-char = %q, want ****", got)
	}
	if got := MaskDiscordClientSecret("  abcd1234567890wxyz  "); got != "abcd****wxyz" {
		t.Fatalf("MaskDiscordClientSecret long = %q, want abcd****wxyz", got)
	}
}

func TestDiscordAuth_ResolveDefaultsClampingAndNoSecretLeak(t *testing.T) {
	// 1. 零值结构归一化到安全默认值。
	effZero := ResolveDiscordAuth(DiscordAuthSettings{}, true)
	if effZero.Enabled {
		t.Fatal("zero DiscordAuthSettings should default Enabled=false")
	}
	if effZero.ClientSecretConfigured || effZero.IsConfigured() {
		t.Fatalf("zero DiscordAuthSettings should not be configured: %+v", effZero)
	}
	if effZero.RoleMatchMode != DiscordRoleMatchAny || effZero.OutboundMode != DiscordOutboundDirect {
		t.Fatalf("unexpected default modes: %+v", effZero)
	}
	if effZero.RequireOnStatusPage || !effZero.RequireOnNicknameBinding || !effZero.ShowHeaderWhenUnauthenticated {
		t.Fatalf("unexpected default page/nickname/header toggles: %+v", effZero)
	}
	if effZero.PassTTLDays != DefaultDiscordPassTTLDays || effZero.SessionTTLDays != DefaultDiscordSessionTTLDays || effZero.PassEpoch != DefaultDiscordPassEpoch {
		t.Fatalf("unexpected default TTL/epoch: %+v", effZero)
	}
	if effZero.MaxConcurrentPerUser != 0 || effZero.MaxProjectsPerUser != 0 {
		t.Fatalf("unexpected default limits: %+v", effZero)
	}
	if effZero.AllowedRoleIDs == nil || effZero.AllowUserIDs == nil {
		t.Fatalf("ID lists must be non-nil empty slices: %+v", effZero)
	}

	// 2. 边界夹紧与 0=永久语义。
	effCustom := ResolveDiscordAuth(DiscordAuthSettings{
		Enabled:                  BoolPtr(true),
		ClientID:                 " 123456789012345678 ",
		ClientSecret:             " super-secret-client-value ",
		RedirectURL:              " https://example.com/auth/discord/callback ",
		GuildID:                  " 987654321098765432 ",
		AllowedRoleIDs:           []string{" 111111111111111111 ", "111111111111111111", ""},
		RoleMatchMode:            "ALL",
		RequireOnStatusPage:           BoolPtr(true),
		RequireOnNicknameBinding:      BoolPtr(false),
		ShowHeaderWhenUnauthenticated: BoolPtr(false),
		PassTTLDays:              IntPtr(0), // 0 = 永久
		SessionTTLDays:           IntPtr(0), // <1 夹紧为 1
		AllowUserIDs:             []string{" 222222222222222222 "},
		OutboundMode:             "proxy",
		MaxConcurrentPerUser:     IntPtr(-5), // <0 夹紧为 0
		MaxProjectsPerUser:       IntPtr(3),
		CustomNotice:             "  欢迎社区成员验证  ",
		PassEpoch:                -2, // <1 修正为 1
	}, true)
	if !effCustom.Enabled || !effCustom.IsConfigured() || !effCustom.ClientSecretConfigured {
		t.Fatalf("expected enabled & configured: %+v", effCustom)
	}
	if effCustom.PassTTLDays != 0 || effCustom.SessionTTLDays != MinDiscordSessionTTLDays || effCustom.PassEpoch != 1 {
		t.Fatalf("unexpected clamped TTL/epoch: %+v", effCustom)
	}
	if effCustom.MaxConcurrentPerUser != 0 || effCustom.MaxProjectsPerUser != 3 {
		t.Fatalf("unexpected clamped limits: %+v", effCustom)
	}
	if effCustom.RequireOnNicknameBinding || !effCustom.RequireOnStatusPage || effCustom.ShowHeaderWhenUnauthenticated {
		t.Fatalf("unexpected explicit toggles: %+v", effCustom)
	}
	if effCustom.CustomNotice != "欢迎社区成员验证" {
		t.Fatalf("CustomNotice=%q", effCustom.CustomNotice)
	}

	// 上限夹紧验证
	effHigh := ResolveDiscordAuth(DiscordAuthSettings{
		PassTTLDays:    IntPtr(99999),
		SessionTTLDays: IntPtr(9999),
		PassEpoch:      7,
	}, true)
	if effHigh.PassTTLDays != MaxDiscordPassTTLDays || effHigh.SessionTTLDays != MaxDiscordSessionTTLDays || effHigh.PassEpoch != 7 {
		t.Fatalf("unexpected upper clamp: %+v", effHigh)
	}

	// 3. 当 publicServiceEnabled=false 时，DiscordAuth.Enabled 必须强制为 false。
	effGated := ResolveDiscordAuth(DiscordAuthSettings{
		Enabled:      BoolPtr(true),
		ClientID:     "123456789012345678",
		ClientSecret: "super-secret-client-value",
	}, false)
	if effGated.Enabled {
		t.Fatal("DiscordAuth.Enabled must resolve to false when publicServiceEnabled=false")
	}
	if !effGated.ClientSecretConfigured || effGated.ClientID != "123456789012345678" {
		t.Fatalf("other normalized fields should remain intact when gated off: %+v", effGated)
	}

	// 4. JSON 序列化绝不泄露 ClientSecret。
	raw, err := json.Marshal(effCustom)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "super-secret-client-value") || strings.Contains(text, `"client_secret"`) {
		t.Fatalf("EffectiveDiscordAuth JSON leaked client_secret: %s", text)
	}
	if !strings.Contains(text, `"client_secret_configured":true`) {
		t.Fatalf("EffectiveDiscordAuth JSON missing client_secret_configured: %s", text)
	}

	// 5. EffectiveRedirectURL 推导优先级。
	if got := effCustom.EffectiveRedirectURL("https://srv.example.com/", "https://req.example.com"); got != "https://example.com/auth/discord/callback" {
		t.Fatalf("explicit RedirectURL priority broken: %q", got)
	}
	noExplicit := effCustom
	noExplicit.RedirectURL = ""
	if got := noExplicit.EffectiveRedirectURL("https://srv.example.com/", "https://req.example.com"); got != "https://srv.example.com/auth/discord/callback" {
		t.Fatalf("defaultServerURL fallback broken: %q", got)
	}
	if got := noExplicit.EffectiveRedirectURL("", "https://req.example.com/"); got != "https://req.example.com/auth/discord/callback" {
		t.Fatalf("requestOrigin fallback broken: %q", got)
	}
	if got := noExplicit.EffectiveRedirectURL("", ""); got != "" {
		t.Fatalf("empty fallback expected empty, got %q", got)
	}
}

func TestDiscordAuth_CloneAndConfigFileRoundTrip(t *testing.T) {
	orig := DefaultDiscordAuthSettings()
	orig.Enabled = BoolPtr(true)
	orig.AllowedRoleIDs = []string{"123456789012345678"}
	orig.PassTTLDays = IntPtr(15)
	cloned := CloneDiscordAuthSettings(orig)
	*cloned.Enabled = false
	*cloned.ShowHeaderWhenUnauthenticated = false
	*cloned.PassTTLDays = 0
	cloned.AllowedRoleIDs[0] = "999999999999999999"
	if !*orig.Enabled || !*orig.ShowHeaderWhenUnauthenticated || *orig.PassTTLDays != 15 || orig.AllowedRoleIDs[0] != "123456789012345678" {
		t.Fatalf("CloneDiscordAuthSettings did not deep-copy: orig=%+v", orig)
	}

	// 磁盘配置加载：老配置不含 discord_auth 时保持默认关闭；显式 pass_ttl_days=0 不被默认值 30 覆盖。
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	if err := os.WriteFile(path, []byte(`{"public_service":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	psOld := GetProvider().PublicService()
	if psOld.DiscordAuth.Enabled || psOld.DiscordAuth.PassTTLDays != DefaultDiscordPassTTLDays || !psOld.DiscordAuth.RequireOnNicknameBinding || !psOld.DiscordAuth.ShowHeaderWhenUnauthenticated {
		t.Fatalf("legacy config should keep discord_auth disabled with defaults: %+v", psOld.DiscordAuth)
	}

	if err := os.WriteFile(path, []byte(`{
		"public_service": {
			"enabled": true,
			"discord_auth": {
				"enabled": true,
				"client_id": "123456789012345678",
				"client_secret": "very-secret-token-12345",
				"pass_ttl_days": 0,
				"require_on_nickname_binding": false,
				"show_header_when_unauthenticated": false,
				"pass_epoch": 3
			}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	psNew := GetProvider().PublicService()
	if !psNew.DiscordAuth.Enabled || psNew.DiscordAuth.PassTTLDays != 0 || psNew.DiscordAuth.RequireOnNicknameBinding || psNew.DiscordAuth.ShowHeaderWhenUnauthenticated || psNew.DiscordAuth.PassEpoch != 3 {
		t.Fatalf("explicit discord_auth config mismatch: %+v", psNew.DiscordAuth)
	}
}
