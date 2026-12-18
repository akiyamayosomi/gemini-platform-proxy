package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// startSelfSignedHTTPSConnectProxy 启动带自签证书与 Basic 认证校验的本地回环 HTTPS CONNECT 正向代理。
func startSelfSignedHTTPSConnectProxy(t *testing.T, wantUser, wantPass string) (port int, pinHex string, stop func()) {
	t.Helper()
	certPEM, keyPEM, certPin := generateTestCertPEMAndPin(t)
	keyPair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatalf("load x509 keypair: %v", err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	tlsLn := tls.NewListener(rawLn, &tls.Config{
		Certificates: []tls.Certificate{keyPair},
		NextProtos:   []string{"http/1.1"},
	})

	expectedAuth := ""
	if wantPass != "" {
		expectedAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := tlsLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
					return
				}
				if expectedAuth != "" && req.Header.Get("Proxy-Authorization") != expectedAuth {
					_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
					return
				}
				upConn, err := net.DialTimeout("tcp", req.Host, 3*time.Second)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer func() { _ = upConn.Close() }()

				if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
					return
				}
				_ = c.SetDeadline(time.Time{})

				done := make(chan struct{})
				go func() {
					_, _ = io.Copy(upConn, br)
					_ = upConn.Close()
					close(done)
				}()
				_, _ = io.Copy(c, upConn)
				_ = c.Close()
				<-done
			}(conn)
		}
	}()

	listenPort := rawLn.Addr().(*net.TCPAddr).Port
	return listenPort, certPin, func() {
		_ = tlsLn.Close()
		wg.Wait()
	}
}

// TestRescue1_NativeSelfSignedHTTPSAndSingBoxDirectDial 验证救活 1：
// 自签证书 HTTPS 正向代理（https://?insecure=1、https://?pcs=...、sing-box:// type="http" tls.insecure=true）
// 以及两跳前置 SOCKS5 + sing-box:// HTTP/SOCKS5 直通拨号全部 100% 连通。
func TestRescue1_NativeSelfSignedHTTPSAndSingBoxDirectDial(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "https-connect-rescued")
	}))
	defer target.Close()

	proxyPort, pinHex, stopProxy := startSelfSignedHTTPSConnectProxy(t, "proxyuser", "proxypass")
	defer stopProxy()

	sbHTTPSJSON, err := json.Marshal(map[string]any{
		"type":        "http",
		"tag":         "sb-selfsigned-https",
		"server":      "127.0.0.1",
		"server_port": proxyPort,
		"username":    "proxyuser",
		"password":    "proxypass",
		"tls": map[string]any{
			"enabled":     true,
			"server_name": "untrusted-selfsigned.invalid",
			"insecure":    true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sbHTTPSNode, err := ParseNativeOutbound(sbHTTPSJSON)
	if err != nil {
		t.Fatalf("ParseNativeOutbound https: %v", err)
	}

	cases := []struct {
		name string
		uri  string
	}{
		{
			name: "https_uri_insecure",
			uri:  fmt.Sprintf("https://proxyuser:proxypass@127.0.0.1:%d?insecure=1&sni=untrusted.invalid#https-insec", proxyPort),
		},
		{
			name: "singbox_uri_https_insecure",
			uri:  sbHTTPSNode.RawURI,
		},
		{
			name: "https_uri_pinned_sha256",
			uri:  fmt.Sprintf("https://proxyuser:proxypass@127.0.0.1:%d?pcs=%s#https-pcs", proxyPort, pinHex),
		},
	}

	dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dialer.StopAll()
	nc := NewNetworkClient(dialer)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := nc.CreateProbeSession(5, 500*time.Millisecond, tc.uri, tc.name)
			if err != nil {
				t.Fatalf("CreateProbeSession(%s): %v", tc.name, err)
			}
			defer sess.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
			if err != nil || status != 200 || string(body) != "https-connect-rescued" {
				t.Fatalf("%s failed: status=%d err=%v body=%q", tc.name, status, err, body)
			}
		})
	}

	// 验证错误 pcs 指纹会被严格拒绝
	badPin := strings.Repeat("00", 32)
	badURI := fmt.Sprintf("https://proxyuser:proxypass@127.0.0.1:%d?pcs=%s", proxyPort, badPin)
	badSess, err := nc.CreateProbeSession(3, 300*time.Millisecond, badURI, "bad-pcs")
	if err != nil {
		t.Fatal(err)
	}
	defer badSess.Close()
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelBad()
	if _, _, err := badSess.DoAndRead(ctxBad, "GET", target.URL, nil, nil); err == nil {
		t.Fatal("expected mismatched pinnedPeerCertSha256 to fail TLS verification")
	}

	// 验证两跳链式（Entry SOCKS5 -> sing-box:// 自签 HTTPS 节点）同样走通 dialNodeRawTCP
	var entryHitCount atomic.Int64
	entryCleaner, entrySocksAddr, err := startNativeSOCKS5Loopback(outboundDialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		entryHitCount.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = entryCleaner.Close() }()

	chainedDialer := newXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer chainedDialer.StopAll()
	if err := chainedDialer.entry.adoptForTest("socks5://127.0.0.1:9999", &fakeCloser{}, entrySocksAddr); err != nil {
		t.Fatal(err)
	}
	chainedSess, err := NewNetworkClient(chainedDialer).CreateProbeSession(5, 500*time.Millisecond, sbHTTPSNode.RawURI, "chained-sb-https")
	if err != nil {
		t.Fatal(err)
	}
	defer chainedSess.Close()
	ctxChain, cancelChain := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelChain()
	status, body, err := chainedSess.DoAndRead(ctxChain, "GET", target.URL, nil, nil)
	if err != nil || status != 200 || string(body) != "https-connect-rescued" {
		t.Fatalf("chained sing-box https failed: status=%d err=%v body=%q", status, err, body)
	}
	if entryHitCount.Load() == 0 {
		t.Fatal("expected chained native HTTPS outbound to traverse entry SOCKS5 proxy")
	}
}

type outboundDialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f outboundDialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// TestRescue2_AutoTOFUCertPinForInsecureVLESSTrojanAndHysteria2 验证救活 2：
// 客户端仅传 allowInsecure=1 / insecure=1（不传 pcs），自动通过 TCP TLS 与 UDP QUIC (含 Salamander)
// 提取对端证书 SHA-256 指纹喂给 Xray v26 的 pinnedPeerCertSha256，100% 握手连通。
func TestRescue2_AutoTOFUCertPinForInsecureVLESSTrojanAndHysteria2(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tofu-pin-ok")
	}))
	defer target.Close()

	certPEM, keyPEM, wantPin := generateTestCertPEMAndPin(t)
	const uuid = "33333333-4444-5555-6666-777777777777"

	// 1. 自签证书 Xray VLESS + TLS (TCP) 服务端
	vlessPort := allocLoopbackTCPPort(t)
	stopVLESS := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     vlessPort,
			"protocol": "vless",
			"settings": map[string]any{
				"clients":    []map[string]any{{"id": uuid}},
				"decryption": "none",
			},
			"streamSettings": map[string]any{
				"network":  "tcp",
				"security": "tls",
				"tlsSettings": map[string]any{
					"certificates": []map[string]any{{
						"certificate": []string{certPEM},
						"key":         []string{keyPEM},
					}},
				},
			},
		}},
	})
	defer stopVLESS()

	// 2. 自签证书 Xray Hysteria2 QUIC 服务端（普通 QUIC + Salamander QUIC）
	hy2Port := allocLoopbackUDPPort(t)
	stopHy2 := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     hy2Port,
			"protocol": "hysteria",
			"settings": map[string]any{
				"version": 2,
				"clients": []map[string]any{{"auth": "hy2-tofu-secret"}},
			},
			"streamSettings": map[string]any{
				"network":  "hysteria",
				"security": "tls",
				"tlsSettings": map[string]any{
					"alpn": []string{"h3"},
					"certificates": []map[string]any{{
						"certificate": []string{certPEM},
						"key":         []string{keyPEM},
					}},
				},
				"hysteriaSettings": map[string]any{"version": 2},
			},
		}},
	})
	defer stopHy2()

	hy2SalaPort := allocLoopbackUDPPort(t)
	stopHy2Sala := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     hy2SalaPort,
			"protocol": "hysteria",
			"settings": map[string]any{
				"version": 2,
				"clients": []map[string]any{{"auth": "hy2-sala-secret"}},
			},
			"streamSettings": map[string]any{
				"network":  "hysteria",
				"security": "tls",
				"tlsSettings": map[string]any{
					"alpn": []string{"h3"},
					"certificates": []map[string]any{{
						"certificate": []string{certPEM},
						"key":         []string{keyPEM},
					}},
				},
				"hysteriaSettings": map[string]any{"version": 2},
				"finalmask": map[string]any{
					"udp": []map[string]any{{
						"type":     "salamander",
						"settings": map[string]any{"password": "sala-obfs-password"},
					}},
				},
			},
		}},
	})
	defer stopHy2Sala()

	// 故意传入与证书 SAN ("localhost") 完全不匹配的 sni=mismatch.example.com，且不传 pcs，仅传 insecure=1 / allowInsecure=1！
	vlessInsecureURI := fmt.Sprintf("vless://%s@127.0.0.1:%d?security=tls&sni=mismatch.example.com&allowInsecure=1&vcn=mismatch.example.com#vless-tofu", uuid, vlessPort)
	hy2InsecureURI := fmt.Sprintf("hy2://hy2-tofu-secret@127.0.0.1:%d?sni=mismatch.example.com&insecure=1#hy2-tofu", hy2Port)
	hy2SalaInsecureURI := fmt.Sprintf("hysteria2://hy2-sala-secret@127.0.0.1:%d?sni=mismatch.example.com&insecure=1&obfs=salamander&obfs-password=sala-obfs-password#hy2-sala-tofu", hy2SalaPort)

	dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dialer.StopAll()
	nc := NewNetworkClient(dialer)

	for _, tc := range []struct {
		name string
		uri  string
	}{
		{"vless_tls_insecure", vlessInsecureURI},
		{"hy2_quic_insecure", hy2InsecureURI},
		{"hy2_quic_salamander_insecure", hy2SalaInsecureURI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 验证 CreateProbeSession (newSecondHopBoxForRoute)
			sess, err := nc.CreateProbeSession(5, 500*time.Millisecond, tc.uri, tc.name)
			if err != nil {
				t.Fatalf("CreateProbeSession(%s): %v", tc.name, err)
			}
			defer sess.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
			if err != nil || status != 200 || string(body) != "tofu-pin-ok" {
				t.Fatalf("%s failed: status=%d err=%v body=%q", tc.name, status, err, body)
			}

			// 验证 TestEntryProxy 入口同样注入了 TOFU 指纹
			testDial, cleanup, err := dialer.TestEntryProxy(tc.uri)
			if err != nil {
				t.Fatalf("TestEntryProxy(%s): %v", tc.name, err)
			}
			defer cleanup()
			conn, err := testDial(ctx, "tcp", strings.TrimPrefix(target.URL, "http://"))
			if err != nil {
				t.Fatalf("TestEntryProxy dial(%s): %v", tc.name, err)
			}
			_ = conn.Close()
		})
	}

	// 验证缓存内已记录提取到的真实 64 位小写 hex 指纹
	cachedPin, ok := insecureCertPinCache.get(certPinCacheKey{
		proto:  "quic",
		server: "127.0.0.1",
		port:   hy2Port,
		sni:    "mismatch.example.com",
		alpn:   "h3",
	})
	if !ok || cachedPin != wantPin {
		t.Fatalf("expected cached QUIC cert pin %q, got ok=%v pin=%q", wantPin, ok, cachedPin)
	}
}

// TestRescue3_PlainPublicIPVlessBypassesXrayProhibitionAndRestoresTarget 验证救活 3：
// 明文无 TLS VLESS 配置为公网字面量 IP（如 8.8.8.8）或公网域名时，
// 通过 plainTargetPlaceholderDomain 成功加载 *core.Instance（不触发 Xray v26 拦截错误），
// 并在 chainedXraySystemDialer.Dial 中精准还原回原始公网地址完成端到端通信！
func TestRescue3_PlainPublicIPVlessBypassesXrayProhibitionAndRestoresTarget(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "plain-public-vless-ok")
	}))
	defer target.Close()

	// 在本地启动一个真实的明文 VLESS+WS 服务端
	vlessPort := allocLoopbackTCPPort(t)
	const uuid = "44444444-5555-6666-7777-888888888888"
	var seenHostHeader atomic.Value
	wsBackend := http.Server{}
	_ = wsBackend
	stopVLESS := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     vlessPort,
			"protocol": "vless",
			"settings": map[string]any{
				"clients":    []map[string]any{{"id": uuid}},
				"decryption": "none",
			},
			"streamSettings": map[string]any{
				"network":    "ws",
				"wsSettings": map[string]any{"path": "/plain-ws"},
			},
		}},
	})
	defer stopVLESS()

	// 1. 直接验证单跳公网 IP 明文 VLESS 构建并加载 *core.Instance 100% 成功（不报 "vless without TLS ... is prohibited"）
	publicIPURI := fmt.Sprintf("vless://%s@8.8.8.8:%d?type=ws&path=%%2Fplain-ws#public-plain-vless", uuid, vlessPort)
	dDirect := newXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dDirect.StopAll()
	nb, err := dDirect.newSecondHopBoxForRoute(publicIPURI, "", outboundPolicy{})
	if err != nil {
		t.Fatalf("expected plain public IP VLESS to load *core.Instance without prohibition error, got: %v", err)
	}
	closeNodeBox(nb)

	// 2. 通过本地拦截前置 SOCKS5 验证 chainedXraySystemDialer.Dial 确实把 plain-ip-target.internal 还原成了 "8.8.8.8:<vlessPort>"，
	// 并将连接重定向至本地 127.0.0.1:<vlessPort> 的真实 Xray VLESS 服务端跑通完整 HTTP 请求！
	entryCleaner, entrySocksAddr, err := startNativeSOCKS5Loopback(outboundDialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		seenHostHeader.Store(addr)
		wantDest := net.JoinHostPort("8.8.8.8", strconv.Itoa(vlessPort))
		if addr != wantDest {
			return nil, fmt.Errorf("expected restored public IP target %q, got %q", wantDest, addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(vlessPort)))
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = entryCleaner.Close() }()

	dChained := newXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dChained.StopAll()
	if err := dChained.entry.adoptForTest("socks5://127.0.0.1:9998", &fakeCloser{}, entrySocksAddr); err != nil {
		t.Fatal(err)
	}

	sess, err := NewNetworkClient(dChained).CreateProbeSession(5, 500*time.Millisecond, publicIPURI, "plain-vless-e2e")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
	if err != nil || status != 200 || string(body) != "plain-public-vless-ok" {
		t.Fatalf("plain public IP VLESS end-to-end failed: status=%d err=%v body=%q", status, err, body)
	}
	if got, _ := seenHostHeader.Load().(string); got != net.JoinHostPort("8.8.8.8", strconv.Itoa(vlessPort)) {
		t.Fatalf("system dialer destination mismatch: %q", got)
	}
}

// mockAnyTLSServerStats 统计本地合规 AnyTLS v2 测试服务端观测到的协议行为。
type mockAnyTLSServerStats struct {
	tlsConnections    atomic.Int64
	streamsOpened     atomic.Int64
	heartResponses    atomic.Int64
	wasteFramesSeen   atomic.Int64
	settingsValidated atomic.Int64
	lastPaddingMD5    atomic.Value
}

// startMockAnyTLSv2Server 启动一个严格校验 AnyTLS v2 协议规范的本地回环 TLS 服务端：
//   - 校验首包 [32B sha256(password)] + [2B pad0Len] + [pad0Len bytes of 0]
//   - 校验 cmdSettings ("v=2", "padding-md5=...")，回复 cmdServerSettings + cmdHeartRequest
//   - 可选下发自定义 cmdUpdatePaddingScheme
//   - 解析每个 Stream 的 cmdSYN + cmdPSH(SOCKS5 target addr)，回复 cmdSYNACK，真实连接目标服务双向转发
func startMockAnyTLSv2Server(t *testing.T, password string, customScheme []byte) (port int, stats *mockAnyTLSServerStats, stop func()) {
	t.Helper()
	certPEM, keyPEM, _ := generateTestCertPEMAndPin(t)
	keyPair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatal(err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(rawLn, &tls.Config{
		Certificates: []tls.Certificate{keyPair},
	})

	wantPassHash := sha256.Sum256([]byte(password))
	st := &mockAnyTLSServerStats{}
	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()
		for {
			conn, err := tlsLn.Accept()
			if err != nil {
				return
			}
			st.tlsConnections.Add(1)
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() { _ = c.Close() }()
				serveMockAnyTLSSession(c, wantPassHash, customScheme, st)
			}(conn)
		}
	}()

	return rawLn.Addr().(*net.TCPAddr).Port, st, func() {
		_ = tlsLn.Close()
		wg.Wait()
	}
}

func serveMockAnyTLSSession(conn net.Conn, wantPassHash [32]byte, customScheme []byte, stats *mockAnyTLSServerStats) {
	br := bufio.NewReaderSize(conn, 32*1024)

	// 1. 严格校验 Packet 0: [32B sha256(password)] + [2B pad0Len] + [pad0Zeros]
	var authHdr [34]byte
	if _, err := io.ReadFull(br, authHdr[:]); err != nil {
		return
	}
	if !bytes.Equal(authHdr[:32], wantPassHash[:]) {
		return
	}
	pad0Len := int(binary.BigEndian.Uint16(authHdr[32:34]))
	if pad0Len > 0 {
		padZeros := make([]byte, pad0Len)
		if _, err := io.ReadFull(br, padZeros); err != nil {
			return
		}
		for _, b := range padZeros {
			if b != 0 {
				return
			}
		}
	}

	var writeMu sync.Mutex
	sendFrame := func(cmd uint8, streamID uint32, data []byte) error {
		frame := appendAnyTLSFrame(make([]byte, 0, anytlsHeaderSize+len(data)), cmd, streamID, data)
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeFullConn(conn, frame)
	}

	type serverStream struct {
		id         uint32
		addrParsed bool
		addrBuf    []byte
		upConn     net.Conn
		closed     atomic.Bool
	}
	var streamsMu sync.Mutex
	streams := make(map[uint32]*serverStream)
	defer func() {
		streamsMu.Lock()
		for _, ss := range streams {
			if ss.upConn != nil {
				_ = ss.upConn.Close()
			}
		}
		streamsMu.Unlock()
	}()

	settingsSeen := false
	var hdr [anytlsHeaderSize]byte
	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		cmd := hdr[0]
		streamID := binary.BigEndian.Uint32(hdr[1:5])
		dataLen := int(binary.BigEndian.Uint16(hdr[5:7]))
		var data []byte
		if dataLen > 0 {
			data = make([]byte, dataLen)
			if _, err := io.ReadFull(br, data); err != nil {
				return
			}
		}

		switch cmd {
		case cmdWaste:
			stats.wasteFramesSeen.Add(1)

		case cmdSettings:
			if streamID != 0 {
				_ = sendFrame(cmdAlert, 0, []byte("settings must use streamId 0"))
				return
			}
			kv := make(map[string]string)
			for line := range strings.SplitSeq(string(data), "\n") {
				if k, v, ok := strings.Cut(line, "="); ok {
					kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
			if kv["v"] != "2" || kv["padding-md5"] == "" {
				_ = sendFrame(cmdAlert, 0, []byte("invalid client settings"))
				return
			}
			settingsSeen = true
			stats.settingsValidated.Add(1)
			stats.lastPaddingMD5.Store(kv["padding-md5"])

			_ = sendFrame(cmdServerSettings, 0, []byte("v=2"))
			_ = sendFrame(cmdHeartRequest, 0, nil)
			if len(customScheme) > 0 {
				customMD5 := md5.Sum(customScheme)
				if kv["padding-md5"] != hex.EncodeToString(customMD5[:]) {
					_ = sendFrame(cmdUpdatePaddingScheme, 0, customScheme)
				}
			}

		case cmdHeartResponse:
			stats.heartResponses.Add(1)

		case cmdSYN:
			if !settingsSeen {
				_ = sendFrame(cmdAlert, 0, []byte("cmdSYN before cmdSettings"))
				return
			}
			stats.streamsOpened.Add(1)
			streamsMu.Lock()
			streams[streamID] = &serverStream{id: streamID}
			streamsMu.Unlock()

		case cmdPSH:
			streamsMu.Lock()
			ss := streams[streamID]
			streamsMu.Unlock()
			if ss == nil {
				continue
			}
			if !ss.addrParsed {
				ss.addrBuf = append(ss.addrBuf, data...)
				targetAddr, rest, ok, parseErr := consumeSOCKS5Addr(ss.addrBuf)
				if parseErr != nil {
					_ = sendFrame(cmdSYNACK, streamID, []byte(parseErr.Error()))
					continue
				}
				if !ok {
					continue
				}
				ss.addrParsed = true
				ss.addrBuf = nil

				upConn, dialErr := net.DialTimeout("tcp", targetAddr, 3*time.Second)
				if dialErr != nil {
					_ = sendFrame(cmdSYNACK, streamID, []byte(dialErr.Error()))
					streamsMu.Lock()
					delete(streams, streamID)
					streamsMu.Unlock()
					continue
				}
				ss.upConn = upConn
				_ = sendFrame(cmdSYNACK, streamID, nil)
				if len(rest) > 0 {
					_, _ = upConn.Write(rest)
				}
				go func(st *serverStream) {
					buf := make([]byte, 16*1024)
					for {
						n, rErr := st.upConn.Read(buf)
						if n > 0 {
							if wErr := sendFrame(cmdPSH, st.id, buf[:n]); wErr != nil {
								return
							}
						}
						if rErr != nil {
							if st.closed.CompareAndSwap(false, true) {
								_ = sendFrame(cmdFIN, st.id, nil)
							}
							return
						}
					}
				}(ss)
			} else if ss.upConn != nil {
				_, _ = ss.upConn.Write(data)
			}

		case cmdFIN:
			streamsMu.Lock()
			ss := streams[streamID]
			delete(streams, streamID)
			streamsMu.Unlock()
			if ss != nil {
				ss.closed.Store(true)
				if ss.upConn != nil {
					_ = ss.upConn.Close()
				}
			}
		}
	}
}

func consumeSOCKS5Addr(buf []byte) (addr string, rest []byte, complete bool, err error) {
	if len(buf) < 1 {
		return "", nil, false, nil
	}
	switch buf[0] {
	case 0x01:
		if len(buf) < 7 {
			return "", nil, false, nil
		}
		ip := net.IP(buf[1:5]).String()
		port := int(binary.BigEndian.Uint16(buf[5:7]))
		return net.JoinHostPort(ip, strconv.Itoa(port)), buf[7:], true, nil
	case 0x03:
		if len(buf) < 2 {
			return "", nil, false, nil
		}
		dlen := int(buf[1])
		if len(buf) < 2+dlen+2 {
			return "", nil, false, nil
		}
		host := string(buf[2 : 2+dlen])
		port := int(binary.BigEndian.Uint16(buf[2+dlen : 4+dlen]))
		return net.JoinHostPort(host, strconv.Itoa(port)), buf[4+dlen:], true, nil
	case 0x04:
		if len(buf) < 19 {
			return "", nil, false, nil
		}
		ip := net.IP(buf[1:17]).String()
		port := int(binary.BigEndian.Uint16(buf[17:19]))
		return net.JoinHostPort(ip, strconv.Itoa(port)), buf[19:], true, nil
	default:
		return "", nil, false, fmt.Errorf("unknown atyp %d", buf[0])
	}
}

// TestRescue4_AnyTLSv2ProtocolSessionReuseAndSingBoxCompat 验证救活 4：
// 纯 Go 标准库/uTLS 实现的 AnyTLS v2 协议完整通过认证、默认 PaddingScheme MD5、cmdWaste 填充、
// 心跳应答、cmdUpdatePaddingScheme 动态更新、单 TLS Session 多流复用以及 sing-box:// 双向收发！
func TestRescue4_AnyTLSv2ProtocolSessionReuseAndSingBoxCompat(t *testing.T) {
	largePayload := strings.Repeat("AnyTLS-v2-Payload-Block-", 3000) // ~72KB 验证多帧分片读写
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = io.WriteString(w, largePayload)
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "echo:"+string(bodyBytes))
	}))
	defer target.Close()

	customScheme := []byte("stop=4\n0=20-20\n1=120-200\n2=200-300\n3=200-300")
	srvPort, stats, stopSrv := startMockAnyTLSv2Server(t, "anytls-secret-pw", customScheme)
	defer stopSrv()

	anyURI := fmt.Sprintf("anytls://anytls-secret-pw@127.0.0.1:%d?insecure=1&sni=localhost#anytls-uri", srvPort)
	anyUTLSURI := fmt.Sprintf("anytls://anytls-secret-pw@127.0.0.1:%d?insecure=1&sni=localhost&fp=chrome#anytls-utls", srvPort)

	sbAnyJSON, err := json.Marshal(map[string]any{
		"type":        "anytls",
		"tag":         "sb-anytls",
		"server":      "127.0.0.1",
		"server_port": srvPort,
		"password":    "anytls-secret-pw",
		"tls": map[string]any{
			"enabled":     true,
			"server_name": "localhost",
			"insecure":    true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sbAnyNode, err := ParseNativeOutbound(sbAnyJSON)
	if err != nil {
		t.Fatalf("ParseNativeOutbound anytls: %v", err)
	}

	// 验证 anytls:// 与 sing-box:// type="anytls" 的 OutboundOptionsIdentity 跨格式一致
	parsedURI, err := ParseURI(anyURI)
	if err != nil {
		t.Fatal(err)
	}
	idA, okA := OutboundOptionsIdentity(parsedURI)
	idB, okB := OutboundOptionsIdentity(sbAnyNode)
	if !okA || !okB || idA != idB {
		t.Fatalf("OutboundOptionsIdentity mismatch between anytls:// and sing-box://: (%q,%v) vs (%q,%v)", idA, okA, idB, okB)
	}

	dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dialer.StopAll()
	nc := NewNetworkClient(dialer)

	// 1. 验证同一 anytls:// 节点连续发起 3 次独立会话请求，底层严格复用同一个 TLS Session！
	for i := range 3 {
		sess, err := nc.CreateProbeSession(5, 500*time.Millisecond, anyURI, fmt.Sprintf("any-seq-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		msg := fmt.Sprintf("hello-%d", i)
		status, body, err := sess.DoAndRead(ctx, "POST", target.URL, nil, strings.NewReader(msg))
		cancel()
		sess.Close()
		if err != nil || status != 200 || string(body) != "echo:"+msg {
			t.Fatalf("anytls request %d failed: status=%d err=%v body=%q", i, status, err, body)
		}
	}

	if gotConns := stats.tlsConnections.Load(); gotConns != 1 {
		t.Fatalf("expected AnyTLS session reuse (1 TLS connection for 3 sequential streams), got %d", gotConns)
	}
	if gotStreams := stats.streamsOpened.Load(); gotStreams < 3 {
		t.Fatalf("expected >= 3 streams on reused AnyTLS session, got %d", gotStreams)
	}
	if stats.wasteFramesSeen.Load() == 0 {
		t.Fatal("expected AnyTLS padding scheme to emit cmdWaste frames")
	}
	if stats.settingsValidated.Load() != 1 {
		t.Fatalf("expected 1 cmdSettings validated, got %d", stats.settingsValidated.Load())
	}

	// 等待一小会儿确保异步心跳响应抵达服务端
	deadline := time.Now().Add(time.Second)
	for stats.heartResponses.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stats.heartResponses.Load() == 0 {
		t.Fatal("expected client to respond to cmdHeartRequest with cmdHeartResponse")
	}

	// 2. 验证 sing-box:// type="anytls" 大载荷双向分帧传输 + uTLS 指纹路径连通
	for _, tc := range []struct {
		name string
		uri  string
	}{
		{"singbox_anytls_large", sbAnyNode.RawURI},
		{"anytls_utls_chrome", anyUTLSURI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := nc.CreateProbeSession(5, 500*time.Millisecond, tc.uri, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			status, body, err := sess.DoAndRead(ctx, "GET", target.URL+"/large", nil, nil)
			if err != nil || status != 200 || string(body) != largePayload {
				t.Fatalf("%s failed: status=%d err=%v len=%d(want %d)", tc.name, status, err, len(body), len(largePayload))
			}
		})
	}

	// 3. 验证单 AnyTLS Session 上 10 路并发 Stream 零竞态同时收发 + 动态 PaddingScheme 更新生效
	var concWG sync.WaitGroup
	for i := range 10 {
		concWG.Add(1)
		go func(idx int) {
			defer concWG.Done()
			sess, err := nc.CreateProbeSession(5, 500*time.Millisecond, anyURI, fmt.Sprintf("conc-%d", idx))
			if err != nil {
				t.Errorf("concurrent CreateProbeSession %d: %v", idx, err)
				return
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			wantMsg := fmt.Sprintf("parallel-%d", idx)
			status, body, err := sess.DoAndRead(ctx, "POST", target.URL, nil, strings.NewReader(wantMsg))
			if err != nil || status != 200 || string(body) != "echo:"+wantMsg {
				t.Errorf("concurrent stream %d failed: status=%d err=%v body=%q", idx, status, err, body)
			}
		}(i)
	}
	concWG.Wait()
}

func TestRescue_CertPinLRUCapacityAndPlainDomainHostPreservation(t *testing.T) {
	// 1. 验证 certPinLRU 容量上限淘汰最久未使用条目
	lru := newCertPinLRU(3)
	for i := range 5 {
		lru.put(certPinCacheKey{proto: "tcp", server: "127.0.0.1", port: 1000 + i}, fmt.Sprintf("pin-%d", i))
	}
	if _, ok := lru.get(certPinCacheKey{proto: "tcp", server: "127.0.0.1", port: 1000}); ok {
		t.Fatal("expected oldest entry 1000 to be evicted")
	}
	if _, ok := lru.get(certPinCacheKey{proto: "tcp", server: "127.0.0.1", port: 1001}); ok {
		t.Fatal("expected second oldest entry 1001 to be evicted")
	}
	for i := 2; i < 5; i++ {
		if got, ok := lru.get(certPinCacheKey{proto: "tcp", server: "127.0.0.1", port: 1000 + i}); !ok || got != fmt.Sprintf("pin-%d", i) {
			t.Fatalf("expected entry %d retained, got ok=%v val=%q", 1000+i, ok, got)
		}
	}

	// 2. 验证公网域名无 TLS 明文 VLESS+WS 保留原始 Host 头并成功加载 *core.Instance
	n, err := ParseURI("vless://11111111-2222-3333-4444-555555555555@cf-edge.public-domain.com:80?type=ws&path=%2Fcdn")
	if err != nil {
		t.Fatal(err)
	}
	ob, err := buildOutboundFromNode(n)
	if err != nil {
		t.Fatal(err)
	}
	orig := applyPlainTargetPlaceholder(&ob)
	if orig != "cf-edge.public-domain.com" {
		t.Fatalf("expected orig address cf-edge.public-domain.com, got %q", orig)
	}
	if ob.StreamSettings == nil || ob.StreamSettings.WSSettings == nil || ob.StreamSettings.WSSettings.Host != "cf-edge.public-domain.com" {
		t.Fatalf("expected WS Host preserved before placeholder swap, got %+v", ob.StreamSettings)
	}
	inst, err := newXrayInstanceFromConfig(xrayConfig{
		Log:       &xrayLogConfig{LogLevel: "none"},
		Outbounds: []xrayOutboundConfig{ob},
	}, instanceDialMeta{plainTargetIP: orig})
	if err != nil {
		t.Fatalf("expected plain domain VLESS to load into Xray core without prohibition error: %v", err)
	}
	_ = inst.Close()
}
