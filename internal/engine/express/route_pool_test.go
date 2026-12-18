package express

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type countingDialer struct {
	transport.ProxyDialer
	mu           sync.Mutex
	created      []string
	closed       []string
	tcpDials     atomic.Int32
	createHook   func(uri string)
}

func (d *countingDialer) CreateDialer(uri, _ string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	if d.createHook != nil {
		d.createHook(uri)
	}
	d.mu.Lock()
	d.created = append(d.created, uri)
	d.mu.Unlock()
	base := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		d.tcpDials.Add(1)
		return base.DialContext(ctx, network, addr)
	}
	cleanup := func() {
		d.mu.Lock()
		d.closed = append(d.closed, uri)
		d.mu.Unlock()
	}
	return dial, cleanup, nil
}

func TestPublicPoolSharedTransportReusesTCPAndDialerAcrossSessions(t *testing.T) {
	var remoteAddrs sync.Map
	var uniqueConns atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, loaded := remoteAddrs.LoadOrStore(r.RemoteAddr, true); !loaded {
			uniqueConns.Add(1)
		}
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}))
	defer up.Close()

	dialer := &countingDialer{}
	settings := config.DefaultExpressSettings()
	pool := NewPublicPool(Options{
		Settings: func() config.ExpressSettings { return settings },
		Endpoint: up.URL + "/v1/publishers/google/models/",
		Dialer:   dialer,
		Nodes:    func() []Node { return []Node{{URI: "proxy-shared-a", Name: "A"}} },
	}, filepath.Join(t.TempDir(), "routes.json"))
	defer pool.Close()

	// 连续创建 5 个独立 PublicSession 并依次 Close()，验证共享 Transport 与底层 TCP 连接被真实复用。
	for i := range 5 {
		route := pool.NewRequestRoute(fmt.Sprintf("req-reuse-%d", i), "proj-reuse")
		sess := pool.NewRequestSession("proj-reuse", route)
		resp, node, err := sess.Open(context.Background(), publicReq(t, fmt.Sprintf("key-%d", i)))
		if err != nil {
			sess.Close()
			route.Close()
			t.Fatalf("session %d Open: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		sess.Close()
		route.Close()
		if node.URI != "proxy-shared-a" {
			t.Fatalf("unexpected node: %+v", node)
		}
	}

	dialer.mu.Lock()
	createdCount := len(dialer.created)
	closedBeforePoolClose := len(dialer.closed)
	dialer.mu.Unlock()

	if createdCount != 1 {
		t.Fatalf("CreateDialer called %d times across 5 sessions, want 1", createdCount)
	}
	if closedBeforePoolClose != 0 {
		t.Fatalf("healthy shared transport was closed on PublicSession.Close(): closed=%d", closedBeforePoolClose)
	}
	if got := dialer.tcpDials.Load(); got != 1 {
		t.Fatalf("expected 1 reused TCP connection across 5 sessions, got %d TCP dials", got)
	}
	if got := uniqueConns.Load(); got != 1 {
		t.Fatalf("expected upstream to observe 1 reused connection, got %d", got)
	}

	// 池停机时应立即关闭并清理共享 Transport 与 Dialer cleanup。
	pool.Close()
	dialer.mu.Lock()
	closedAfter := append([]string(nil), dialer.closed...)
	dialer.mu.Unlock()
	if len(closedAfter) != 1 || closedAfter[0] != "proxy-shared-a" {
		t.Fatalf("pool.Close() did not clean up shared dialer: %v", closedAfter)
	}
}

func TestPublicPoolEvictsSharedTransportOnExitFailure(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"candidates":[]}`)
	}))
	defer up.Close()

	dialer := &countingDialer{}
	var blockedURIs, disabledURIs []string
	settings := config.DefaultExpressSettings()
	pool := NewPublicPool(Options{
		Settings:    func() config.ExpressSettings { return settings },
		Endpoint:    up.URL + "/v1/publishers/google/models/",
		Dialer:      dialer,
		BlockExit:   func(uri string) { blockedURIs = append(blockedURIs, uri) },
		DisableExit: func(uri string) { disabledURIs = append(disabledURIs, uri) },
		Nodes:       func() []Node { return []Node{{URI: "node-flaky", Name: "Flaky"}} },
	}, filepath.Join(t.TempDir(), "routes.json"))
	defer pool.Close()

	route1 := pool.NewRequestRoute("req-flaky-1", "proj-flaky")
	sess1 := pool.NewRequestSession("proj-flaky", route1)
	resp, node, err := sess1.Open(context.Background(), publicReq(t, "k1"))
	if err != nil {
		sess1.Close()
		route1.Close()
		t.Fatalf("sess1 Open: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	// 模拟 DisableExit（QuarantineExit）故障，必须立即关闭并驱逐共享 Transport。
	sess1.QuarantineExit(node)
	sess1.Close()
	route1.Close()

	dialer.mu.Lock()
	closed1 := append([]string(nil), dialer.closed...)
	dialer.mu.Unlock()
	if len(disabledURIs) != 1 || len(closed1) != 1 || closed1[0] != "node-flaky" {
		t.Fatalf("QuarantineExit did not evict shared transport: disabled=%v closed=%v", disabledURIs, closed1)
	}
	if pool.sharedRoutes.size() != 0 {
		t.Fatalf("shared route pool still holds evicted node: size=%d", pool.sharedRoutes.size())
	}

	// 下一次会话应重建新的 Transport；触发 BlockExit（502 五分钟窗）同样立即驱逐。
	route2 := pool.NewRequestRoute("req-flaky-2", "proj-flaky")
	sess2 := pool.NewRequestSession("proj-flaky", route2)
	resp2, node2, err := sess2.Open(context.Background(), publicReq(t, "k2"))
	if err != nil {
		sess2.Close()
		route2.Close()
		t.Fatalf("sess2 Open: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()
	sess2.ObserveUpstreamStatus(node2, http.StatusBadGateway, 300*time.Second)
	sess2.Close()
	route2.Close()

	dialer.mu.Lock()
	createdAll := len(dialer.created)
	closedAll := len(dialer.closed)
	dialer.mu.Unlock()
	if len(blockedURIs) != 1 || createdAll != 2 || closedAll != 2 {
		t.Fatalf("BlockExit did not evict recreated transport: blocked=%v created=%d closed=%d", blockedURIs, createdAll, closedAll)
	}
}

func TestRoutePoolSingleflightDoesNotBlockOtherURIs(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	var slowStarts atomic.Int32

	dialer := &countingDialer{
		createHook: func(uri string) {
			if uri == "slow-node" {
				if slowStarts.Add(1) == 1 {
					close(slowStarted)
				}
				<-releaseSlow
			}
		},
	}
	rp := newRoutePool(8)
	defer rp.close()

	var wg sync.WaitGroup
	results := make([]*route, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = rp.acquire(Node{URI: "slow-node", Name: "Slow"}, false, dialer)
		}(i)
	}

	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slow-node CreateDialer did not start")
	}

	// 在 slow-node 阻塞于 CreateDialer 期间，另一个不同 URI 必须无阻塞立即完成建连！
	fastDone := make(chan error, 1)
	go func() {
		r, err := rp.acquire(Node{URI: "fast-node", Name: "Fast"}, false, dialer)
		if err == nil {
			rp.release(r)
		}
		fastDone <- err
	}()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatalf("fast-node acquire failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseSlow)
		t.Fatal("slow-node CreateDialer blocked unrelated fast-node acquire")
	}

	close(releaseSlow)
	wg.Wait()

	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("slow-node[%d] error: %v", i, errs[i])
		}
		rp.release(results[i])
	}
	if results[0].shared != results[1].shared {
		t.Fatal("concurrent callers for same URI did not share singleflight pooledRoute")
	}
	if got := slowStarts.Load(); got != 1 {
		t.Fatalf("CreateDialer for slow-node called %d times, want 1 (singleflight)", got)
	}
}

func TestRoutePoolLRUEvictionAndCloseWhileInflight(t *testing.T) {
	dialer := &countingDialer{}
	rp := newRoutePool(2)

	// 依次访问 a, b，再刷新 a 使 b 成为最旧空闲项，再插入 c -> b 应被 LRU 淘汰关闭。
	ra, err := rp.acquire(Node{URI: "a"}, false, dialer)
	if err != nil {
		t.Fatal(err)
	}
	rp.release(ra)
	rb, err := rp.acquire(Node{URI: "b"}, false, dialer)
	if err != nil {
		t.Fatal(err)
	}
	rp.release(rb)
	ra2, err := rp.acquire(Node{URI: "a"}, false, dialer)
	if err != nil {
		t.Fatal(err)
	}
	// 保持 ra2 在途不释放，同时引入 c 和 d：b 先被淘汰，c/d 超过上限但 a 仍在途不被踢，直到释放后清理。
	rc, err := rp.acquire(Node{URI: "c"}, false, dialer)
	if err != nil {
		t.Fatal(err)
	}
	rp.release(rc)

	dialer.mu.Lock()
	closedAfterC := append([]string(nil), dialer.closed...)
	dialer.mu.Unlock()
	if len(closedAfterC) != 1 || closedAfterC[0] != "b" {
		t.Fatalf("expected LRU eviction of b, got closed=%v", closedAfterC)
	}
	if rp.size() != 2 {
		t.Fatalf("expected pool size 2, got %d", rp.size())
	}
	rp.release(ra2)
	rp.close()

	// 验证在 CreateDialer 进行期间调用 rp.close() 不会泄漏 cleanup。
	started := make(chan struct{})
	proceed := make(chan struct{})
	d2 := &countingDialer{
		createHook: func(uri string) {
			close(started)
			<-proceed
		},
	}
	rp2 := newRoutePool(4)
	errCh := make(chan error, 1)
	go func() {
		_, err := rp2.acquire(Node{URI: "closing-node"}, false, d2)
		errCh <- err
	}()
	<-started
	rp2.close()
	close(proceed)
	if err := <-errCh; err == nil {
		t.Fatal("expected error when pool closes during CreateDialer")
	}
	d2.mu.Lock()
	leakedClosed := append([]string(nil), d2.closed...)
	d2.mu.Unlock()
	if len(leakedClosed) != 1 || leakedClosed[0] != "closing-node" {
		t.Fatalf("dialer cleanup leaked when pool closed inflight: closed=%v", leakedClosed)
	}
}

func TestServiceResultSkipsNodesFetchOnNonRotatingPaths(t *testing.T) {
	var nodesCalls atomic.Int32
	settings := config.DefaultExpressSettings()
	settings.Enabled = true
	settings.SwitchAfter429 = 3

	s := New(Options{
		DefaultAPIKey: "test-key",
		Settings:      func() config.ExpressSettings { return settings },
		Dialer:   &testDialer{},
		Nodes: func() []Node {
			nodesCalls.Add(1)
			return []Node{{URI: "n1", Name: "N1"}, {URI: "n2", Name: "N2"}}
		},
	})
	defer s.Close()

	r, id, gen, err := s.acquire("proj-lazy-nodes", Node{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.release(r)
	req := managedRequest(t, "proj-lazy-nodes", "generateContent")

	// 重置计数，检验后续 result() 调用是否按需拉取节点列表。
	nodesCalls.Store(0)

	// 1. HTTP 200 成功路径：不得调用 s.nodes()。
	s.result(req, id, gen, r.node, req.Path, 1, 200, nil, "", false)
	if got := nodesCalls.Load(); got != 0 {
		t.Fatalf("HTTP 200 path unexpectedly called Nodes() %d times", got)
	}

	// 2. 连续 429 但未达阈值（streak=1, 2 < 3）：不得调用 s.nodes()。
	s.result(req, id, gen, r.node, req.Path, 2, 429, nil, "quota", false)
	s.result(req, id, gen, r.node, req.Path, 3, 429, nil, "quota", false)
	if got := nodesCalls.Load(); got != 0 {
		t.Fatalf("sub-threshold 429 path unexpectedly called Nodes() %d times", got)
	}

	// 3. 第 3 次 429 达到阈值：按需调用 Nodes() 恰好 1 次并切换到 N2。
	s.result(req, id, gen, r.node, req.Path, 4, 429, nil, "quota", false)
	if got := nodesCalls.Load(); got != 1 {
		t.Fatalf("threshold 429 path expected 1 Nodes() call, got %d", got)
	}
	if p := findProject(t, s, "proj-lazy-nodes"); p.NodeName != "N2" {
		t.Fatalf("expected rotation to N2, got %+v", p)
	}
}

func TestPublicPoolDirectModeSharesTransportAcrossSessions(t *testing.T) {
	var remoteAddrs sync.Map
	var uniqueConns atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, loaded := remoteAddrs.LoadOrStore(r.RemoteAddr, true); !loaded {
			uniqueConns.Add(1)
		}
		_, _ = fmt.Fprint(w, `{"candidates":[]}`)
	}))
	defer up.Close()

	dialer := &testDialer{fail: true}
	settings := config.DefaultExpressSettings()
	pool := NewPublicPool(Options{
		Direct:   true,
		Settings: func() config.ExpressSettings { return settings },
		Endpoint: up.URL + "/v1/publishers/google/models/",
		Dialer:   dialer,
		Nodes:    func() []Node { return []Node{{URI: directNodeURI, Name: "直连"}} },
	}, filepath.Join(t.TempDir(), "direct-routes.json"))
	defer pool.Close()

	for i := range 3 {
		route := pool.NewRequestRoute(fmt.Sprintf("req-direct-%d", i), "proj-direct")
		sess := pool.NewRequestSession("proj-direct", route)
		resp, _, err := sess.Open(context.Background(), publicReq(t, fmt.Sprintf("dk-%d", i)))
		if err != nil {
			sess.Close()
			route.Close()
			t.Fatalf("direct session %d Open: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		sess.Close()
		route.Close()
	}
	if len(dialer.created) != 0 {
		t.Fatalf("direct mode must not invoke proxy dialer: %v", dialer.created)
	}
	if got := uniqueConns.Load(); got != 1 {
		t.Fatalf("direct mode expected 1 reused TCP connection across 3 sessions, got %d", got)
	}
}

func TestAttemptLogRedactsVX1Bundle(t *testing.T) {
	bundle := "vx1.TopSecretBundlePayload_9876543210"
	summary := errorSummary(401, []byte(`{"error":{"message":"invalid credential `+bundle+`"}}`), nil, "")
	if strings.Contains(summary, bundle) || strings.Contains(summary, "vx1.") {
		t.Fatalf("errorSummary leaked vx1 bundle: %q", summary)
	}
	if !strings.Contains(summary, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in summary: %q", summary)
	}
}
