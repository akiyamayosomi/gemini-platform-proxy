package config

import (
	"encoding/json"
	"testing"
)

func TestBatchSettingsDefaultsLegacyAndUnbounded(t *testing.T) {
	var legacy AppConfig
	if err := json.Unmarshal([]byte(`{"parallel_pool_size":100}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if got := legacy.BatchTestSettings(); got != (BatchTestSettings{Concurrency: 16, ConnectTimeoutSeconds: 5, TimeoutSeconds: 15}) {
		t.Fatal(got)
	}
	custom := AppConfig{BatchTestConcurrency: 4096, BatchTestConnectTimeoutSeconds: 2000, BatchTestTimeoutSeconds: 10000}
	normalizeConfig(&custom)
	if got := custom.BatchTestSettings(); got != (BatchTestSettings{Concurrency: 4096, ConnectTimeoutSeconds: 2000, TimeoutSeconds: 10000}) {
		t.Fatal("upper caps introduced", got)
	}
	if StaticProvider(custom).BatchTestSettings() != custom.BatchTestSettings() {
		t.Fatal("provider drift")
	}
}
