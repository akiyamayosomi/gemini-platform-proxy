package db

import (
	"sync"
	"testing"
)

func TestRecordIDsReserveDurablyAndSupportOutOfOrderCompletion(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Insert(UsageRecord{TS: 1}); err != nil {
		t.Fatal(err)
	}
	first, err := store.NextRecordID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.NextRecordID()
	if err != nil || second <= first {
		t.Fatal(first, second, err)
	}
	if err := store.InsertBatch([]UsageRecord{{ID: second, TS: 100, ReqID: "second"}, {ID: first, TS: 200, ReqID: "first"}}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.PublicRecent([]string{"record_id", "time"})
	if err != nil {
		t.Fatal(err)
	}
	if rows[0]["record_id"] != first || rows[1]["record_id"] != second {
		t.Fatal("recent list not ordered by completion time", rows)
	}
	reopened := NewUsageStore(store.db)
	after, err := reopened.NextRecordID()
	if err != nil || after <= second {
		t.Fatal("reserved IDs reused by new allocator", after, err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[int64]bool{}
	duplicates := false
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := reopened.NextRecordID()
			mu.Lock()
			defer mu.Unlock()
			if err != nil || seen[id] {
				duplicates = true
			}
			seen[id] = true
		}()
	}
	wg.Wait()
	if duplicates || len(seen) != 100 {
		t.Fatal("concurrent allocations collided")
	}
}
