package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestWriteSettingsMergesAndPreservesUnknown 验证 WriteSettings：
// 合并已知字段、保留未提及字段（含额外自定义字段）、写后缓存立即失效，并剥离废弃配置键。
func TestWriteSettingsMergesAndPreservesUnknown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)

	initial := `{"port_api":2156,"max_n":4,"aggregate_stream":true,"public_service":{"enabled":false,"prefill_public_key":false},"max_concurrent":40,"custom_unknown":true}`
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	if err := WriteSettings(map[string]any{"stream_heartbeat_seconds": 12, "personal_send_priority_headers": false}); err != nil {
		t.Fatalf("WriteSettings: %v", err)
	}

	cfg := Load()
	if cfg.StreamHeartbeatSeconds != 12 {
		t.Fatalf("stream_heartbeat_seconds 应为 12，got %d", cfg.StreamHeartbeatSeconds)
	}
	if GetProvider().PersonalSendPriorityHeaders() {
		t.Fatalf("personal_send_priority_headers 应为 false")
	}

	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, hasRetired := raw["max_n"]; hasRetired {
		t.Fatalf("已淘汰字段 max_n 应在保存时被自动剥离")
	}
	if _, hasRetiredAgg := raw["aggregate_stream"]; hasRetiredAgg {
		t.Fatalf("已淘汰字段 aggregate_stream 应在保存时被自动剥离")
	}
	if psMap, ok := raw["public_service"].(map[string]any); ok {
		if _, hasRetiredPrefill := psMap["prefill_public_key"]; hasRetiredPrefill {
			t.Fatalf("已淘汰字段 public_service.prefill_public_key 应在保存时被自动剥离")
		}
	}
	if raw["max_concurrent"] != float64(40) {
		t.Fatalf("额外字段 max_concurrent 应被保留为 40，got %v", raw["max_concurrent"])
	}
	if raw["port_api"] != float64(2156) {
		t.Fatalf("未提及字段 port_api 应保留为 2156，got %v", raw["port_api"])
	}
	if raw["custom_unknown"] != true {
		t.Fatalf("未知字段 custom_unknown 应保留为 true，got %v", raw["custom_unknown"])
	}

	InvalidateCache()
}

// TestWriteModelsRoundTrip 验证 WriteModels：写盘 + 热重载，BaseModels/AliasMap 立即读到新值。
func TestWriteModelsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	t.Setenv("GPP_MODELS", path)
	InvalidateModelsCache()

	models := []string{"gemini-x", "gemini-y"}
	alias := map[string]string{"fast": "gemini-x"}
	if err := WriteModels(models, alias); err != nil {
		t.Fatalf("WriteModels: %v", err)
	}

	if got := BaseModels(); !contains(got, "gemini-x") || !contains(got, "gemini-y") {
		t.Fatalf("BaseModels 应含写入的模型，got %v", got)
	}
	if got := AliasMap(); got["fast"] != "gemini-x" {
		t.Fatalf("AliasMap 应含 fast→gemini-x，got %v", got)
	}
	if ResolveModelName("fast") != "gemini-x" {
		t.Fatalf("别名 fast 应解析为 gemini-x")
	}

	if err := WriteModels([]string{"only-one"}, nil); err != nil {
		t.Fatalf("WriteModels nil alias: %v", err)
	}
	if got := AliasMap(); len(got) != 0 {
		t.Fatalf("nil aliasMap 应写空表，got %v", got)
	}

	InvalidateModelsCache()
}
