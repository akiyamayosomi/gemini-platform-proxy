package nodestore

import "testing"

func TestProbeStateTransactionRollsBackPartialUpdates(t *testing.T) {
	setupDB(t)
	if _, err := testDB.Exec("INSERT INTO nodes(raw_uri,type,name) VALUES ('first','http','first'),('second','http','second')"); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec("CREATE TRIGGER reject_probe BEFORE UPDATE ON nodes WHEN NEW.raw_uri='second' BEGIN SELECT RAISE(FAIL,'injected failure'); END"); err != nil {
		t.Fatal(err)
	}
	err := UpdateProbeNodeStates(testDB, []ProbeNodeState{{URI: "first", Disabled: true}, {URI: "second", Disabled: true}})
	if err == nil {
		t.Fatal("injected DB failure ignored")
	}
	var disabled int
	if err := testDB.QueryRow("SELECT SUM(disabled) FROM nodes").Scan(&disabled); err != nil || disabled != 0 {
		t.Fatal("transaction partially committed", disabled, err)
	}
}
