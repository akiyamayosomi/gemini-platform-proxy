package transport

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"

	core "github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
)

func startLocalXrayServer(t *testing.T, serverCfg map[string]any) func() {
	t.Helper()
	if serverCfg["log"] == nil {
		serverCfg["log"] = map[string]any{"loglevel": "none"}
	}
	if serverCfg["outbounds"] == nil {
		serverCfg["outbounds"] = []map[string]any{{
			"tag":      "direct",
			"protocol": "freedom",
			"settings": map[string]any{
				"finalRules": []map[string]any{{"action": "allow"}},
			},
		}}
	}
	raw, err := json.Marshal(serverCfg)
	if err != nil {
		t.Fatalf("marshal server config: %v", err)
	}
	pbCfg, err := serial.LoadJSONConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("load server config: %v\njson=%s", err, raw)
	}
	xrayCoreInitMu.Lock()
	inst, err := core.New(pbCfg)
	xrayCoreInitMu.Unlock()
	if err != nil {
		t.Fatalf("server core.New: %v", err)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		t.Fatalf("server core.Start: %v", err)
	}
	return func() { _ = inst.Close() }
}

func allocLoopbackTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func allocLoopbackUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
}

func generateTestCertPEMAndPin(t *testing.T) (certPEM, keyPEM, sha256Hex string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	sum := sha256.Sum256(der)
	return string(certBytes), string(keyBytes), hex.EncodeToString(sum[:])
}

func startProbeVLESSServer(t *testing.T, kind string) (string, func()) {
	t.Helper()
	port := allocLoopbackTCPPort(t)
	const uuid = "11111111-2222-3333-4444-555555555555"

	var stream map[string]any
	var query string
	switch kind {
	case "ws":
		stream = map[string]any{"network": "ws", "wsSettings": map[string]any{"path": "/probe"}}
		query = "type=ws&path=%2Fprobe"
	case "grpc":
		stream = map[string]any{"network": "grpc", "grpcSettings": map[string]any{"serviceName": "probe"}}
		query = "type=grpc&serviceName=probe"
	case "xhttp":
		stream = map[string]any{"network": "xhttp", "xhttpSettings": map[string]any{"path": "/xprobe"}}
		query = "type=xhttp&path=%2Fxprobe"
	default:
		t.Fatalf("unsupported vless test kind %q", kind)
	}

	stop := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"tag":      "vless-in",
			"listen":   "127.0.0.1",
			"port":     port,
			"protocol": "vless",
			"settings": map[string]any{
				"clients":    []map[string]any{{"id": uuid}},
				"decryption": "none",
			},
			"streamSettings": stream,
		}},
	})
	return fmt.Sprintf("vless://%s@127.0.0.1:%d?%s", uuid, port, query), stop
}

func TestProbeRealXrayVLESSWebsocketGRPCAndXHTTP(t *testing.T) {
	for _, kind := range []string{"ws", "grpc", "xhttp"} {
		t.Run(kind, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(120 * time.Millisecond)
				_, _ = io.WriteString(w, "token-"+kind)
			}))
			defer target.Close()

			uri, stop := startProbeVLESSServer(t, kind)
			defer stop()

			dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
			defer dialer.StopAll()

			sess, err := NewNetworkClient(dialer).CreateProbeSession(5, 800*time.Millisecond, uri, "probe-"+kind)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for range 2 {
				status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
				if err != nil || status != 200 || string(body) != "token-"+kind {
					t.Fatalf("real xray %s probe failed: status=%d err=%v body=%q", kind, status, err, body)
				}
			}
		})
	}
}

func TestRealXrayAllProtocolsEndToEnd(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "xray-ok")
	}))
	defer target.Close()

	certPEM, keyPEM, pinHex := generateTestCertPEMAndPin(t)
	const uuid = "22222222-3333-4444-5555-666666666666"

	// 1. VMess + WS
	vmessPort := allocLoopbackTCPPort(t)
	stopVMess := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     vmessPort,
			"protocol": "vmess",
			"settings": map[string]any{"clients": []map[string]any{{"id": uuid}}},
			"streamSettings": map[string]any{
				"network":    "ws",
				"wsSettings": map[string]any{"path": "/vmess"},
			},
		}},
	})
	defer stopVMess()
	vmessPayload, _ := json.Marshal(map[string]any{
		"v": "2", "ps": "vmess-e2e", "add": "127.0.0.1", "port": vmessPort,
		"id": uuid, "aid": 0, "net": "ws", "path": "/vmess",
	})
	vmessURI := "vmess://" + base64.StdEncoding.EncodeToString(vmessPayload)

	// 2. Trojan + TLS 1.3 (pinned certificate SHA-256)
	trojanPort := allocLoopbackTCPPort(t)
	stopTrojan := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     trojanPort,
			"protocol": "trojan",
			"settings": map[string]any{"clients": []map[string]any{{"password": "trojan-secret"}}},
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
	defer stopTrojan()
	trojanURI := fmt.Sprintf("trojan://trojan-secret@127.0.0.1:%d?sni=localhost&pcs=%s#trojan-e2e", trojanPort, pinHex)

	// 3. Shadowsocks AEAD & Shadowsocks 2022
	ssPort := allocLoopbackTCPPort(t)
	stopSS := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     ssPort,
			"protocol": "shadowsocks",
			"settings": map[string]any{
				"method":   "aes-256-gcm",
				"password": "ss-password-123",
				"network":  "tcp,udp",
			},
		}},
	})
	defer stopSS()
	ssURI := fmt.Sprintf("ss://aes-256-gcm:ss-password-123@127.0.0.1:%d#ss-e2e", ssPort)

	ss2022Key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	ss2022Port := allocLoopbackTCPPort(t)
	stopSS2022 := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     ss2022Port,
			"protocol": "shadowsocks",
			"settings": map[string]any{
				"method":   "2022-blake3-aes-128-gcm",
				"password": ss2022Key,
				"network":  "tcp,udp",
			},
		}},
	})
	defer stopSS2022()
	ss2022Cred := base64.StdEncoding.EncodeToString([]byte("2022-blake3-aes-128-gcm:" + ss2022Key))
	ss2022URI := fmt.Sprintf("ss://%s@127.0.0.1:%d#ss2022-e2e", ss2022Cred, ss2022Port)

	// 4. Hysteria2 + QUIC/TLS + Salamander
	hy2Port := allocLoopbackUDPPort(t)
	stopHy2 := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     hy2Port,
			"protocol": "hysteria",
			"settings": map[string]any{
				"version": 2,
				"clients": []map[string]any{{"auth": "hy2-pass"}},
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
						"settings": map[string]any{"password": "sala-secret"},
					}},
				},
			},
		}},
	})
	defer stopHy2()
	hy2URI := fmt.Sprintf("hy2://hy2-pass@127.0.0.1:%d?sni=localhost&pcs=%s&obfs=salamander&obfs-password=sala-secret#hy2-e2e", hy2Port, pinHex)

	// 5. Authenticated SOCKS5 & HTTP fast-path
	socksPort := allocLoopbackTCPPort(t)
	stopSocks := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     socksPort,
			"protocol": "socks",
			"settings": map[string]any{
				"auth":     "password",
				"accounts": []map[string]any{{"user": "su", "pass": "sp"}},
				"udp":      true,
				"ip":       "127.0.0.1",
			},
		}},
	})
	defer stopSocks()
	socksURI := fmt.Sprintf("socks5://su:sp@127.0.0.1:%d#socks-e2e", socksPort)

	httpPort := allocLoopbackTCPPort(t)
	stopHTTP := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     httpPort,
			"protocol": "http",
			"settings": map[string]any{
				"accounts": []map[string]any{{"user": "hu", "pass": "hp"}},
			},
		}},
	})
	defer stopHTTP()
	httpURI := fmt.Sprintf("http://hu:hp@127.0.0.1:%d#http-e2e", httpPort)

	cases := []struct {
		name string
		uri  string
	}{
		{"vmess-ws", vmessURI},
		{"trojan-tls", trojanURI},
		{"shadowsocks-aead", ssURI},
		{"shadowsocks-2022", ss2022URI},
		{"hysteria2-salamander", hy2URI},
		{"socks5-auth-fastpath", socksURI},
		{"http-auth-fastpath", httpURI},
	}

	dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dialer.StopAll()
	netClient := NewNetworkClient(dialer)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := netClient.CreateSession(5, tc.uri, "e2e-"+tc.name)
			if err != nil {
				t.Fatalf("CreateSession(%s): %v", tc.name, err)
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
			if err != nil || status != 200 || string(body) != "xray-ok" {
				t.Fatalf("%s failed: status=%d err=%v body=%q", tc.name, status, err, body)
			}
		})
	}
}

type staticEntrySource struct {
	nodes []entrypool.Node
}

func (s staticEntrySource) SelectableNodes() []entrypool.Node {
	return s.nodes
}

func startCountingTCPRelay(t *testing.T, upstreamAddr string, counter *atomic.Int64) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			counter.Add(1)
			go func(clientConn net.Conn) {
				defer clientConn.Close()
				upConn, err := net.DialTimeout("tcp", upstreamAddr, 3*time.Second)
				if err != nil {
					return
				}
				defer upConn.Close()
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(upConn, clientConn); done <- struct{}{} }()
				go func() { _, _ = io.Copy(clientConn, upConn); done <- struct{}{} }()
				<-done
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestTwoHopChainedProxyAndOutboundCacheReuseAndEviction(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "two-hop-ok")
	}))
	defer target.Close()

	// 第一跳服务端：真实 Xray Shadowsocks 入站 + TCP 计数中继
	entryBackendPort := allocLoopbackTCPPort(t)
	stopEntryServer := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     entryBackendPort,
			"protocol": "shadowsocks",
			"settings": map[string]any{
				"method":   "chacha20-ietf-poly1305",
				"password": "entry-password",
				"network":  "tcp,udp",
			},
		}},
	})
	defer stopEntryServer()

	var entryHits atomic.Int64
	entryRelayAddr, stopEntryRelay := startCountingTCPRelay(t, fmt.Sprintf("127.0.0.1:%d", entryBackendPort), &entryHits)
	defer stopEntryRelay()
	entryURI := "ss://chacha20-ietf-poly1305:entry-password@" + entryRelayAddr + "#entry-1"

	// 第二跳服务端：真实 Xray VLESS + XHTTP 入站 + TCP 计数中继
	exitBackendPort := allocLoopbackTCPPort(t)
	const exitUUID = "33333333-4444-5555-6666-777777777777"
	stopExitServer := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     exitBackendPort,
			"protocol": "vless",
			"settings": map[string]any{
				"clients":    []map[string]any{{"id": exitUUID}},
				"decryption": "none",
			},
			"streamSettings": map[string]any{
				"network":       "xhttp",
				"xhttpSettings": map[string]any{"path": "/hop2"},
			},
		}},
	})
	defer stopExitServer()

	var exitHits atomic.Int64
	exitRelayAddr, stopExitRelay := startCountingTCPRelay(t, fmt.Sprintf("127.0.0.1:%d", exitBackendPort), &exitHits)
	defer stopExitRelay()
	exitURI := fmt.Sprintf("vless://%s@%s?type=xhttp&path=%%2Fhop2#exit-1", exitUUID, exitRelayAddr)

	irCache := NewIRCache()
	d := newXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{
		Cache:   irCache,
		Entries: staticEntrySource{nodes: []entrypool.Node{{RawURI: entryURI}}},
	})
	defer d.StopAll()

	if err := d.SyncEntryPool(); err != nil {
		t.Fatalf("SyncEntryPool: %v", err)
	}
	if gotAddr := d.GetNextEntrySocksAddr(); gotAddr == "" {
		t.Fatal("expected active entry SOCKS5 loopback address after SyncEntryPool")
	}

	netClient := NewNetworkClient(d)
	for i := range 2 {
		sess, err := netClient.CreateSession(5, exitURI, fmt.Sprintf("chain-%d", i))
		if err != nil {
			t.Fatalf("CreateSession %d: %v", i, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
		cancel()
		sess.Close()
		if err != nil || status != 200 || string(body) != "two-hop-ok" {
			t.Fatalf("two-hop request %d failed: status=%d err=%v body=%q", i, status, err, body)
		}
	}

	if entryHits.Load() == 0 || exitHits.Load() == 0 {
		t.Fatalf("expected traffic through both hops: entryHits=%d exitHits=%d", entryHits.Load(), exitHits.Load())
	}
	if len(d.outbounds.entries) != 1 {
		t.Fatalf("expected outboundCache to reuse the single chained Xray instance, got %d entries", len(d.outbounds.entries))
	}

	// 验证 IR 缓存失效驱动 outboundCache 驱逐回收
	irCache.InvalidateOne(exitURI)
	d.outbounds.prune(time.Now())
	if len(d.outbounds.entries) != 0 {
		t.Fatalf("expected outboundCache entry evicted after generation bump, got %d", len(d.outbounds.entries))
	}
}
