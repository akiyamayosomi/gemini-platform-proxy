package transport_test

import (
	"path/filepath"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

func TestConnectionDedupPersistsBothPoolsAndPreservesVariants(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "nodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	resolver := transport.NewIdentityResolver(transport.NewIRCache())
	type seed struct {
		uri              string
		disabled, locked bool
	}
	seeds := []seed{
		{"trojan://secret@x:443?type=ws&path=/a#old", true, false},
		{"trojan://secret@x:443?path=%2Fa&type=ws#new", false, false},
		{"trojan://secret@x:443?type=ws&path=/b#other-path", false, false},
		{"trojan://locked@x:443#protected", false, true},
		{"trojan://locked@x:443#duplicate", false, false},
		{"vless://u@x:443?type=xhttp&path=/a#unsupported-a", true, false},
		{"vless://u@x:443?type=xhttp&path=/b#unsupported-b", true, false},
	}
	exit := exitpool.NewManager(database, resolver, exitpool.Hooks{}, nil)
	entry := entrypool.NewEntryManager(database, resolver, entrypool.EntryHooks{}, nil)
	var exits []exitpool.Node
	var entries []entrypool.Node
	for _, s := range seeds {
		exits = append(exits, exitpool.Node{RawURI: s.uri, Disabled: s.disabled, Locked: s.locked})
		entries = append(entries, entrypool.Node{RawURI: s.uri, Disabled: s.disabled, Locked: s.locked})
	}
	exit.MergeNodes(exits)
	entry.MergeNodes(entries)
	if removed := exit.DedupNodes(); removed != 2 {
		t.Fatalf("exit removed=%d", removed)
	}
	if removed := entry.DedupNodes(); removed != 2 {
		t.Fatalf("entry removed=%d", removed)
	}
	// Fresh managers must read the deduplicated state from SQLite, including
	// the preferred enabled record, the transport variant and locked record.
	reloadedExit := exitpool.NewManager(database, resolver, exitpool.Hooks{}, nil)
	reloadedEntry := entrypool.NewEntryManager(database, resolver, entrypool.EntryHooks{}, nil)
	gotExit, gotEntry := reloadedExit.LoadNodes(), reloadedEntry.LoadNodes()
	if len(gotExit) != 5 || len(gotEntry) != 5 {
		t.Fatalf("remaining exit=%d entry=%d", len(gotExit), len(gotEntry))
	}
	for _, index := range []int{1, 2, 3, 5, 6} {
		foundExit, foundEntry := false, false
		for _, n := range gotExit {
			if n.RawURI == seeds[index].uri {
				foundExit = true
				if n.Locked != seeds[index].locked {
					t.Fatal("exit lock lost")
				}
			}
		}
		for _, n := range gotEntry {
			if n.RawURI == seeds[index].uri {
				foundEntry = true
				if n.Locked != seeds[index].locked {
					t.Fatal("entry lock lost")
				}
			}
		}
		if !foundExit || !foundEntry {
			t.Fatalf("expected survivor %d missing", index)
		}
	}
	if reloadedExit.DedupNodes() != 0 || reloadedEntry.DedupNodes() != 0 {
		t.Fatal("deduplication is not idempotent")
	}
}
