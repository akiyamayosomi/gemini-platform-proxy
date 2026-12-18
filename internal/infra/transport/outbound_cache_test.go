package transport

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestProductionDialerCachesRoutesAndStillRotatesEntries(t *testing.T) {
	d := newXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer d.StopAll()
	for i := 0; i < 2; i++ {
		_, release, err := d.CreateDialer("http://127.0.0.1:12345", "native")
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if len(d.outbounds.entries) != 1 {
		t.Fatal("production dialer did not reuse the direct outbound")
	}
	d.entry.order = []string{"127.0.0.1:12346", "127.0.0.1:12347"}
	for i := 0; i < 4; i++ {
		_, release, err := d.CreateDialer("http://127.0.0.1:12345", "chained")
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if d.entry.rrIndex.Load() != 4 || len(d.outbounds.entries) != 3 {
		t.Fatal("cache skipped round-robin entry selection or mixed routes")
	}
}

func TestOutboundCacheConcurrentBuildAndRetirement(t *testing.T) {
	var generation atomic.Uint64
	cache := newOutboundCache(generation.Load)
	defer cache.close()
	var builds atomic.Int64
	closed := &fakeCloser{}
	build := func() (*nodeBox, error) { builds.Add(1); return &nodeBox{box: closed, outbound: fakeOutbound{}}, nil }
	key := outboundKey{uri: "same-node"}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, release, err := cache.acquire(key, build)
			if err != nil {
				t.Error(err)
				return
			}
			release()
			release()
		}()
	}
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatalf("100 concurrent leases initialized %d boxes", builds.Load())
	}
	_, release, err := cache.acquire(key, build)
	if err != nil {
		t.Fatal(err)
	}
	generation.Add(1)
	cache.prune(time.Now())
	if closed.closeCount.Load() != 0 {
		t.Fatal("retirement closed an active lease")
	}
	release()
	if closed.closeCount.Load() != 1 {
		t.Fatal("retired box was not closed after its final lease")
	}
}

func TestOutboundInitializationFailureDoesNotStrandWaiters(t *testing.T) {
	cache := newOutboundCache(func() uint64 { return 0 })
	defer cache.close()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := cache.acquire(outboundKey{uri: "panic"}, func() (*nodeBox, error) { panic("broken constructor") })
			if err == nil {
				t.Error("constructor panic was not propagated")
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("constructor failure stranded pending callers")
	}
}

type connectedOutbound struct{ peers chan net.Conn }

func (o connectedOutbound) DialContext(context.Context, string, string) (net.Conn, error) {
	a, b := net.Pipe()
	o.peers <- b
	return a, nil
}

func TestCandidateCleanupDoesNotCloseOtherLease(t *testing.T) {
	peers := make(chan net.Conn, 2)
	node := &nodeBox{box: &fakeCloser{}, outbound: connectedOutbound{peers: peers}}
	first := newOutboundLease(node, func() {})
	second := newOutboundLease(node, func() {})
	defer second.close()
	a, err := first.dial(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	peerA := <-peers
	defer peerA.Close()
	b, err := second.dial(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	peerB := <-peers
	defer peerB.Close()
	first.close()
	if node.closed.Load() {
		t.Fatal("candidate cleanup closed the shared box")
	}
	if _, err := a.Write([]byte("x")); err == nil {
		t.Fatal("closed candidate retained its connection")
	}
	go func() { _, _ = peerB.Write([]byte("ok")) }()
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	data := make([]byte, 2)
	if _, err := io.ReadFull(b, data); err != nil || string(data) != "ok" {
		t.Fatalf("second lease broken: %q %v", data, err)
	}
}

type lateOutbound struct {
	proceed chan struct{}
	started chan struct{}
	peer    chan net.Conn
}

func (o lateOutbound) DialContext(context.Context, string, string) (net.Conn, error) {
	close(o.started)
	<-o.proceed
	a, b := net.Pipe()
	o.peer <- b
	return a, nil
}

func TestCancelledLeaseClosesLateConnection(t *testing.T) {
	o := lateOutbound{proceed: make(chan struct{}), started: make(chan struct{}), peer: make(chan net.Conn, 1)}
	lease := newOutboundLease(&nodeBox{box: &fakeCloser{}, outbound: o}, func() {})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := lease.dial(ctx, "tcp", "example.com:443"); result <- err }()
	<-o.started
	cancel()
	if err := <-result; err == nil {
		t.Fatal("canceled dial succeeded")
	}
	close(o.proceed)
	peer := <-o.peer
	defer peer.Close()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("late connection leaked: %v", err)
	}
	lease.close()
}

func TestCacheCapacityDoesNotCapConcurrency(t *testing.T) {
	cache := newOutboundCache(func() uint64 { return 0 })
	defer cache.close()
	cache.capacity = 1
	build := func() (*nodeBox, error) { return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil }
	_, a, err := cache.acquire(outboundKey{uri: "a"}, build)
	if err != nil {
		t.Fatal(err)
	}
	defer a()
	_, b, err := cache.acquire(outboundKey{uri: "b"}, build)
	if err != nil {
		t.Fatal(err)
	}
	defer b()
	if len(cache.entries) != 2 || cache.idle.Len() != 0 {
		t.Fatal("active routes were not shared independently of idle budget")
	}
	a()
	b()
	if len(cache.entries) != 1 || cache.idle.Len() != 1 {
		t.Fatal("idle budget not enforced on release")
	}
}

func TestNativeHTTPProxyUsesSameAuthenticationAndDestination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "example.com:443" || r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("user:password")) {
			t.Errorf("proxy request changed: %s %s", r.Method, r.Host)
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\nhello"))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	n, err := ParseURI("http://user:password@" + u.Host)
	if err != nil {
		t.Fatal(err)
	}
	o := nativeOutbound(n, "", outboundPolicy{})
	if o == nil {
		t.Fatal("plain IP HTTP proxy did not use native codec")
	}
	conn, err := o.DialContext(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	data := make([]byte, 5)
	if _, err := io.ReadFull(conn, data); err != nil || string(data) != "hello" {
		t.Fatalf("tunnel bytes changed: %q %v", data, err)
	}
	if nativeOutbound(n, "", outboundPolicy{iface: "eth0"}) != nil {
		t.Fatal("native path bypassed interface binding policy")
	}
	if nativeOutbound(n, "127.0.0.1:1234", outboundPolicy{}) == nil {
		t.Fatal("expected native HTTP outbound to support chained entry proxy")
	}
	if nativeOutbound(n, "", outboundPolicy{force: true}) == nil {
		t.Fatal("expected native HTTP outbound to support ForceNodeIPv6 policy")
	}
}
