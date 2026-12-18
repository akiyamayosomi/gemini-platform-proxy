package db

import (
	"sync"
	"testing"
)

func TestMemoryStoreConcurrentReadAndWriteShareSchema(t *testing.T) {
	s, err := NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 20 {
				if err := s.Insert(UsageRecord{ReqID: "concurrent-memory", StatusCode: 200}); err != nil {
					t.Error(err)
					return
				}
				if _, err := s.History(1, 10); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	page, err := s.History(1, 10)
	if err != nil || page.Total != 320 {
		t.Fatalf("concurrent records lost: %+v, %v", page, err)
	}
}
