package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateAdminPathIsRandomPersistentAndValidated(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GPP_CONFIG", file)
	InvalidateCache()
	defer InvalidateCache()
	if err := os.WriteFile(file, []byte(`{"custom":{"keep":true},"admin_password":"unchanged"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdminPath(); err != nil {
		t.Fatal(err)
	}
	first := Load().AdminPath
	if !ValidAdminPath(first) {
		t.Fatal("invalid generated path")
	}
	InvalidateCache()
	if err := EnsureAdminPath(); err != nil {
		t.Fatal(err)
	}
	if Load().AdminPath != first {
		t.Fatal("path changed on restart")
	}
	raw, _ := os.ReadFile(file)
	var data map[string]any
	json.Unmarshal(raw, &data)
	if data["custom"] == nil || data["admin_password"] != "unchanged" {
		t.Fatal("unrelated settings changed")
	}
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		value, err := GenerateAdminPath()
		if err != nil || !ValidAdminPath(value) || seen[value] {
			t.Fatal("random path generation failed")
		}
		seen[value] = true
	}
	if err := WriteSettings(map[string]any{"admin_path": "admin"}); err != nil {
		t.Fatal(err)
	}
	if EnsureAdminPath() == nil {
		t.Fatal("invalid configured path accepted")
	}
}
