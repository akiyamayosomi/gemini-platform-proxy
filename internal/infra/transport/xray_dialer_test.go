package transport

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type fakeCloser struct {
	closeCount atomic.Int64
	closed     atomic.Bool
}

func (f *fakeCloser) Close() error {
	f.closeCount.Add(1)
	if !f.closed.CompareAndSwap(false, true) {
		return net.ErrClosed
	}
	return nil
}

type fakeOutbound struct{}

func (fakeOutbound) DialContext(ctx context.Context, network, destination string) (net.Conn, error) {
	return nil, &fakeTimeoutError{"dial not available in test"}
}

type fakeTimeoutError struct{ msg string }

func (e *fakeTimeoutError) Error() string   { return e.msg }
func (e *fakeTimeoutError) Timeout() bool   { return true }
func (e *fakeTimeoutError) Temporary() bool { return true }

// fakeCfg 匿名内嵌 config.ConfigProvider，与其它切片对 ConfigProvider 的增删改 100% 解耦。
type fakeCfg struct {
	config.ConfigProvider
}

func newFakeCfg() *fakeCfg {
	return &fakeCfg{}
}

func (c *fakeCfg) DebugMode() bool           { return false }
func (c *fakeCfg) ForceNodeIPv6() bool       { return false }
func (c *fakeCfg) HostIPv6Interface() string { return "" }
func (c *fakeCfg) HostIPv6Address() string   { return "" }

type fakeBuilder struct {
	count    atomic.Int64
	preBuild func()
}

func (b *fakeBuilder) build(_ string) (*nodeBox, error) {
	b.count.Add(1)
	if b.preBuild != nil {
		b.preBuild()
	}
	return &nodeBox{
		box:      &fakeCloser{},
		outbound: fakeOutbound{},
	}, nil
}

func TestNewXrayAndSingDialerCompatibility(t *testing.T) {
	d1 := NewXrayDialer(newFakeCfg(), DialerDeps{})
	defer d1.StopAll()
	d2 := NewSingDialer(newFakeCfg(), DialerDeps{})
	defer d2.StopAll()
	if d1.Stopped() || d2.Stopped() {
		t.Fatal("fresh dialers must not be stopped")
	}
}

func TestCreateDialer_ReturnsUniqueBoxes(t *testing.T) {
	cfg := newFakeCfg()
	builder := &fakeBuilder{}
	d := &xrayDialer{
		cfg:        cfg,
		entry:      newEntryPoolManager(DialerDeps{}),
		boxBuilder: builder.build,
	}

	_, cleanup1, err := d.CreateDialer("socks5://node1:1080", "test-1")
	if err != nil {
		t.Fatalf("CreateDialer: %v", err)
	}
	_, cleanup2, err := d.CreateDialer("socks5://node2:1080", "test-2")
	if err != nil {
		t.Fatalf("CreateDialer second: %v", err)
	}

	if builder.count.Load() != 2 {
		t.Fatalf("builder called %d times, want 2 (each CreateDialer gets its own box)", builder.count.Load())
	}

	cleanup1()
	cleanup2()
}

func TestCreateDialer_CleanupClosesBox(t *testing.T) {
	fc := &fakeCloser{}
	d := &xrayDialer{
		cfg:   newFakeCfg(),
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return &nodeBox{box: fc, outbound: fakeOutbound{}}, nil
		},
	}

	_, cleanup, err := d.CreateDialer("socks5://node:1080", "test")
	if err != nil {
		t.Fatalf("CreateDialer: %v", err)
	}

	cleanup()

	if fc.closeCount.Load() == 0 {
		t.Fatal("cleanup should close the node box")
	}
}

func TestCreateDialer_NoCache(t *testing.T) {
	cfg := newFakeCfg()
	builder := &fakeBuilder{}
	d := &xrayDialer{
		cfg:        cfg,
		entry:      newEntryPoolManager(DialerDeps{}),
		boxBuilder: builder.build,
	}

	_, cleanup1, _ := d.CreateDialer("socks5://node:1080", "test-1")
	_, cleanup2, _ := d.CreateDialer("socks5://node:1080", "test-2")

	if builder.count.Load() != 2 {
		t.Fatalf("builder called %d times, want 2 (no caching)", builder.count.Load())
	}

	cleanup1()
	cleanup2()
}

func TestCreateDialer_CleanupIdempotent(t *testing.T) {
	fc := &fakeCloser{}
	d := &xrayDialer{
		cfg:   newFakeCfg(),
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return &nodeBox{box: fc, outbound: fakeOutbound{}}, nil
		},
	}

	_, cleanup, err := d.CreateDialer("socks5://node:1080", "test")
	if err != nil {
		t.Fatalf("CreateDialer: %v", err)
	}

	cleanup()
	cleanup()
}

func TestCreateDialer_BuilderError(t *testing.T) {
	cfg := newFakeCfg()
	d := &xrayDialer{
		cfg:   cfg,
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return nil, errors.New("build failed")
		},
	}

	_, _, err := d.CreateDialer("socks5://node:1080", "test")
	if err == nil {
		t.Fatal("expected error from builder, got nil")
	}
	if !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestEntryProxyAddr_EmptyByDefault(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	if addr := m.GetNextEntrySocksAddr(); addr != "" {
		t.Fatalf("expected empty addr before sync, got %q", addr)
	}
}

func TestEntryProxySync_EmptyIsOK(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	if err := m.SyncEntryPool(); err != nil {
		t.Fatalf("sync empty should succeed: %v", err)
	}
}

func TestEntryProxySync_StoppedReturnsError(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	m.stop()
	if err := m.SyncEntryPool(); err == nil {
		t.Fatal("sync after stop should return error")
	}
	if addr := m.GetNextEntrySocksAddr(); addr != "" {
		t.Fatalf("GetNextEntrySocksAddr after stop should be empty, got %q", addr)
	}
}

func TestStopAll_ClearsEntryProxy(t *testing.T) {
	fc := &fakeCloser{}
	d := &xrayDialer{
		cfg:   newFakeCfg(),
		entry: newEntryPoolManager(DialerDeps{}),
	}
	if err := d.entry.adoptForTest("socks5://entry:1080", fc, "127.0.0.1:11080"); err != nil {
		t.Fatalf("adoptForTest: %v", err)
	}
	if addr := d.entry.GetNextEntrySocksAddr(); addr == "" {
		t.Fatal("expected non-empty addr before StopAll")
	}

	d.StopAll()

	if addr := d.entry.GetNextEntrySocksAddr(); addr != "" {
		t.Fatal("socksAddr should be cleared after StopAll")
	}
	if fc.closeCount.Load() == 0 {
		t.Fatal("StopAll should close adopted entry instance")
	}
}

func TestConcurrentCreateDialer(t *testing.T) {
	cfg := newFakeCfg()
	d := &xrayDialer{
		cfg:   cfg,
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil
		},
	}

	const goroutines = 20
	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cleanup, err := d.CreateDialer("socks5://node:1080", "concurrent")
			if err != nil {
				t.Errorf("CreateDialer: %v", err)
				return
			}
			cleanup()
		}()
	}
	wg.Wait()
}

func TestTestEntryProxy_Basic(t *testing.T) {
	cfg := newFakeCfg()
	d := &xrayDialer{
		cfg:   cfg,
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil
		},
	}

	_, cleanup, err := d.TestEntryProxy("socks5://candidate:1080")
	if err != nil {
		t.Fatalf("TestEntryProxy: %v", err)
	}
	cleanup()
}

func TestCreateSession_NilDialer_EmptySecondHop_Direct(t *testing.T) {
	nc := NewNetworkClient(nil)
	sess, err := nc.CreateSession(1, "", "t")
	if err != nil {
		t.Fatalf("CreateSession with nil dialer should succeed: %v", err)
	}
	if sess == nil {
		t.Fatal("CreateSession returned nil session")
	}
	sess.Close()
}

func TestCreateDialer_SecondHopEqualsEntry_UsesLoopback(t *testing.T) {
	builderCount := atomic.Int64{}
	entryURI := "socks5://entry:1080"

	bareBox := &fakeCloser{}
	defer bareBox.Close()

	d := &xrayDialer{
		cfg:   newFakeCfg(),
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			builderCount.Add(1)
			return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil
		},
	}
	if err := d.entry.adoptForTest(entryURI, bareBox, "127.0.0.1:9999"); err != nil {
		t.Fatalf("adoptForTest: %v", err)
	}

	dialCtx, cleanup, err := d.CreateDialer(entryURI, "test")
	if err != nil {
		t.Fatalf("CreateDialer: %v", err)
	}
	if builderCount.Load() != 0 {
		t.Fatalf("builder called %d times, want 0 (self-reference should skip builder)", builderCount.Load())
	}
	if dialCtx == nil {
		t.Fatal("dialCtx should not be nil")
	}

	cleanup()
	cleanup()
}

func TestEntryProxyPool_GetNextRoundRobin(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	for i := range 3 {
		if err := m.adoptForTest("socks5://box"+strconv.Itoa(i)+":1080", &fakeCloser{}, "127.0.0.1:1000"+strconv.Itoa(i)); err != nil {
			t.Fatalf("adoptForTest: %v", err)
		}
	}

	seen := map[string]bool{}
	for range 6 {
		addr := m.GetNextEntrySocksAddr()
		if addr == "" {
			t.Fatal("GetNextEntrySocksAddr returned empty with populated pool")
		}
		seen[addr] = true
	}
	if len(seen) != 3 {
		t.Fatalf("round-robin should cover all 3 addrs, got %d: %#v", len(seen), seen)
	}
}

func TestEntryProxySync_ConcurrentEmptyDoesNotPanic(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.SyncEntryPool()
		}()
	}
	wg.Wait()
	if addr := m.GetNextEntrySocksAddr(); addr != "" {
		t.Fatalf("GetNextEntrySocksAddr() = %q, want empty", addr)
	}
}

func TestEntryProxyAdopt_ClosesOldInstantly(t *testing.T) {
	oldBox := &fakeCloser{}
	newBox := &fakeCloser{}

	m := newEntryPoolManager(DialerDeps{})
	m.mu.Lock()
	if m.instances == nil {
		m.instances = make(map[string]*entryInstance)
	}
	m.instances["socks5://old:1080"] = &entryInstance{uri: "socks5://old:1080", box: oldBox, socksAddr: "127.0.0.1:9999"}
	m.mu.Unlock()

	if err := m.adoptForTest("socks5://old:1080", newBox, "127.0.0.1:10000"); err != nil {
		t.Fatalf("adoptForTest: %v", err)
	}

	if err := oldBox.Close(); err == nil {
		t.Error("old box should have been closed by Adopt")
	}

	if addr := m.socksAddrForURI("socks5://old:1080"); addr != "127.0.0.1:10000" {
		t.Fatalf("socksAddrForURI() = %q, want 127.0.0.1:10000", addr)
	}
}

func TestStartEntryInstance_UsesEphemeralPort(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{Cache: NewIRCache()})
	inst, addr, err := m.startEntryInstance("socks5://127.0.0.1:1080")
	if err != nil {
		t.Fatalf("startEntryInstance: %v", err)
	}
	defer inst.Close()

	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addr, err)
	}
	port, _ := strconv.Atoi(portStr)
	if port <= 1024 {
		t.Fatalf("port %d <= 1024, want > 1024 (ephemeral range)", port)
	}
}

func TestEntryProxySync_ConcurrentDifferentURIs(t *testing.T) {
	m := newEntryPoolManager(DialerDeps{})
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Add(1)
		uri := "socks5://box" + strconv.Itoa(i) + ":1080"
		go func() {
			defer wg.Done()
			b := &fakeCloser{}
			if err := m.adoptForTest(uri, b, "127.0.0.1:1000"+strconv.Itoa(i)); err != nil {
				_ = b.Close()
				t.Errorf("adoptForTest: %v", err)
			}
		}()
	}
	wg.Wait()

	m.mu.RLock()
	count := len(m.instances)
	m.mu.RUnlock()
	if count != 5 {
		t.Fatalf("instances count = %d, want 5", count)
	}

	seen := map[string]bool{}
	for range 10 {
		addr := m.GetNextEntrySocksAddr()
		if addr == "" {
			t.Fatal("round-robin should not return empty")
		}
		seen[addr] = true
	}
	if len(seen) != 5 {
		t.Fatalf("round-robin should cover all 5 addrs, got %d", len(seen))
	}
}

type countingDialer struct {
	createCount atomic.Int64
}

func (d *countingDialer) CreateDialer(uri string, reqID string) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	d.createCount.Add(1)
	var dialer net.Dialer
	return dialer.DialContext, func() {}, nil
}

func (d *countingDialer) StopAll()                      {}
func (d *countingDialer) GetNextEntrySocksAddr() string { return "" }
func (d *countingDialer) Stopped() bool                 { return false }
func (d *countingDialer) SyncEntryPool() error          { return nil }
func (d *countingDialer) TestEntryProxy(uri string) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	var dialer net.Dialer
	return dialer.DialContext, func() {}, nil
}

func TestInjectSecondHop_AlwaysViaTempBox(t *testing.T) {
	dialer := &countingDialer{}
	nc := NewNetworkClient(dialer)

	sess, err := nc.CreateSession(10, "http://example.com:8080", "t")
	if err != nil {
		t.Fatalf("CreateSession with http second-hop: %v", err)
	}
	if dialer.createCount.Load() != 1 {
		t.Fatalf("CreateDialer called %d times, want 1", dialer.createCount.Load())
	}
	sess.Close()

	sess2, err := nc.CreateSession(10, "", "t2")
	if err != nil {
		t.Fatalf("CreateSession with empty second-hop: %v", err)
	}
	if dialer.createCount.Load() != 1 {
		t.Fatalf("CreateDialer called %d times, want still 1", dialer.createCount.Load())
	}
	sess2.Close()
}

func TestTestEntryProxy_IsolatedFromResident(t *testing.T) {
	residentInst, _, err := newEntryPoolManager(DialerDeps{Cache: NewIRCache()}).startEntryInstance("socks5://127.0.0.1:1080")
	if err != nil {
		t.Fatalf("create resident xray instance: %v", err)
	}
	defer residentInst.Close()

	d := &xrayDialer{
		cfg:   newFakeCfg(),
		entry: newEntryPoolManager(DialerDeps{}),
		boxBuilder: func(uri string) (*nodeBox, error) {
			return &nodeBox{box: &fakeCloser{}, outbound: fakeOutbound{}}, nil
		},
	}
	if err := d.entry.adoptForTest("socks5://resident:1080", residentInst, "127.0.0.1:9999"); err != nil {
		t.Fatalf("adoptForTest: %v", err)
	}

	originalAddr := d.entry.GetNextEntrySocksAddr()

	dialCtx, cleanup, err := d.TestEntryProxy("vless://12345678-1234-1234-1234-123456789012@127.0.0.1:443")
	if err != nil {
		t.Fatalf("TestEntryProxy: %v", err)
	}
	if dialCtx == nil {
		t.Fatal("TestEntryProxy returned nil dialCtx")
	}

	if addr := d.entry.GetNextEntrySocksAddr(); addr != originalAddr {
		t.Fatalf("resident socksAddr changed: %q -> %q", originalAddr, addr)
	}

	cleanup()

	if err := residentInst.Close(); err != nil {
		t.Fatalf("resident instance should still be alive, but Close returned: %v", err)
	}
	if err := residentInst.Close(); err == nil {
		t.Error("second Close should return error (already closed)")
	}
}

type cleanupTracker struct {
	count atomic.Int64
}

func TestCreateSession_RetryPattern_CloseRecreate(t *testing.T) {
	ct := &cleanupTracker{}
	dialer := &countingDialer{}
	nc := NewNetworkClient(dialer)

	sess, err := nc.CreateSession(10, "socks5://node:1080", "retry-test")
	if err != nil {
		t.Fatalf("first CreateSession: %v", err)
	}
	origCleanup := sess.cleanup
	sess.cleanup = func() {
		ct.count.Add(1)
		if origCleanup != nil {
			origCleanup()
		}
	}
	sess.Close()
	if ct.count.Load() != 1 {
		t.Fatalf("cleanup called %d times after first Close, want 1", ct.count.Load())
	}

	sess2, err := nc.CreateSession(10, "socks5://node:1080", "retry-test")
	if err != nil {
		t.Fatalf("second CreateSession: %v", err)
	}
	origCleanup2 := sess2.cleanup
	sess2.cleanup = func() {
		ct.count.Add(1)
		if origCleanup2 != nil {
			origCleanup2()
		}
	}
	sess2.Close()
	if ct.count.Load() != 2 {
		t.Fatalf("cleanup called %d times after both Close, want 2", ct.count.Load())
	}
}

type hangOutbound struct{}

func (hangOutbound) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	time.Sleep(2 * time.Second)
	return nil, errors.New("unreachable")
}

func TestMakeBoxDialFunc_TimeoutMarksClosed(t *testing.T) {
	fc := &fakeCloser{}
	nb := &nodeBox{
		box:      fc,
		outbound: hangOutbound{},
	}
	dial := makeBoxDialFunc(nb)

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()

	_, err := dial(ctx, "tcp", "1.2.3.4:443")
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Errorf("error should contain 'timeout', got: %v", err)
	}
	if !nb.closed.Load() {
		t.Error("expected nb.closed to be true after timeout")
	}

	_, err = dial(context.Background(), "tcp", "1.2.3.4:443")
	if err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("expected closed error on second dial, got: %v", err)
	}
	if fc.closeCount.Load() == 0 {
		t.Error("box.Close should have been called")
	}
}

func TestMakeBoxDialFunc_TimeoutIsPromptOnParentCtxCancel(t *testing.T) {
	fc := &fakeCloser{}
	nb := &nodeBox{
		box:      fc,
		outbound: hangOutbound{},
	}
	dial := makeBoxDialFunc(nb)

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()

	start := time.Now()
	_, err := dial(ctx, "tcp", "1.2.3.4:443")
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("dial 超时分支耗时 %v，超过 500ms 测试规范", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout error, got: %v", err)
	}
}

type stubConn struct {
	closed chan struct{}
	once   sync.Once
}

func newStubConn() *stubConn {
	return &stubConn{closed: make(chan struct{})}
}

func (c *stubConn) Read([]byte) (int, error)         { return 0, errors.New("closed") }
func (c *stubConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *stubConn) Close() error                     { c.once.Do(func() { close(c.closed) }); return nil }
func (c *stubConn) LocalAddr() net.Addr              { return nil }
func (c *stubConn) RemoteAddr() net.Addr             { return nil }
func (c *stubConn) SetDeadline(time.Time) error      { return nil }
func (c *stubConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(time.Time) error { return nil }

type ctxRespectingOutbound struct{ conn *stubConn }

func (o ctxRespectingOutbound) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	<-ctx.Done()
	return o.conn, nil
}

type ctxIgnoringOutbound struct{ conn *stubConn }

func (o ctxIgnoringOutbound) DialContext(_ context.Context, _, _ string) (net.Conn, error) {
	time.Sleep(200 * time.Millisecond)
	return o.conn, nil
}

func waitStubClosed(t *testing.T, conn *stubConn, msg string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-conn.closed:
			return
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Fatalf("%s (conn 未在 2s 内被关闭)", msg)
}

func TestMakeBoxDialFunc_TimeoutClosesConn_CtxRespecting(t *testing.T) {
	conn := newStubConn()
	nb := &nodeBox{
		box:      &fakeCloser{},
		outbound: ctxRespectingOutbound{conn: conn},
	}
	dial := makeBoxDialFunc(nb)

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()

	if _, err := dial(ctx, "tcp", "1.2.3.4:443"); err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	waitStubClosed(t, conn, "ctx-respecting outbound conn 应在拨号超时后由清理 goroutine 关闭")
}

func TestMakeBoxDialFunc_TimeoutClosesConn_CtxIgnoring(t *testing.T) {
	conn := newStubConn()
	nb := &nodeBox{
		box:      &fakeCloser{},
		outbound: ctxIgnoringOutbound{conn: conn},
	}
	dial := makeBoxDialFunc(nb)

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()

	if _, err := dial(ctx, "tcp", "1.2.3.4:443"); err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	waitStubClosed(t, conn, "ctx-ignoring outbound conn 应在拨号超时后由清理 goroutine 关闭")
}

func TestMakeBoxDialFunc_TimeoutReturnsError(t *testing.T) {
	nb := &nodeBox{
		box:      &fakeCloser{},
		outbound: ctxIgnoringOutbound{conn: newStubConn()},
	}
	dial := makeBoxDialFunc(nb)

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()

	_, err := dial(ctx, "tcp", "1.2.3.4:443")
	if err == nil || !strings.Contains(err.Error(), "dial timeout after") {
		t.Fatalf("error should contain 'dial timeout after', got: %v", err)
	}
}
