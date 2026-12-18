package exitpool

import "testing"

func TestLoadHealthConcurrentValueSnapshot(t *testing.T) {
	m := newMemMgr(nil, Hooks{})
	m.loaded = true
	h := &NodeHealth{SuccessCount: 7, LastTestError: "kept", DisabledByHealth: true}
	m.healthMap["node"] = h
	stop := make(chan struct{})
	done := make(chan struct{})
	started := make(chan struct{})
	go func() {
		defer close(done)
		close(started)
		for {
			select {
			case <-stop:
				return
			default:
			}
			m.mu.Lock()
			h.SuccessCount = 7
			m.mu.Unlock()
		}
	}()
	<-started
	defer func() { close(stop); <-done }()
	for range 2000 {
		got := m.LoadHealth()["node"]
		if got.SuccessCount != 7 || got.LastTestError != "kept" || !got.DisabledByHealth {
			t.Fatal("inconsistent health snapshot", got)
		}
	}
}
