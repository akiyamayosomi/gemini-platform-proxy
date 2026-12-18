package transport

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutboundCacheSharesAllActiveRoutesAboveIdleBudget(t *testing.T) {
	c := newOutboundCache(func() uint64 { return 0 })
	defer c.close()
	var builds atomic.Int64
	build := func() (*nodeBox, error) {
		builds.Add(1)
		return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil
	}
	var releases []func()
	for i := 0; i < 512; i++ {
		key := outboundKey{uri: fmt.Sprint(i)}
		a, release, err := c.acquire(key, build)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
		b, release, err := c.acquire(key, build)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
		if a != b {
			t.Fatal("active route initialized twice")
		}
	}
	if builds.Load() != 512 || len(c.entries) != 512 {
		t.Fatalf("builds=%d entries=%d", builds.Load(), len(c.entries))
	}
	for _, release := range releases {
		release()
	}
	if c.idle.Len() != outboundCacheCapacity || len(c.entries) != outboundCacheCapacity {
		t.Fatal("idle budget exceeded")
	}
	c.prune(time.Now().Add(outboundIdleTTL + time.Second))
	if len(c.entries) != 0 || c.idle.Len() != 0 {
		t.Fatal("idle TTL did not reclaim instances")
	}
}

func TestOutboundCacheCloseDuringSharedBuild(t *testing.T) {
	c := newOutboundCache(func() uint64 { return 0 })
	started, proceed := make(chan struct{}), make(chan struct{})
	closed := &fakeCloser{}
	done := make(chan error, 1)
	go func() {
		_, release, err := c.acquire(outboundKey{uri: "late"}, func() (*nodeBox, error) {
			close(started)
			<-proceed
			return &nodeBox{box: closed, outbound: fakeOutbound{}}, nil
		})
		if release != nil {
			release()
		}
		done <- err
	}()
	<-started
	c.close()
	close(proceed)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("published a stopped instance")
		}
	case <-time.After(time.Second):
		t.Fatal("build caller stranded")
	}
	if closed.closeCount.Load() != 1 {
		t.Fatal("late instance leaked/double closed")
	}
}

func TestOutboundCacheShutdownClosesRetiredActiveRoutes(t *testing.T) {
	var generation atomic.Uint64
	c := newOutboundCache(generation.Load)
	closed := &fakeCloser{}
	_, release, err := c.acquire(outboundKey{uri: "old"}, func() (*nodeBox, error) { return &nodeBox{box: closed, outbound: fakeOutbound{}}, nil })
	if err != nil {
		t.Fatal(err)
	}
	generation.Add(1)
	c.prune(time.Now())
	if closed.closeCount.Load() != 0 {
		t.Fatal("generation retirement interrupted active lease")
	}
	c.close()
	release()
	if closed.closeCount.Load() != 1 || len(c.retired) != 0 {
		t.Fatal("shutdown leaked/double-closed retired route")
	}
}
