package config

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestConfiguredValuesAboveLegacyCapsRoundTrip(t *testing.T) {
	t.Setenv("GPP_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	defer InvalidateCache()
	values := map[string]any{"max_concurrent": 9000, "winner_timeout_seconds": 3600, "request_total_timeout_seconds": 7200, "stream_heartbeat_seconds": 3600, "health_disable_threshold": 100}
	if err := WriteSettings(values); err != nil {
		t.Fatal(err)
	}
	got := Load()
	if got.MaxConcurrent != 9000 || got.WinnerTimeoutSeconds != 3600 || got.RequestTotalTimeoutSeconds != 7200 || got.StreamHeartbeatSeconds != 3600 || got.HealthDisableThreshold != 100 {
		t.Fatal("configuration was silently clamped")
	}
}

func TestLargeSettingsCannotOverflowRuntimeUnits(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	if Duration(maxInt, time.Second) != time.Duration(math.MaxInt64) {
		t.Fatal("duration overflow")
	}
	if BytesMB(maxInt) != math.MaxInt64 {
		t.Fatal("byte limit overflow")
	}
	if Multiply(maxInt, 1024) != maxInt {
		t.Fatal("log body cap overflow")
	}
	if Duration(120, time.Second) != 120*time.Second {
		t.Fatal("normal values changed")
	}
}
