package transport

import (
	"fmt"
	"sync"
	"testing"
)

func TestIRCachePrewarmLargePoolAndRepeatedScans(t *testing.T) {
	cache := NewIRCache()
	uris := make([]string, 20937)
	for i := range uris {
		uris[i] = fmt.Sprintf("socks5://127.0.0.1:%d", 10000+i)
	}
	cache.Prewarm(uris)
	first := cache.peek(uris[0])
	for pass := 0; pass < 3; pass++ {
		cache.Prewarm(uris)
		for _, uri := range uris {
			if cache.peek(uri) == nil {
				t.Fatal("prewarm truncated pool")
			}
			if _, err := cache.GetOrParse(uri); err != nil {
				t.Fatal(err)
			}
		}
	}
	if cache.Generation() != 0 || cache.peek(uris[0]) != first {
		t.Fatal("repeated reads invalidated definitions/outbounds")
	}
	cache.InvalidateBatch(uris[:2])
	if cache.peek(uris[0]) != nil || cache.peek(uris[2]) == nil || cache.Generation() != 1 {
		t.Fatal("explicit invalidation broken")
	}
}

func TestIRCacheConcurrentFillDoesNotInvalidateOutbounds(t *testing.T) {
	cache := NewIRCache()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				n, err := cache.GetOrParse("socks5://127.0.0.1:1080")
				if err != nil {
					t.Error(err)
					return
				}
				copy := *n
				cache.Warm(&copy)
			}
		}()
	}
	wg.Wait()
	if cache.Generation() != 0 || len(cache.m) != 1 {
		t.Fatal("concurrent identical inserts invalidated outbounds")
	}
	changed := *cache.peek("socks5://127.0.0.1:1080")
	changed.Port = 1081
	cache.Warm(&changed)
	if cache.Generation() != 1 {
		t.Fatal("changed definition failed to invalidate outbounds")
	}
}
