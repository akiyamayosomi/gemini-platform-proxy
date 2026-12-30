package transport

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/httptrace"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
)

type Header = http.Header

type Session struct {
	client              tls_client.HttpClient
	ProxyURI            string
	cleanup             func()
	rec                 HTTPLogRecorder
	reqID               string
	probeConnectTimeout time.Duration
}

// scopeOf 根据请求目标 URL 判定记录范围标记。
func (s *Session) scopeOf(url string) string {
	if s.rec == nil || !s.rec.Enabled() {
		return ""
	}
	if strings.HasPrefix(url, "https://speed.cloudflare.com/__down?") {
		return "node-speed"
	}
	if strings.Contains(url, "generate_204") {
		return "connectivity-probe"
	}
	return "other"
}

func (s *Session) Do(ctx context.Context, method, url string, header http.Header, body io.Reader) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if s.probeConnectTimeout > 0 {
		// 通过看门狗超时关闭未就绪的代理流连接。
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) { finishProbeConnect(info.Conn) },
		}))
	}
	if header != nil {
		req.Header = header
	}

	// 启用 HTTP 日志时按 scope 判定是否捕获请求与响应信息；测速与连通性探测仅记录元数据。
	rec := s.rec
	if rec != nil && rec.Enabled() {
		scope := s.scopeOf(url)
		if !shouldRecordHTTPLogScope(rec, scope) {
			return s.client.Do(req)
		}
		capture := &httpCapture{
			rec:      rec,
			ts:       time.Now().Unix(),
			reqID:    s.reqID,
			scope:    scope,
			nodeURI:  s.ProxyURI,
			finalURL: url,
			start:    time.Now(),
			bodyCap:  rec.BodyCapBytes(),
			skipBody: scope == "node-speed" || scope == "connectivity-probe",
		}
		req = capture.wrapRequest(req)
		req = capture.wrapRequestBody(req)
		resp, doErr := s.client.Do(req)
		if doErr != nil {
			// 请求失败（未得到响应）：仍记录请求侧信息与错误原因。
			recErr := capture.makeRecord(req.Header)
			recErr.ElapsedMs = time.Since(capture.start).Milliseconds()
			recErr.Error = doErr.Error()
			if capture.info.hasInfo {
				recErr.PeerIP = capture.info.peerIP
				recErr.TCPReused = capture.info.reused
			}
			rec.Record(recErr)
			return nil, doErr
		}
		lb := capture.attachResponse(resp, req.Header)
		if lb != nil {
			resp.Body = lb
		}
		return resp, nil
	}

	return s.client.Do(req)
}

const defaultMaxReadBytes = 32 << 20 // 32 MiB 默认单次响应读取硬上限

func (s *Session) DoAndRead(ctx context.Context, method, url string, header http.Header, body io.Reader) (int, []byte, error) {
	return s.DoAndReadLimited(ctx, method, url, header, body, defaultMaxReadBytes)
}

func (s *Session) DoAndReadLimited(ctx context.Context, method, url string, header http.Header, body io.Reader, maxBytes int64) (int, []byte, error) {
	resp, err := s.Do(ctx, method, url, header, body)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if maxBytes <= 0 {
		maxBytes = defaultMaxReadBytes
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, readErr := io.ReadAll(limited)
	if readErr != nil {
		return resp.StatusCode, nil, fmt.Errorf("read response body: %w", readErr)
	}
	if int64(len(data)) > maxBytes {
		return resp.StatusCode, nil, fmt.Errorf("response body exceeds limit of %d bytes", maxBytes)
	}
	return resp.StatusCode, data, nil
}

func (s *Session) Close() {
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	if s.cleanup != nil {
		s.cleanup()
	}
}

type NetworkClient struct {
	dialer ProxyDialer
	rec    HTTPLogRecorder
}

func NewNetworkClient(dialer ProxyDialer) *NetworkClient {
	return &NetworkClient{dialer: dialer, rec: nopHTTPLogRecorder{}}
}

// SetHTTPLogRecorder 设置进程级 HTTP 日志记录器（main 装配时注入一次）。
// nil 或未设置时关闭记录（空实现，零开销）。
func (c *NetworkClient) SetHTTPLogRecorder(rec HTTPLogRecorder) {
	if rec == nil {
		rec = nopHTTPLogRecorder{}
	}
	c.rec = rec
}

//nolint:gochecknoglobals
var legacyBrowserProfiles = []profiles.ClientProfile{
	profiles.Chrome_144, profiles.Chrome_146,
}

// pickProfile 返回本次会话使用的 TLS ClientHello profile：启用浏览器指纹时按当前指纹包选择，否则在默认池中随机选择。
func pickProfile() profiles.ClientProfile {
	if b := fingerprint.Active(); b != nil {
		return b.Pick()
	}
	return legacyBrowserProfiles[rand.IntN(len(legacyBrowserProfiles))]
}

// CreateSession 创建 HTTP 会话：secondHopURI 为空时经前置代理池或直连，非空时经出口代理拨号（存在前置代理时自动串联）。
func (c *NetworkClient) CreateSession(timeoutSec int, secondHopURI string, reqID string) (*Session, error) {
	return c.createSession(timeoutSec, secondHopURI, reqID, 0)
}

// CreateProbeSession 创建带独立建连超时的节点测速会话。
func (c *NetworkClient) CreateProbeSession(timeoutSec int, connectTimeout time.Duration, secondHopURI, reqID string) (*Session, error) {
	if secondHopURI == "" {
		return nil, fmt.Errorf("node probe requires an exit node URI")
	}
	return c.createSession(timeoutSec, secondHopURI, reqID, connectTimeout)
}

func (c *NetworkClient) createSession(timeoutSec int, secondHopURI, reqID string, connectTimeout time.Duration) (*Session, error) {
	prof := pickProfile()

	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(timeoutSec),
		tls_client.WithClientProfile(prof),
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
	}

	var cleanup func()
	var err error

	if secondHopURI != "" {
		opts, cleanup, err = c.injectSecondHopDialer(opts, secondHopURI, reqID, connectTimeout)
	} else {
		opts, err = c.injectEntryProxy(opts)
	}

	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}

	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	return &Session{client: client, ProxyURI: secondHopURI, cleanup: cleanup, rec: c.rec, reqID: reqID, probeConnectTimeout: connectTimeout}, nil
}

// injectEntryProxy 按轮询将会话指向前置代理池的回环 SOCKS5 地址；代理池已停止时返回错误。
func (c *NetworkClient) injectEntryProxy(opts []tls_client.HttpClientOption) ([]tls_client.HttpClientOption, error) {
	if c.dialer == nil {
		return opts, nil
	}
	if c.dialer.Stopped() {
		return nil, fmt.Errorf("entry proxy pool stopped (shutting down)")
	}
	addr := c.dialer.GetNextEntrySocksAddr()
	if addr == "" {
		return opts, nil
	}
	proxyURL := "socks5://" + addr
	return append(opts, tls_client.WithProxyUrl(proxyURL)), nil
}

// injectSecondHopDialer 配置会话通过出口节点拨号器建立连接（存在前置代理时自动经第一跳回环 SOCKS5 转发）。
func (c *NetworkClient) injectSecondHopDialer(opts []tls_client.HttpClientOption, secondHopURI string, reqID string, connectTimeout time.Duration) ([]tls_client.HttpClientOption, func(), error) {
	dialCtx, cleanup, err := c.dialer.CreateDialer(secondHopURI, reqID)
	if err != nil {
		return nil, nil, fmt.Errorf("出口节点拨号器启动失败: %w", err)
	}
	if connectTimeout > 0 {
		dialCtx = probeConnectDialer(dialCtx, connectTimeout)
	}
	opts = append(opts, tls_client.WithDialContext(dialCtx))
	return opts, cleanup, nil
}

func probeConnectDialer(dial func(context.Context, string, string) (net.Conn, error), timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		// 部分流式传输在首次读写时才完成底层握手，保持上下文存活至连接关闭。
		connectCtx, cancel := context.WithCancel(ctx)
		start := time.Now()
		timer := time.AfterFunc(timeout, cancel)
		conn, err := dial(connectCtx, network, addr)
		timer.Stop()
		if err != nil {
			cancel()
			return nil, err
		}
		return newProbeConnectConn(conn, timeout-time.Since(start), cancel), nil
	}
}
