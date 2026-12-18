package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPhaseTimeoutLegacyAndIndependentSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()
	legacy := []byte(`{"request_timeout_seconds":300}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if cfg := Load(); cfg.WinnerTimeoutSeconds != 300 {
		t.Fatalf("legacy settings: %+v", cfg)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(after, &raw); err != nil {
		t.Fatal(err)
	}
	if _, rewritten := raw["winner_timeout_seconds"]; rewritten || raw["request_timeout_seconds"] != float64(300) {
		t.Fatalf("loading rewrote legacy timeout field: %s", after)
	}
	// Once public_service.private_key is initialized, subsequent loads must not rewrite the file.
	InvalidateCache()
	if cfg := Load(); cfg.WinnerTimeoutSeconds != 300 {
		t.Fatalf("second load legacy settings: %+v", cfg)
	}
	afterSecond, _ := os.ReadFile(path)
	if string(afterSecond) != string(after) {
		t.Fatal("subsequent load unexpectedly rewrote config")
	}
	for _, winner := range []int{0, 1, 100000} {
		if err := WriteSettings(map[string]any{"request_timeout_seconds": 2, "winner_timeout_seconds": winner}); err != nil {
			t.Fatal(err)
		}
		cfg := Load()
		if cfg.WinnerTimeoutSeconds != winner {
			t.Fatalf("winner=%d", cfg.WinnerTimeoutSeconds)
		}
	}
}
