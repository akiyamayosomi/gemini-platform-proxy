package transport

import (
	"sync"
	"testing"
)

func TestIdentityCacheTracksDefinitionLifetime(t *testing.T) {
	cache := NewIRCache()
	resolver := NewIdentityResolver(cache)
	uri := "trojan://password@example.test:443#name"
	first, ok := resolver.Identity(uri)
	if !ok || len(cache.identities) != 1 {
		t.Fatal(first, ok)
	}
	second, ok := resolver.Identity(uri)
	if !ok || second != first {
		t.Fatal("cache hit differs")
	}
	original, _ := cache.GetOrParse(uri)
	changed := *original
	changed.Server = "other.example.test"
	cache.Warm(&changed)
	next, _ := resolver.Identity(uri)
	if next == first {
		t.Fatal("warm replacement kept stale identity")
	}
	cache.InvalidateOne(uri)
	if len(cache.identities) != 0 {
		t.Fatal("delete retained identity")
	}
	again, _ := resolver.Identity(uri)
	if again != first {
		t.Fatal("reparsed identity differs")
	}
	cache.InvalidateBatch([]string{uri})
	if len(cache.identities) != 0 {
		t.Fatal("batch invalidation retained identity")
	}
	resolver.Identity(uri)
	cache.Clear()
	if len(cache.identities) != 0 {
		t.Fatal("clear retained identity")
	}
}
func TestIdentityCacheConcurrentLookupAndInvalidation(t *testing.T) {
	cache := NewIRCache()
	resolver := NewIdentityResolver(cache)
	uri := "http://127.0.0.1:23451#test"
	expected, _ := resolver.Identity(uri)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				key, ok := resolver.Identity(uri)
				if !ok || key != expected {
					t.Error("inconsistent identity")
				}
			}
		}()
	}
	for i := 0; i < 100; i++ {
		cache.InvalidateOne(uri)
	}
	wg.Wait()
}
