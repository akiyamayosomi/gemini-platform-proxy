package express

import (
	"container/list"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	stdhttptrace "net/http/httptrace"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	fhttptrace "github.com/bogdanfinn/fhttp/httptrace"
	tls_client "github.com/bogdanfinn/tls-client"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

const (
	DirectNodeURI           = "express-race://direct"
	directNodeURI           = DirectNodeURI
	defaultMaxRoutePoolSize = 256
)

var errServiceClosed = errors.New("express: service closed")
var errProxyInit = errors.New("express: initialize proxy")

type idleConnCloser interface {
	CloseIdleConnections()
}

type pooledRoute struct {
	cacheKey   string
	nodeURI    string
	tlsProfile string
	client     *http.Client
	idleCloser idleConnCloser
	cleanup    func()

	// 以下字段受所属 routePool.mu 保护。
	refs    int
	evicted bool
	lruElem *list.Element
}

// route 是单次请求对共享 pooledRoute 的租约视图：node 归本次调用独占，client 指向共享连接池。
type route struct {
	node   Node
	client *http.Client
	shared *pooledRoute
}

type inflightDial struct {
	done    chan struct{}
	err     error
	evicted bool
}

// routePool 按出口节点 URI 与传输模式共享复用出站连接池与代理 Dialer，
// 支持 per-key 单飞建连（锁外 CreateDialer）、引用计数保护、故障驱逐与 LRU 容量上限。
type routePool struct {
	mu       sync.Mutex
	routes   map[string]*pooledRoute
	inflight map[string]*inflightDial
	lru      *list.List
	maxSize  int
	closed   bool
}

func newRoutePool(maxSize int) *routePool {
	if maxSize <= 0 {
		maxSize = defaultMaxRoutePoolSize
	}
	return &routePool{
		routes:   make(map[string]*pooledRoute),
		inflight: make(map[string]*inflightDial),
		lru:      list.New(),
		maxSize:  maxSize,
	}
}

func newRouteTransport(dial func(context.Context, string, string) (net.Conn, error), insecureSkipVerify bool) *http.Transport {
	return &http.Transport{
		DialContext:         dial,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureSkipVerify}, //nolint:gosec // Loopback self-check only when insecureSkipVerify=true
		DisableCompression:  true,
	}
}

type utlsRoundTripper struct {
	client tls_client.HttpClient
}

func newUTLSRoundTripper(dial func(context.Context, string, string) (net.Conn, error), profileName string, insecureSkipVerify bool) (*utlsRoundTripper, error) {
	opts := []tls_client.HttpClientOption{
		tls_client.WithClientProfile(fingerprint.ProfileByName(profileName)),
		tls_client.WithDisableHttp3(),
		tls_client.WithNotFollowRedirects(),
		tls_client.WithTimeoutSeconds(3600),
		tls_client.WithDialContext(dial),
	}
	if insecureSkipVerify {
		opts = append(opts, tls_client.WithInsecureSkipVerify())
	}
	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, err
	}
	return &utlsRoundTripper{client: client}, nil
}

func (u *utlsRoundTripper) CloseIdleConnections() {
	if u != nil && u.client != nil {
		u.client.CloseIdleConnections()
	}
}

type cancelWatchBody struct {
	io.ReadCloser
	stopCancel func() bool
	once       sync.Once
}

func (b *cancelWatchBody) Close() error {
	b.once.Do(func() {
		if b.stopCancel != nil {
			b.stopCancel()
		}
	})
	return b.ReadCloser.Close()
}

func (u *utlsRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	var body io.Reader = req.Body
	freq, err := fhttp.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), body)
	if err != nil {
		return nil, err
	}
	freq.ContentLength = req.ContentLength
	if req.GetBody != nil {
		freq.GetBody = req.GetBody
	}
	fhdr := make(fhttp.Header, len(req.Header)+2)
	headerOrder := make([]string, 0, len(req.Header))
	for _, preferred := range []string{
		"X-Goog-Api-Key", "X-Server-Timeout", "Content-Length",
		"Sec-CH-UA", "Sec-CH-UA-Mobile", "Sec-CH-UA-Platform",
		"User-Agent", "Content-Type", "Content-Encoding", "Accept",
		"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest",
		"Accept-Encoding", "Accept-Language",
		"X-Vertex-AI-LLM-Request-Type", "X-Vertex-AI-LLM-Shared-Request-Type",
	} {
		canon := http.CanonicalHeaderKey(preferred)
		if vv, ok := req.Header[canon]; ok && len(vv) > 0 {
			lower := strings.ToLower(canon)
			fhdr[canon] = append([]string(nil), vv...)
			headerOrder = append(headerOrder, lower)
		}
	}
	for k, vv := range req.Header {
		if _, already := fhdr[k]; already {
			continue
		}
		fhdr[k] = append([]string(nil), vv...)
		headerOrder = append(headerOrder, strings.ToLower(k))
	}
	fhdr[fhttp.PHeaderOrderKey] = []string{":method", ":authority", ":scheme", ":path"}
	fhdr[fhttp.HeaderOrderKey] = headerOrder
	freq.Header = fhdr

	if stdTrace := stdhttptrace.ContextClientTrace(req.Context()); stdTrace != nil {
		freq = freq.WithContext(fhttptrace.WithClientTrace(freq.Context(), &fhttptrace.ClientTrace{
			GotConn: func(info fhttptrace.GotConnInfo) {
				if stdTrace.GotConn != nil {
					stdTrace.GotConn(stdhttptrace.GotConnInfo{
						Conn:     info.Conn,
						Reused:   info.Reused,
						WasIdle:  info.WasIdle,
						IdleTime: info.IdleTime,
					})
				}
			},
			WroteRequest: func(info fhttptrace.WroteRequestInfo) {
				if stdTrace.WroteRequest != nil {
					stdTrace.WroteRequest(stdhttptrace.WroteRequestInfo{Err: info.Err})
				}
			},
		}))
	}

	fresp, doErr := u.client.Do(freq)
	if doErr != nil {
		if cause := context.Cause(req.Context()); cause != nil {
			return nil, cause
		}
		return nil, doErr
	}

	respHdr := make(http.Header, len(fresp.Header))
	for k, vv := range fresp.Header {
		respHdr[http.CanonicalHeaderKey(k)] = append([]string(nil), vv...)
	}
	var stdTLS *tls.ConnectionState
	if fresp.TLS != nil {
		stdTLS = &tls.ConnectionState{
			Version:            fresp.TLS.Version,
			HandshakeComplete:  fresp.TLS.HandshakeComplete,
			CipherSuite:        fresp.TLS.CipherSuite,
			NegotiatedProtocol: fresp.TLS.NegotiatedProtocol,
			ServerName:         fresp.TLS.ServerName,
		}
	}
	stopCancel := context.AfterFunc(req.Context(), func() {
		_ = fresp.Body.Close()
	})
	wrappedBody := &cancelWatchBody{
		ReadCloser: fresp.Body,
		stopCancel: stopCancel,
	}
	if fresp.Uncompressed {
		respHdr.Del("Content-Encoding")
		respHdr.Del("Content-Length")
	}
	return &http.Response{
		Status:        fresp.Status,
		StatusCode:    fresp.StatusCode,
		Proto:         fresp.Proto,
		ProtoMajor:    fresp.ProtoMajor,
		ProtoMinor:    fresp.ProtoMinor,
		Header:        respHdr,
		Body:          wrappedBody,
		ContentLength: fresp.ContentLength,
		Uncompressed:  fresp.Uncompressed,
		Request:       req,
		TLS:           stdTLS,
	}, nil
}

func routeCacheKey(baseURI, tlsProfile string, insecureSkipVerify bool) string {
	key := baseURI
	if tlsProfile != "" {
		key += "#utls:" + tlsProfile
	}
	if insecureSkipVerify {
		key += "#insecure"
	}
	return key
}

func (rp *routePool) acquire(node Node, direct bool, dialer transport.ProxyDialer) (*route, error) {
	return rp.acquireWithMode(node, direct, dialer, "", false)
}

func (rp *routePool) acquireWithMode(node Node, direct bool, dialer transport.ProxyDialer, tlsProfile string, insecureSkipVerify bool) (*route, error) {
	baseURI := node.URI
	if direct {
		baseURI = directNodeURI
	}
	key := routeCacheKey(baseURI, tlsProfile, insecureSkipVerify)
	for {
		var staleProfiles []*pooledRoute
		rp.mu.Lock()
		if rp.closed {
			rp.mu.Unlock()
			return nil, errServiceClosed
		}
		staleProfiles = rp.collectStaleProfileRoutesLocked(baseURI, key)
		if r := rp.routes[key]; r != nil {
			r.refs++
			if r.lruElem != nil {
				rp.lru.MoveToFront(r.lruElem)
			}
			rp.mu.Unlock()
			for _, st := range staleProfiles {
				closePooledRoute(st)
			}
			return &route{node: node, client: r.client, shared: r}, nil
		}
		if call := rp.inflight[key]; call != nil {
			rp.mu.Unlock()
			for _, st := range staleProfiles {
				closePooledRoute(st)
			}
			<-call.done
			if call.err != nil {
				return &route{node: node}, call.err
			}
			continue
		}
		if !direct && dialer == nil {
			rp.mu.Unlock()
			for _, st := range staleProfiles {
				closePooledRoute(st)
			}
			return &route{node: node}, errors.New("express: proxy dialer unavailable")
		}
		call := &inflightDial{done: make(chan struct{})}
		rp.inflight[key] = call
		rp.mu.Unlock()
		for _, st := range staleProfiles {
			closePooledRoute(st)
		}

		var dial func(context.Context, string, string) (net.Conn, error)
		var cleanup func()
		var err error
		if direct {
			dial = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		} else {
			dial, cleanup, err = dialer.CreateDialer(node.URI, "express")
		}
		if err != nil {
			call.err = fmt.Errorf("%w: %w", errProxyInit, err)
			rp.mu.Lock()
			delete(rp.inflight, key)
			rp.mu.Unlock()
			close(call.done)
			return &route{node: node}, call.err
		}

		var rt http.RoundTripper
		var closer idleConnCloser
		if tlsProfile != "" {
			utlsRT, utlsErr := newUTLSRoundTripper(dial, tlsProfile, insecureSkipVerify)
			if utlsErr != nil {
				if cleanup != nil {
					cleanup()
				}
				call.err = fmt.Errorf("express: initialize browser uTLS client: %w", utlsErr)
				rp.mu.Lock()
				delete(rp.inflight, key)
				rp.mu.Unlock()
				close(call.done)
				return &route{node: node}, call.err
			}
			rt = utlsRT
			closer = utlsRT
		} else {
			tr := newRouteTransport(dial, insecureSkipVerify)
			rt = tr
			closer = tr
		}

		r := &pooledRoute{
			cacheKey:   key,
			nodeURI:    baseURI,
			tlsProfile: tlsProfile,
			idleCloser: closer,
			cleanup:    cleanup,
			client: &http.Client{
				Transport:     rt,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
			refs: 1,
		}

		var toClose []*pooledRoute
		rp.mu.Lock()
		delete(rp.inflight, key)
		if rp.closed {
			call.err = errServiceClosed
			rp.mu.Unlock()
			close(call.done)
			closePooledRoute(r)
			return nil, errServiceClosed
		}
		if call.evicted {
			r.evicted = true
		} else {
			r.lruElem = rp.lru.PushFront(key)
			rp.routes[key] = r
			toClose = rp.evictOverflowLocked()
		}
		rp.mu.Unlock()
		close(call.done)
		for _, stale := range toClose {
			closePooledRoute(stale)
		}
		return &route{node: node, client: r.client, shared: r}, nil
	}
}

// collectStaleProfileRoutesLocked 回收同一节点下非当前活跃配置且引用计数为零的空闲连接。
func (rp *routePool) collectStaleProfileRoutesLocked(baseURI, activeKey string) []*pooledRoute {
	var stale []*pooledRoute
	for _, r := range rp.routes {
		if r.nodeURI == baseURI && r.cacheKey != activeKey && r.refs == 0 {
			rp.unlinkLocked(r)
			r.evicted = true
			stale = append(stale, r)
		}
	}
	return stale
}

func (rp *routePool) release(r *route) {
	if rp == nil || r == nil || r.shared == nil {
		return
	}
	pr := r.shared
	var toClose []*pooledRoute
	rp.mu.Lock()
	if pr.refs > 0 {
		pr.refs--
	}
	if pr.refs == 0 {
		if pr.evicted || rp.closed {
			if rp.routes[pr.cacheKey] == pr {
				rp.unlinkLocked(pr)
			}
			toClose = append(toClose, pr)
		} else if len(rp.routes) > rp.maxSize {
			toClose = rp.evictOverflowLocked()
		}
	}
	rp.mu.Unlock()
	for _, stale := range toClose {
		closePooledRoute(stale)
	}
}

// evict 立即将故障节点从共享池移出（覆盖标准路由与所有 uTLS 路由）。
func (rp *routePool) evict(uri string) {
	rp.evictNode(uri)
}

// evictNode 立即将指定节点 URI 关联的全部连接从共享池移出。
func (rp *routePool) evictNode(uri string) {
	if rp == nil || uri == "" {
		return
	}
	var toClose []*pooledRoute
	rp.mu.Lock()
	for k, call := range rp.inflight {
		if k == uri || strings.HasPrefix(k, uri+"#") {
			call.evicted = true
		}
	}
	for _, r := range rp.routes {
		if r.nodeURI == uri || r.cacheKey == uri {
			rp.unlinkLocked(r)
			r.evicted = true
			if r.refs == 0 {
				toClose = append(toClose, r)
			}
		}
	}
	rp.mu.Unlock()
	for _, r := range toClose {
		closePooledRoute(r)
	}
}

// evictIfIdle 仅在目标节点当前无在途引用时将其移出并关闭。
func (rp *routePool) evictIfIdle(uri string) {
	if rp == nil || uri == "" {
		return
	}
	var toClose []*pooledRoute
	rp.mu.Lock()
	for _, r := range rp.routes {
		if (r.nodeURI == uri || r.cacheKey == uri) && r.refs == 0 {
			rp.unlinkLocked(r)
			r.evicted = true
			toClose = append(toClose, r)
		}
	}
	rp.mu.Unlock()
	for _, r := range toClose {
		closePooledRoute(r)
	}
}

// close 关闭整个连接池：立即销毁全部空闲节点连接，并标记活跃节点在归还后自动销毁。
func (rp *routePool) close() {
	if rp == nil {
		return
	}
	var toClose []*pooledRoute
	rp.mu.Lock()
	rp.closed = true
	for k, r := range rp.routes {
		rp.unlinkLocked(r)
		r.evicted = true
		if r.refs == 0 {
			toClose = append(toClose, r)
		}
		delete(rp.routes, k)
	}
	rp.mu.Unlock()
	for _, r := range toClose {
		closePooledRoute(r)
	}
}

func (rp *routePool) size() int {
	if rp == nil {
		return 0
	}
	rp.mu.Lock()
	defer rp.mu.Unlock()
	return len(rp.routes)
}

func (rp *routePool) unlinkLocked(r *pooledRoute) {
	delete(rp.routes, r.cacheKey)
	if r.lruElem != nil {
		rp.lru.Remove(r.lruElem)
		r.lruElem = nil
	}
}

func (rp *routePool) evictOverflowLocked() []*pooledRoute {
	if len(rp.routes) <= rp.maxSize {
		return nil
	}
	var toClose []*pooledRoute
	for elem := rp.lru.Back(); elem != nil && len(rp.routes) > rp.maxSize; {
		prev := elem.Prev()
		key := elem.Value.(string)
		if r := rp.routes[key]; r != nil && r.refs == 0 {
			rp.unlinkLocked(r)
			r.evicted = true
			toClose = append(toClose, r)
		}
		elem = prev
	}
	return toClose
}
