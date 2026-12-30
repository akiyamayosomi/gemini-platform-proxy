package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExpressSettingsSingleSourceOfTruthAndLegacyFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	// express 内未设超时项时从顶层字段读取，并填充单项目凭据。
	rawJSON := `{
		"express_race_mode": "proxy",
		"express_race_project_id": "test-project",
		"express_race_retry_interval_seconds": 9,
		"express_race_switch_after_429": 99,
		"express_race_attempt_wait_timeout_seconds": 100000,
		"express_race_stream_idle_timeout_seconds": 60,
		"express": {"api_key": "saved-key", "enabled": false}
	}`
	if err := os.WriteFile(path, []byte(rawJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	cfg := GetProvider()
	r := cfg.ExpressRaceSettings()
	ex := cfg.ExpressSettings()
	upstream := ExpressRaceUpstreamSettings(cfg)
	if r.Mode != "proxy" {
		t.Fatalf("mode=%q, want proxy", r.Mode)
	}
	if len(r.Accounts) != 1 || r.Accounts[0].ProjectID != "test-project" || r.Accounts[0].APIKey != "saved-key" {
		t.Fatalf("legacy account fallback failed: %+v", r.Accounts)
	}
	if ex.RetryIntervalSeconds != 9 || ex.SwitchAfter429 != 99 || ex.AttemptWaitTimeoutSeconds != 100000 || ex.StreamIdleTimeoutSeconds != 60 {
		t.Fatalf("legacy timeout fallback failed: %+v", ex)
	}
	if !upstream.Enabled || upstream.RetryIntervalSeconds != 9 || upstream.SwitchAfter429 != 99 {
		t.Fatalf("personal upstream policy mismatch: %+v", upstream)
	}
	if ex.Enabled {
		t.Fatal("public Express was enabled as a side effect")
	}
}

func TestPublicExpressUsesSingleExpressSettingsSource(t *testing.T) {
	raw := AppConfig{
		PersonalGatewayEnabled: BoolPtr(true),
		Express: ExpressSettings{
			Enabled:                    true,
			RetryIntervalSeconds:       90,
			SwitchAfter429:             91,
			AttemptWaitTimeoutSeconds:  92,
			StreamIdleTimeoutSeconds:   93,
			ResponseIdleTimeoutSeconds: 94,
		},
	}
	s := PublicExpressSettings(StaticProvider(raw))
	if !s.Enabled || s.RetryIntervalSeconds != 90 || s.SwitchAfter429 != 91 || s.AttemptWaitTimeoutSeconds != 92 || s.StreamIdleTimeoutSeconds != 93 || s.ResponseIdleTimeoutSeconds != 94 {
		t.Fatalf("wrong public policy: %+v", s)
	}
	raw.Express.Enabled = false
	if PublicExpressSettings(StaticProvider(raw)).Enabled {
		t.Fatal("disabled public Express reported enabled")
	}
}

func TestPublicFieldOrderAndLegacyCurrencySelection(t *testing.T) {
	values := []string{"node_name", "cost_usd", "cost_cny", "model", "request_adjusted"}
	cfg := StaticProvider(AppConfig{PublicHistoryFields: &values})
	got := PublicFields(cfg, false)
	want := []string{"node_name", "cost", "model", "request_adjusted"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatal(got)
		}
	}
}

func TestProjectRotationValidAndNormalize(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"random_start", ProjectRotationRandomStart},
		{"  RANDOM_START ", ProjectRotationRandomStart},
		{"random", ProjectRotationRandom},
		{"sequential", ProjectRotationSequential},
		{"continue", ProjectRotationContinue},
		{" CONTINUE ", ProjectRotationContinue},
	}
	for _, tc := range valid {
		if !ValidProjectRotation(tc.in) {
			t.Errorf("ValidProjectRotation(%q) = false, want true", tc.in)
		}
		if got := NormalizeProjectRotation(tc.in); got != tc.want {
			t.Errorf("NormalizeProjectRotation(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "   ", "round_robin", "invalid"} {
		if ValidProjectRotation(bad) {
			t.Errorf("ValidProjectRotation(%q) = true, want false", bad)
		}
		if got := NormalizeProjectRotation(bad); got != DefaultProjectRotation {
			t.Errorf("NormalizeProjectRotation(%q) = %q, want default %q", bad, got, DefaultProjectRotation)
		}
	}
}
