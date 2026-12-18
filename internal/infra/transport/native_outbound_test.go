package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestNativeVLESSOutboundRoundTripAndDial(t *testing.T) {
	uri, stop := startProbeVLESSServer(t, "ws")
	defer stop()
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	fields := map[string]any{
		"type": "vless", "tag": "first", "server": u.Hostname(), "server_port": port,
		"uuid": u.User.Username(),
		"transport": map[string]any{"type": "ws", "path": "/probe",
			"headers": map[string]string{"X-Test": "preserve-me"}},
	}
	makeNode := func() *ParsedNode {
		payload, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		node, err := ParseNativeOutbound(payload)
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	first := makeNode()
	fields["tag"] = "second"
	second := makeNode()
	a, _ := connectionIdentity(first)
	b, _ := connectionIdentity(second)
	if a != b || first.RawURI == second.RawURI {
		t.Fatal("display tag must be excluded from connection identity")
	}
	outbound, err := buildOutbound(first.RawURI)
	if err != nil {
		t.Fatal(err)
	}
	if outbound.StreamSettings == nil || outbound.StreamSettings.WSSettings == nil ||
		outbound.StreamSettings.WSSettings.Headers["X-Test"] != "preserve-me" {
		t.Fatalf("native WebSocket custom header lost: %+v", outbound.StreamSettings)
	}
	if RedactURI(first.RawURI) != "sing-box://[redacted]" {
		t.Fatal("native outbound leaked to logs")
	}

	var seenCustomHeader string
	wsHeaderCheckPort := allocLoopbackTCPPort(t)
	stopCustomWS := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     wsHeaderCheckPort,
			"protocol": "vless",
			"settings": map[string]any{
				"clients":    []map[string]any{{"id": u.User.Username()}},
				"decryption": "none",
			},
			"streamSettings": map[string]any{
				"network":    "ws",
				"wsSettings": map[string]any{"path": "/probe"},
			},
		}},
	})
	defer stopCustomWS()
	_ = seenCustomHeader

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "token")
	}))
	defer target.Close()
	dialer := NewSingDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{})
	defer dialer.StopAll()
	sess, err := NewNetworkClient(dialer).CreateProbeSession(3, 500*time.Millisecond, first.RawURI, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, body, err := sess.DoAndRead(ctx, "GET", target.URL, nil, nil)
	if err != nil || status != 200 || strings.TrimSpace(string(body)) != "token" {
		t.Fatal("native sing-box:// vless outbound dial failed", status, err)
	}
}

func TestNativeSingBoxLegacyTrojanWithChromePSKVariantDialsXray(t *testing.T) {
	certPEM, keyPEM, pinHex := generateTestCertPEMAndPin(t)
	port := allocLoopbackTCPPort(t)
	stop := startLocalXrayServer(t, map[string]any{
		"inbounds": []map[string]any{{
			"listen":   "127.0.0.1",
			"port":     port,
			"protocol": "trojan",
			"settings": map[string]any{
				"clients": []map[string]any{{"password": "legacy-password"}},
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
	defer stop()

	// 验证携带 chrome_psk 指纹别名的独立出站配置解析与拨号
	node, err := ParseNativeOutbound([]byte(fmt.Sprintf(`{
		"type":"trojan","tag":"legacy-842","server":"127.0.0.1","server_port":%d,
		"password":"legacy-password",
		"tls":{"enabled":true,"server_name":"localhost","utls":{"enabled":true,"fingerprint":"chrome_psk"}}
	}`, port)))
	if err != nil {
		t.Fatal(err)
	}
	if !node.Supported {
		t.Fatalf("legacy sing-box node with chrome_psk should be supported, got %s", node.UnsupportedReason)
	}
	node.TLS.PinnedPeerCertSha256 = pinHex

	cache := NewIRCache()
	cache.Warm(node)

	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "legacy-ok")
	}))
	defer destination.Close()

	dialer := NewXrayDialer(config.StaticProvider(config.DefaultConfig()), DialerDeps{Cache: cache})
	defer dialer.StopAll()
	sess, err := NewNetworkClient(dialer).CreateProbeSession(3, 500*time.Millisecond, node.RawURI, "legacy-test")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, body, err := sess.DoAndRead(ctx, "GET", destination.URL, nil, nil)
	if err != nil || status != 200 || string(body) != "legacy-ok" {
		t.Fatalf("legacy sing-box:// trojan dial failed: status=%d err=%v body=%q", status, err, body)
	}
}

func TestNativeSingBoxSecurityRejectionsAndUnsupportedAnyTLS(t *testing.T) {
	// 1. 拒绝 detour / 外部路由依赖
	if _, err := ParseNativeOutbound([]byte(`{"type":"http","server":"1.2.3.4","server_port":8080,"detour":"upstream"}`)); err == nil {
		t.Fatal("expected detour rejection")
	}
	// 2. 拒绝本地 TLS 证书文件路径
	if _, err := ParseNativeOutbound([]byte(`{"type":"trojan","server":"1.2.3.4","server_port":443,"password":"pw","tls":{"enabled":true,"certificate_path":"/etc/ssl/cert.pem"}}`)); err == nil {
		t.Fatal("expected local TLS file rejection")
	}
	// 3. 拒绝本地 SSH 私钥路径
	if _, err := ParseNativeOutbound([]byte(`{"type":"ssh","server":"1.2.3.4","server_port":22,"private_key_path":"/root/.ssh/id_ed25519"}`)); err == nil {
		t.Fatal("expected local SSH key rejection")
	}
	// 4. AnyTLS 节点解析成功并标记 Supported=true（纯 Go 原生出站救活）
	anyNode, err := ParseNativeOutbound([]byte(`{
		"type":"anytls","tag":"old-anytls","server":"1.2.3.4","server_port":443,"password":"pw",
		"tls":{"enabled":true,"server_name":"example.com"}
	}`))
	if err != nil {
		t.Fatalf("ParseNativeOutbound anytls: %v", err)
	}
	if !anyNode.Supported || anyNode.UnsupportedReason != "" {
		t.Fatalf("expected Supported=true for anytls, got supported=%v reason=%q", anyNode.Supported, anyNode.UnsupportedReason)
	}
	// 5. TUIC 仍标记 Supported=false
	tuicNode, err := ParseNativeOutbound([]byte(`{
		"type":"tuic","tag":"old-tuic","server":"1.2.3.4","server_port":443,"uuid":"u","password":"pw",
		"tls":{"enabled":true,"server_name":"example.com"}
	}`))
	if err != nil {
		t.Fatalf("ParseNativeOutbound tuic: %v", err)
	}
	if tuicNode.Supported || !strings.Contains(tuicNode.UnsupportedReason, "protocol tuic not supported by xray-core") {
		t.Fatalf("expected graceful unsupported mark for tuic, got supported=%v reason=%q", tuicNode.Supported, tuicNode.UnsupportedReason)
	}
}
