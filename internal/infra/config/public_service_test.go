package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicService_DefaultsToPersonalModeAndSubToggles(t *testing.T) {
	def := StaticProvider(DefaultConfig())
	ps := def.PublicService()
	if ps.Enabled || ps.ExpressGatewayEnabled || ps.StatusPageEnabled || ps.CredentialsPageEnabled || ps.PersonalStatsEnabled || ps.NicknameBindingEnabled {
		t.Fatalf("DefaultConfig should default to personal mode (all public endpoints disabled): %+v", ps)
	}
	if ps.Mode != "direct" {
		t.Fatalf("DefaultConfig public_service.mode should default to direct, got %q", ps.Mode)
	}
	if ps.ProjectRotation != ProjectRotationSequential {
		t.Fatalf("DefaultConfig public_service.project_rotation should default to sequential, got %q", ps.ProjectRotation)
	}
	if def.ExpressRaceSettings().Mode != "direct" {
		t.Fatalf("DefaultConfig express_race_mode should remain direct independently, got %q", def.ExpressRaceSettings().Mode)
	}
	if !strings.HasPrefix(ps.PublicKey, PublicServicePubPrefix) || len(ps.PublicKey) != 93 {
		t.Fatalf("DefaultConfig should provide valid 93-char public key: %+v", ps)
	}
	if !def.PersonalGatewayEnabled() {
		t.Fatal("PersonalGatewayEnabled should default to true")
	}
	if def.PersonalSendPriorityHeaders() {
		t.Fatal("PersonalSendPriorityHeaders should default to false")
	}
	defEnabled := DefaultConfig()
	defEnabled.PublicService.Enabled = BoolPtr(true)
	if !StaticProvider(defEnabled).PublicService().RootRedirectToStatus {
		t.Fatal("DefaultPublicServiceSettings should enable RootRedirectToStatus when public service is enabled")
	}

	enabledCfg := StaticProvider(AppConfig{
		PublicService: PublicServiceSettings{
			Enabled:                BoolPtr(true),
			StatusPageEnabled:      BoolPtr(true),
			PersonalStatsEnabled:   BoolPtr(false),
			CredentialsPageEnabled: BoolPtr(false),
			NicknameBindingEnabled: BoolPtr(true), // gated by CredentialsPageEnabled=false
			RootRedirectToStatus:   BoolPtr(true),
			DefaultServerURL:       " https://arena.example.com ",
		},
	})
	got := enabledCfg.PublicService()
	if !got.Enabled || !got.ExpressGatewayEnabled || !got.StatusPageEnabled || got.PersonalStatsEnabled || got.CredentialsPageEnabled || got.NicknameBindingEnabled || !got.RootRedirectToStatus {
		t.Fatalf("unexpected sub-toggle gating: %+v", got)
	}
	if got.DefaultServerURL != "https://arena.example.com" || len(got.PublicKey) != 93 {
		t.Fatalf("unexpected trimmed defaults: %+v", got)
	}
	// Zero-value AppConfig must stably reuse process-level fallback keypair across calls.
	if got2 := enabledCfg.PublicService(); got2.PublicKey != got.PublicKey || got2.PrivateKey != got.PrivateKey {
		t.Fatalf("in-memory fallback keypair was not stable across calls: %q vs %q", got.PublicKey, got2.PublicKey)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), PublicServicePrivPrefix) || strings.Contains(string(encoded), "private_key") {
		t.Fatalf("EffectivePublicService JSON leaked private_key: %s", encoded)
	}

	directCfg := StaticProvider(AppConfig{
		ExpressRaceMode: "proxy",
		PublicService: PublicServiceSettings{
			Enabled: BoolPtr(true),
			Mode:    " DIRECT ",
		},
	})
	if directCfg.PublicService().Mode != "direct" || directCfg.ExpressRaceSettings().Mode != "proxy" {
		t.Fatalf("public_service.mode and express_race_mode must stay independent: pub=%q personal=%q",
			directCfg.PublicService().Mode, directCfg.ExpressRaceSettings().Mode)
	}
}

func TestPublicFieldCatalog_ExtendedOptionalFieldsAndUnchangedDefaults(t *testing.T) {
	wantActiveDefaults := []string{
		"started_at", "username", "record_id", "raw_status", "requested_model",
		"thinking_strength", "rate_limits", "current_wait_ms", "first_ms", "elapsed_ms",
		"finish_reason", "node_name", "continuation_triggered", "http_status",
		"prompt_tokens", "cached_tokens", "thought_tokens", "output_tokens",
		"tps", "cost", "express_group", "streaming", "request_adjusted", "anti_truncate",
	}
	wantHistoryDefaults := []string{
		"record_id", "username", "time", "requested_model", "thinking_strength",
		"finish_reason", "prompt_tokens", "cached_tokens", "thought_tokens", "output_tokens",
		"tps", "cost", "continuation_triggered", "attempt_first_ms", "first_ms",
		"total_ms", "status", "streaming", "request_adjusted", "anti_truncate",
		"node_name", "express_project",
	}
	if strings.Join(DefaultPublicFields(true), ",") != strings.Join(wantActiveDefaults, ",") {
		t.Fatalf("active DefaultPublicFields changed: %v", DefaultPublicFields(true))
	}
	if strings.Join(DefaultPublicFields(false), ",") != strings.Join(wantHistoryDefaults, ",") {
		t.Fatalf("history DefaultPublicFields changed: %v", DefaultPublicFields(false))
	}

	shared15 := []PublicField{
		{"api_protocol", "接入协议", "text"},
		{"priority_headers", "优先路由头", "boolean"},
		{"search_grounding", "联网搜索", "boolean"},
		{"thought_keepalive", "思考保活剥离", "boolean"},
		{"signature_fallback", "缺签自动补齐", "boolean"},
		{"queue_timeout_sec", "生效排队超时", "text"},
		{"express_location", "命中地区", "text"},
		{"credential_count", "轮询 Key 组数", "number"},
		{"outbound_mode", "出站方式", "text"},
		{"node_protocol", "节点协议", "text"},
		{"brewing_ms", "思考酝酿耗时", "duration"},
		{"retry_wait_ms", "重试等待耗时", "duration"},
		{"cache_hit_rate", "缓存命中率", "text"},
		{"uncached_prompt_tokens", "未缓存输入 Token", "number"},
		{"thought_ratio", "思考 Token 占比", "text"},
	}

	activeMap := map[string]PublicField{}
	for _, f := range PublicFieldCatalog(true) {
		activeMap[f.ID] = f
	}
	historyMap := map[string]PublicField{}
	for _, f := range PublicFieldCatalog(false) {
		historyMap[f.ID] = f
	}
	if activeMap["family"] != (PublicField{ID: "family", Label: "模型家族", Kind: "text"}) {
		t.Fatalf("active catalog missing symmetric family field: %+v", activeMap["family"])
	}
	if historyMap["started_at"] != (PublicField{ID: "started_at", Label: "发起时间", Kind: "time"}) {
		t.Fatalf("history catalog missing symmetric started_at field: %+v", historyMap["started_at"])
	}
	for _, want := range shared15 {
		if activeMap[want.ID] != want {
			t.Fatalf("active catalog mismatch for %s: got %+v want %+v", want.ID, activeMap[want.ID], want)
		}
		if historyMap[want.ID] != want {
			t.Fatalf("history catalog mismatch for %s: got %+v want %+v", want.ID, historyMap[want.ID], want)
		}
	}
}

func TestPublicService_KeyPairAutoInitAndValidation(t *testing.T) {
	priv, pub, err := GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if !ValidPublicServicePrivateKey(priv) || len(pub) != 93 {
		t.Fatalf("unexpected generated keypair: priv=%q len(pub)=%d", priv, len(pub))
	}
	derived, err := DerivePublicServicePublicKey(priv)
	if err != nil || derived != pub {
		t.Fatalf("DerivePublicServicePublicKey mismatch: got %q want %q err=%v", derived, pub, err)
	}
	for _, bad := range []string{"", "plain", "vpriv1.", "vpriv1.bad==", pub} {
		if ValidPublicServicePrivateKey(bad) {
			t.Fatalf("invalid private key %q accepted", bad)
		}
	}

	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	if err := os.WriteFile(path, []byte(`{"public_service":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	first := GetProvider().PublicService()
	if len(first.PublicKey) != 93 {
		t.Fatalf("auto-initialized public service unexpected: %+v", first)
	}
	diskBytes, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(diskBytes), PublicServicePrivPrefix) {
		t.Fatalf("generated private_key was not persisted to config.json: err=%v", err)
	}
	InvalidateCache()
	second := GetProvider().PublicService()
	if second.PublicKey != first.PublicKey || second.PrivateKey != first.PrivateKey {
		t.Fatalf("persisted keypair changed after cache reload: %q vs %q", first.PublicKey, second.PublicKey)
	}
}

func TestPublicService_DefaultsDisabledOnFreshAndPartialConfigs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	// 1. 首次启动 WriteSettings（如初始化管理员密码）尚未存在 config.json 时，应基于默认配置创建且公共服务保持关闭。
	if err := WriteSettings(map[string]any{"admin_password": "init-pw"}); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if GetProvider().PublicService().Enabled {
		t.Fatal("freshly initialized config via WriteSettings must keep public_service disabled by default")
	}

	// 2. 未声明 public_service 的部分配置，公共服务同样默认关闭。
	if err := os.WriteFile(path, []byte(`{"express":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if GetProvider().PublicService().Enabled {
		t.Fatal("partial config without public_service must keep public_service disabled by default")
	}

	// 3. 仅当显式设置 public_service.enabled=true 时开启。
	if err := os.WriteFile(path, []byte(`{"express":{"enabled":true},"public_service":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if !GetProvider().PublicService().Enabled {
		t.Fatal("explicit public_service.enabled=true must enable public service")
	}
}

func TestPublicService_DiscordAuthGatingAndJSONSafety(t *testing.T) {
	// DefaultConfig 保持 DiscordAuth 关闭。
	defPS := StaticProvider(DefaultConfig()).PublicService()
	if defPS.DiscordAuth.Enabled {
		t.Fatalf("DefaultConfig must keep DiscordAuth disabled: %+v", defPS.DiscordAuth)
	}
	if defPS.DiscordAuth.PassEpoch != DefaultDiscordPassEpoch {
		t.Fatalf("DefaultConfig DiscordAuth PassEpoch=%d, want %d", defPS.DiscordAuth.PassEpoch, DefaultDiscordPassEpoch)
	}

	// PublicService.Enabled == false 时，即使 DiscordAuth.Enabled == true 也必须解析为 false。
	gated := StaticProvider(AppConfig{
		PublicService: PublicServiceSettings{
			Enabled: BoolPtr(false),
			DiscordAuth: DiscordAuthSettings{
				Enabled:      BoolPtr(true),
				ClientID:     "123456789012345678",
				ClientSecret: "secret-should-never-marshal",
			},
		},
	}).PublicService()
	if gated.Enabled || gated.DiscordAuth.Enabled {
		t.Fatalf("DiscordAuth.Enabled must be false when PublicService.Enabled is false: %+v", gated)
	}

	// 开启 PublicService 与 DiscordAuth 后，EffectivePublicService 序列化绝不泄露 ClientSecret。
	on := StaticProvider(AppConfig{
		PublicService: PublicServiceSettings{
			Enabled: BoolPtr(true),
			DiscordAuth: DiscordAuthSettings{
				Enabled:      BoolPtr(true),
				ClientID:     "123456789012345678",
				ClientSecret: "secret-should-never-marshal",
			},
		},
	}).PublicService()
	if !on.DiscordAuth.Enabled || !on.DiscordAuth.ClientSecretConfigured {
		t.Fatalf("expected DiscordAuth enabled & configured: %+v", on.DiscordAuth)
	}
	b, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret-should-never-marshal") || strings.Contains(string(b), `"client_secret"`) {
		t.Fatalf("EffectivePublicService JSON leaked discord client_secret: %s", b)
	}

	// PublicServiceOf(nil) 也应返回合法归一化的 DiscordAuth。
	nilPS := PublicServiceOf(nil)
	if nilPS.DiscordAuth.Enabled || nilPS.DiscordAuth.PassEpoch != 1 || nilPS.DiscordAuth.AllowedRoleIDs == nil {
		t.Fatalf("PublicServiceOf(nil) returned invalid DiscordAuth: %+v", nilPS.DiscordAuth)
	}
}
