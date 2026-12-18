package db

import (
	"path/filepath"
	"testing"
)

func TestToolAuditMigrationKeepsOldRowsAndPersistsNewMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sqlOpenOld(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(`INSERT INTO usage_log(ts,model,success) VALUES(1,'old-model',1)`); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := NewUsageStore(database)
	const audit = `{"enabled":true,"call_received":true,"restored":true,"arguments_complete":false}`
	if err = store.Insert(UsageRecord{TS: 2, Model: "gemini-4-argon", ToolTransportAudit: audit}); err != nil {
		t.Fatal(err)
	}
	page, err := store.History(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ToolTransportAudit != audit || page.Items[1].Model != "old-model" || page.Items[1].ToolTransportAudit != "" {
		t.Fatalf("migration changed records: %+v", page.Items)
	}
}
