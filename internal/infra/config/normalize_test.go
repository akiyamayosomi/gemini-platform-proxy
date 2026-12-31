package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeImageSizeTier(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"2K uppercase", "2K", "2K"},
		{"2k lowercase", "2k", "2K"},
		{"1K", "1K", "1K"},
		{"4K", "4K", "4K"},
		{"8K", "8K", "8K"},
		{"8k lowercase", "8k", "8K"},
		{"512", "512", "512"},
		{"16K invalid", "16K", ""},
		{"empty string", "", ""},
		{"whitespace around", "  2K  ", "2K"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := normalizeImageSizeTier(c.in); got != c.want {
				t.Errorf("normalizeImageSizeTier(%q)=%q，期望 %q", c.in, got, c.want)
			}
		})
	}
}

func TestDefaultConfig_NewFields(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DefaultImageSize != "4K" {
		t.Errorf("DefaultImageSize=%q, want 4K", cfg.DefaultImageSize)
	}
	if cfg.DefaultThinkingLevel != "中" {
		t.Errorf("DefaultThinkingLevel=%q, want 中", cfg.DefaultThinkingLevel)
	}
	if cfg.DefaultResponseModalities != "图文" {
		t.Errorf("DefaultResponseModalities=%q, want 图文", cfg.DefaultResponseModalities)
	}
	if cfg.HealthDisableThreshold != 3 {
		t.Errorf("HealthDisableThreshold=%d, want 3", cfg.HealthDisableThreshold)
	}
	if cfg.StreamHeartbeatSeconds != 5 {
		t.Errorf("StreamHeartbeatSeconds=%d, want 5", cfg.StreamHeartbeatSeconds)
	}
	p := StaticProvider(cfg)
	if p.VeilOpacity() != 60 || p.CardOpacity() != 67 || p.GlassBlur() != 0 || p.CardRadius() != 16 {
		t.Errorf("unexpected default appearance values: veil=%d card=%d blur=%d radius=%d",
			p.VeilOpacity(), p.CardOpacity(), p.GlassBlur(), p.CardRadius())
	}
	if DefaultVeilOpacity != 67 || DefaultMobileBgFocusX != 50 || DefaultMobileBgOffsetX != 0 {
		t.Errorf("Default* 基准常量被意外修改: veil=%d mobFocusX=%v mobOffsetX=%v",
			DefaultVeilOpacity, DefaultMobileBgFocusX, DefaultMobileBgOffsetX)
	}
}

func TestLoad_HealthDisableThresholdNormalize(t *testing.T) {
	tests := []struct {
		name     string
		input    int
		expected int
	}{
		{"zero falls back to 1", 0, 1},
		{"negative falls back to 1", -3, 1},
		{"one preserved", 1, 1},
		{"three preserved", 3, 3},
		{"large value preserved", 99, 99},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := t.TempDir()
			t.Cleanup(InvalidateCache)

			_ = os.Setenv("GPP_CONFIG", filepath.Join(d, "config.json"))
			t.Cleanup(func() { _ = os.Unsetenv("GPP_CONFIG") })

			data, _ := json.Marshal(AppConfig{HealthDisableThreshold: tt.input})
			_ = os.WriteFile(filepath.Join(d, "config.json"), data, 0o644)
			InvalidateCache()
			cfg := Load()
			if cfg.HealthDisableThreshold != tt.expected {
				t.Errorf("got %d, want %d", cfg.HealthDisableThreshold, tt.expected)
			}
		})
	}
}

func TestLoad_DefaultResponseModalitiesNormalize(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"空值回退图文", "", "图文"},
		{"仅图片保留", "仅图片", "仅图片"},
		{"图文保留", "图文", "图文"},
		{"非法值回退图文", "INVALID", "图文"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := t.TempDir()
			t.Cleanup(InvalidateCache)

			_ = os.Setenv("GPP_CONFIG", filepath.Join(d, "config.json"))
			t.Cleanup(func() { _ = os.Unsetenv("GPP_CONFIG") })

			data, _ := json.Marshal(AppConfig{DefaultResponseModalities: tt.input})
			_ = os.WriteFile(filepath.Join(d, "config.json"), data, 0o644)
			InvalidateCache()
			cfg := Load()
			if cfg.DefaultResponseModalities != tt.expected {
				t.Errorf("got %q, want %q", cfg.DefaultResponseModalities, tt.expected)
			}
		})
	}
}
