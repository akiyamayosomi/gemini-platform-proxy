package express

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestObserveExpressExitFailure(t *testing.T) {
	var blocked, disabled, handshakes int
	s := New(Options{BlockExit: func(string) { blocked++ }, DisableExit: func(string) { disabled++ },
		RecordTLSHandshake: func(_ string, success bool) {
			if !success {
				handshakes++
			}
		}})
	node := Node{URI: "proxy"}
	req, _ := http.NewRequest("POST", Endpoint, nil)
	resp := &http.Response{Request: req, StatusCode: 403, TLS: &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{}}}}
	s.observeExitFailure(node, resp, []byte("Your client does not have permission to get URL /v1"), nil, 0)
	s.observeExitFailure(node, resp, []byte("API key has insufficient permissions"), nil, 0)
	resp.StatusCode = 502
	s.observeExitFailure(node, resp, nil, nil, 0)
	for _, err := range []error{context.DeadlineExceeded, ErrAttemptWaitTimeout, io.EOF, io.ErrUnexpectedEOF, errors.New("tool arguments incomplete")} {
		s.observeExitFailure(node, nil, nil, err, 300*time.Second)
	}
	for _, err := range []error{syscall.ECONNRESET, errors.New("read: connection reset by peer"), errors.New("tls: bad record MAC")} {
		s.observeExitFailure(node, nil, nil, err, 0)
	}
	s.observeExitFailure(node, nil, nil, errors.New("net/http: TLS handshake timeout"), 0)
	if blocked != 5 || disabled != 0 || handshakes != 1 {
		t.Fatalf("blocked=%d disabled=%d handshake failures=%d", blocked, disabled, handshakes)
	}
}

func TestTimedBadGatewayBlocksExit(t *testing.T) {
	node := Node{URI: "proxy"}
	proxyError := errors.New("proxy connection failed: unexpected status: 502 Bad Gateway")
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		blocked bool
	}{
		{"too early", 299*time.Second - time.Millisecond, false},
		{"starts window", 299 * time.Second, true},
		{"five minutes", 300 * time.Second, true},
		{"ends window", 305 * time.Second, true},
		{"too late", 305*time.Second + time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var blocked, disabled int
			s := New(Options{BlockExit: func(string) { blocked++ }, DisableExit: func(string) { disabled++ }})
			s.observeExitFailure(node, &http.Response{StatusCode: http.StatusBadGateway}, nil, nil, tc.elapsed)
			s.observeExitFailure(node, nil, nil, proxyError, tc.elapsed)
			s.ObserveUpstreamStatus(node, http.StatusBadGateway, tc.elapsed)
			s.ObserveUpstreamStatus(node, http.StatusServiceUnavailable, tc.elapsed)
			s.observeExitFailure(node, &http.Response{StatusCode: http.StatusOK}, nil, io.ErrUnexpectedEOF, tc.elapsed)
			s.observeStreamExitFailure(node, io.ErrUnexpectedEOF, tc.elapsed, true)
			s.observeStreamExitFailure(node, context.Canceled, tc.elapsed, false)
			want, wantDisabled := 0, 1
			if tc.blocked {
				want, wantDisabled = 5, 0
			}
			if blocked != want {
				t.Fatalf("blocked=%d, want %d", blocked, want)
			}
			if disabled != wantDisabled {
				t.Fatalf("temporary disables=%d, want %d", disabled, wantDisabled)
			}
		})
	}
}

func TestObserveExpressProxyUnreachableAndAcquireFailures(t *testing.T) {
	var handshakes int
	s := New(Options{
		RecordTLSHandshake: func(_ string, success bool) {
			if !success {
				handshakes++
			}
		},
	})
	defer s.Close()
	node := Node{URI: "proxy-bad"}

	// 应计入代理/握手连败的故障集合
	s.observeExitFailure(node, &http.Response{StatusCode: http.StatusProxyAuthRequired}, nil, nil, 0)
	for _, err := range []error{
		syscall.ECONNREFUSED,
		errors.New("proxyconnect tcp: authentication required"),
		errors.New("HTTP/1.1 407 Proxy Authentication Required"),
		errors.New("socks5: username/password authentication failed"),
		errors.New("timeout: no recent network activity"),
		errors.New("dial tcp 1.2.3.4:443: connect: connection refused"),
		errors.New("lookup bad.example: no such host"),
		errors.New("connect: network is unreachable"),
		errors.New("connect: no route to host"),
		errors.New("socks connect: general socks server failure"),
		errors.New("host unreachable"),
		errors.New("failed to process outbound traffic"),
		errors.New("failed to find an available destination"),
		errors.New("dial tcp 1.2.3.4:443: i/o timeout"), // resp == nil 建连阶段 i/o timeout
	} {
		s.observeExitFailure(node, nil, nil, err, 0)
	}
	wantCount := 15
	if handshakes != wantCount {
		t.Fatalf("proxy unreachable failures recorded=%d, want %d", handshakes, wantCount)
	}

	// 防误杀边界：已收到响应头（resp != nil）后的 i/o timeout、流式读体中途 i/o timeout、取消与空闲超时均不计入！
	s.observeExitFailure(node, &http.Response{StatusCode: http.StatusOK}, nil, errors.New("read tcp 1.2.3.4:443: i/o timeout"), 5*time.Second)
	s.observeStreamExitFailure(node, errors.New("read tcp 1.2.3.4:443: i/o timeout"), 5*time.Second, false)
	s.observeExitFailure(node, nil, nil, context.Canceled, 0)
	s.observeExitFailure(node, nil, nil, context.DeadlineExceeded, 0)
	s.observeExitFailure(node, nil, nil, ErrIdleTimeout, 0)
	s.observeExitFailure(node, nil, nil, ErrAttemptWaitTimeout, 0)
	if handshakes != wantCount {
		t.Fatalf("false-positive failure recorded: got %d, want %d", handshakes, wantCount)
	}

	// observeAcquireFailure：仅 errProxyInit 计入，普通错误（如 dialer == nil）不计入
	s.observeAcquireFailure(node, fmt.Errorf("%w: invalid vless uuid", errProxyInit))
	s.observeAcquireFailure(node, errors.New("express: proxy dialer unavailable"))
	if handshakes != wantCount+1 {
		t.Fatalf("acquire failure count=%d, want %d", handshakes, wantCount+1)
	}
}

type selectiveFailDialer struct {
	transport.ProxyDialer
	initFail map[string]error
	dialFail map[string]error
	closed   map[string]int
}

func (d *selectiveFailDialer) CreateDialer(uri, _ string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	if err := d.initFail[uri]; err != nil {
		return nil, nil, err
	}
	base := &net.Dialer{Timeout: 5 * time.Second}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if err := d.dialFail[uri]; err != nil {
			return nil, err
		}
		return base.DialContext(ctx, network, addr)
	}
	cleanup := func() {
		if d.closed != nil {
			d.closed[uri]++
		}
	}
	return dial, cleanup, nil
}

func TestVerifyProjectForwardsExitHealthAndEvictsSharedPool(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":429,"message":"Resource exhausted"}}`)
	}))
	defer up.Close()

	// 1. 节点 CreateDialer 报错与拨号死链连续 3 次自动触发健康隔离并从 sharedRoutes 驱逐
	disabledNodes := map[string]bool{}
	failStreaks := map[string]int{}
	dialer := &selectiveFailDialer{
		initFail: map[string]error{"bad-init": errors.New("corrupt node uri")},
		dialFail: map[string]error{"dead-hy2": errors.New("timeout: no recent network activity")},
		closed:   map[string]int{},
	}
	settings := config.DefaultExpressSettings()
	pool := NewPublicPool(Options{
		Settings:    func() config.ExpressSettings { return settings },
		Endpoint:    up.URL + "/v1/publishers/google/models/",
		Dialer:      dialer,
		ExitAllowed: func(uri string) bool { return !disabledNodes[uri] },
		RecordTLSHandshake: func(uri string, success bool) {
			if success {
				delete(failStreaks, uri)
				return
			}
			failStreaks[uri]++
			if failStreaks[uri] >= 3 {
				disabledNodes[uri] = true
			}
		},
		Nodes: func() []Node {
			var out []Node
			for _, u := range []string{"bad-init", "dead-hy2"} {
				if !disabledNodes[u] {
					out = append(out, Node{URI: u, Name: u})
				}
			}
			return out
		},
	}, filepath.Join(t.TempDir(), "probe-routes.json"))
	defer pool.Close()

	for range 3 {
		_ = pool.VerifyProject(context.Background(), "my-valid-proj", "key-1", func(int) {})
		pool.dispatch.refreshAt = time.Time{}
	}
	if !disabledNodes["bad-init"] || !disabledNodes["dead-hy2"] {
		t.Fatalf("expected both bad-init and dead-hy2 to be quarantined after 3 probes: disabled=%v streaks=%v", disabledNodes, failStreaks)
	}
	if dialer.closed["dead-hy2"] == 0 || pool.sharedRoutes.size() != 0 {
		t.Fatalf("sharedRoutes did not evict dead-hy2 on health disable: closed=%v size=%d", dialer.closed, pool.sharedRoutes.size())
	}
}
