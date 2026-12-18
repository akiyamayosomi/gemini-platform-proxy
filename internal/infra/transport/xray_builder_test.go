package transport

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestBuildOutbound_Success(t *testing.T) {
	tests := []struct {
		name         string
		uri          string
		wantProtocol string
	}{
		{"vless", "vless://12345678-1234-1234-1234-123456789012@example.com:443", "vless"},
		{"vless xhttp", "vless://12345678-1234-1234-1234-123456789012@example.com:443?type=xhttp&path=%2Fxhttp&mode=packet-up", "vless"},
		{"vless splithttp", "vless://12345678-1234-1234-1234-123456789012@example.com:443?type=splithttp&path=%2Fsh", "vless"},
		{"vless kcp", "vless://12345678-1234-1234-1234-123456789012@example.com:443?type=kcp&seed=myseed&headerType=wechat-video", "vless"},
		{"vmess", "vmess://eyJhZGQiOiJleGFtcGxlLmNvbSIsInBvcnQiOiI0NDMiLCJpZCI6IjEyMzQ1Njc4LTEyMzQtMTIzNC0xMjM0LTEyMzQ1Njc4OTAxMiIsImFpZCI6IjAiLCJuZXQiOiJ0Y3AiLCJ0eXBlIjoibm9uZSIsImhvc3QiOiIifQ==", "vmess"},
		{"shadowsocks", "ss://YWVzLTEyOC1nY206cGFzc3dvcmQ@example.com:443", "shadowsocks"},
		{"shadowsocks 2022", "ss://2022-blake3-aes-128-gcm:MTIzNDU2Nzg5MDEyMzQ1Ng==@example.com:8388", "shadowsocks"},
		{"trojan", "trojan://password@example.com:443", "trojan"},
		{"hysteria2", "hysteria2://password@example.com:443", "hysteria"},
		{"hy2", "hy2://password@example.com:443", "hysteria"},
		{"wireguard", "wireguard://cHJpdmF0ZS1rZXk=@example.com:51820?publickey=cHVibGljLWtleQ==", "wireguard"},
		{"socks5", "socks5://user:pass@example.com:1080", "socks"},
		{"socks5h", "socks5h://user:pass@example.com:1080", "socks"},
		{"socks", "socks://user:pass@example.com:1080", "socks"},
		{"socks4", "socks4://example.com:1080", "socks"},
		{"socks4a", "socks4a://example.com:1080", "socks"},
		{"http", "http://user:pass@example.com:8080", "http"},
		{"https", "https://example.com:443", "http"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ob, err := buildOutbound(tt.uri)
			if err != nil {
				t.Fatalf("buildOutbound(%q) unexpected error: %v", tt.uri, err)
			}
			if ob.Tag == "" {
				t.Fatal("expected non-empty Tag")
			}
			if ob.Protocol != tt.wantProtocol {
				t.Fatalf("Protocol = %q, want %q", ob.Protocol, tt.wantProtocol)
			}
		})
	}
}

func TestBuildOutbound_UnsupportedProtocolsGracefullyRejected(t *testing.T) {
	rawSSR := "example.com:443:auth_sha1_v4:aes-128-cfb:tls1.2_ticket_auth:" + base64.StdEncoding.EncodeToString([]byte("secret"))
	uris := []string{
		"anytls://password@example.com:443",
		"tuic://uuid:password@example.com:443",
		"hysteria://example.com:443?auth=pw",
		"ssr://" + base64.StdEncoding.EncodeToString([]byte(rawSSR)),
		"ssh://root:secret@203.0.113.9:22",
	}
	for _, uri := range uris {
		_, err := buildOutbound(uri)
		if err == nil || !strings.Contains(err.Error(), "not supported by xray-core") {
			t.Fatalf("buildOutbound(%q) = %v, want unsupported by xray-core error", uri, err)
		}
	}
}

func TestBuildOutbound_UnknownProtocol(t *testing.T) {
	_, err := buildOutbound("unknown://user@example.com:443")
	if err == nil {
		t.Fatal("expected error for unknown protocol, got nil")
	}
}

func TestNormalizeURI(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"socks5://127.0.0.1:1080", "socks5://127.0.0.1:1080"},
		{"vless://uuid@example.com:443", "vless://uuid@example.com:443"},
		{"vless://uuid@example.com:443/", "vless://uuid@example.com:443"},
		{"  vless://uuid@example.com:443  ", "vless://uuid@example.com:443"},
		{"", ""},
		{"  ", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := normalizeURI(tt.input)
			if got != tt.expected {
				t.Fatalf("normalizeURI(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestBuildOutbound_InvalidURI(t *testing.T) {
	tests := []struct {
		name string
		uri  string
	}{
		{"vless no uuid", "vless://example.com:443"},
		{"vmess invalid base64", "vmess://invalid"},
		{"ss no method", "ss://example.com:443"},
		{"trojan no password", "trojan://example.com:443"},
		{"wireguard no pubkey", "wireguard://priv@example.com:51820"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildOutbound(tt.uri)
			if err == nil {
				t.Fatal("expected error for invalid URI, got nil")
			}
		})
	}
}

func TestBuildOutbound_UnsupportedTransport(t *testing.T) {
	_, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443?type=quic")
	if err == nil {
		t.Fatal("expected error for unsupported quic transport, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported error, got: %v", err)
	}
}

func TestBuildOutboundFromNode_TCPAliases(t *testing.T) {
	for _, typ := range []string{"tcp", "none", "raw", "tcpheader", ""} {
		t.Run(typ, func(t *testing.T) {
			q := url.Values{}
			q.Set("type", typ)
			uri := "vless://12345678-1234-1234-1234-123456789012@example.com:443"
			if typ != "" {
				uri += "?" + q.Encode()
			}
			n, err := ParseURI(uri)
			if err != nil {
				t.Fatalf("ParseURI unexpected error: %v", err)
			}
			if n.Transport != nil {
				t.Fatalf("type %q: expected nil Transport, got %+v", typ, n.Transport)
			}
			ob, err := buildOutboundFromNode(n)
			if err != nil {
				t.Fatalf("buildOutboundFromNode unexpected error: %v", err)
			}
			if ob.StreamSettings != nil {
				t.Fatalf("type %q: expected nil StreamSettings, got %+v", typ, ob.StreamSettings)
			}
		})
	}
}

func TestBuildOutboundFromNode_WSTransportAndEarlyData(t *testing.T) {
	n, err := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443?type=ws&path=/ws&host=cdn.example.com&ed=2560")
	if err != nil {
		t.Fatalf("ParseURI unexpected error: %v", err)
	}
	ob, err := buildOutboundFromNode(n)
	if err != nil {
		t.Fatalf("buildOutboundFromNode unexpected error: %v", err)
	}
	if ob.StreamSettings == nil || ob.StreamSettings.Network != "ws" || ob.StreamSettings.WSSettings == nil {
		t.Fatalf("expected ws stream settings, got %+v", ob.StreamSettings)
	}
	if ob.StreamSettings.WSSettings.Path != "/ws?ed=2560" {
		t.Fatalf("ws path = %q, want /ws?ed=2560", ob.StreamSettings.WSSettings.Path)
	}
	if ob.StreamSettings.WSSettings.Host != "cdn.example.com" {
		t.Fatalf("ws host = %q, want cdn.example.com", ob.StreamSettings.WSSettings.Host)
	}
}

func TestBuildOutboundFromNode_XHTTPAndHTTPTransport(t *testing.T) {
	nX, err := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443?type=xhttp&path=%2Fsplit&host=x.example.com&mode=packet-up&extra=%7B%22noGRPCHeader%22%3Atrue%7D")
	if err != nil {
		t.Fatalf("ParseURI xhttp: %v", err)
	}
	obX, err := buildOutboundFromNode(nX)
	if err != nil {
		t.Fatalf("buildOutboundFromNode xhttp: %v", err)
	}
	if obX.StreamSettings == nil || obX.StreamSettings.Network != "xhttp" || obX.StreamSettings.XHTTPSettings == nil {
		t.Fatalf("expected xhttp settings, got %+v", obX.StreamSettings)
	}
	if obX.StreamSettings.XHTTPSettings.Path != "/split" || obX.StreamSettings.XHTTPSettings.Host != "x.example.com" || obX.StreamSettings.XHTTPSettings.Mode != "packet-up" {
		t.Fatalf("unexpected xhttp settings: %+v", obX.StreamSettings.XHTTPSettings)
	}
	if !strings.Contains(string(obX.StreamSettings.XHTTPSettings.Extra), "noGRPCHeader") {
		t.Fatalf("expected xhttp extra preserved, got %s", obX.StreamSettings.XHTTPSettings.Extra)
	}

	nH2, err := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443?type=http&path=/h2&host=h.example.com")
	if err != nil {
		t.Fatalf("ParseURI http: %v", err)
	}
	obH2, err := buildOutboundFromNode(nH2)
	if err != nil {
		t.Fatalf("buildOutboundFromNode http: %v", err)
	}
	if obH2.StreamSettings == nil || obH2.StreamSettings.Network != "xhttp" || obH2.StreamSettings.XHTTPSettings.Mode != "stream-one" {
		t.Fatalf("expected H2 mapped to xhttp stream-one, got %+v", obH2.StreamSettings)
	}
}

func TestBuildOutboundFromNode_RealityAndSingBoxFingerprintAlias(t *testing.T) {
	n, err := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443?security=reality&pbk=public-key-value&sid=abcd&fp=chrome_pq")
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	if !n.Supported {
		t.Fatalf("expected chrome_pq alias to remain supported, got %s", n.UnsupportedReason)
	}
	ob, err := buildOutboundFromNode(n)
	if err != nil {
		t.Fatalf("buildOutboundFromNode: %v", err)
	}
	if ob.StreamSettings == nil || ob.StreamSettings.Security != "reality" || ob.StreamSettings.RealitySettings == nil {
		t.Fatalf("expected reality enabled, got %+v", ob.StreamSettings)
	}
	if ob.StreamSettings.RealitySettings.Fingerprint != "chrome" {
		t.Fatalf("fingerprint = %q, want chrome (mapped from chrome_pq)", ob.StreamSettings.RealitySettings.Fingerprint)
	}
}

func TestBuildOutboundFromNode_ECH(t *testing.T) {
	n, err := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.alidns.com%2Fdns-query")
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	ob, err := buildOutboundFromNode(n)
	if err != nil {
		t.Fatalf("buildOutboundFromNode: %v", err)
	}
	if ob.StreamSettings == nil || ob.StreamSettings.TLSSettings == nil {
		t.Fatalf("expected TLS settings, got %+v", ob.StreamSettings)
	}
	if ob.StreamSettings.TLSSettings.ECHConfigList != "cloudflare-ech.com+https://dns.alidns.com/dns-query" {
		t.Fatalf("ECHConfigList = %q", ob.StreamSettings.TLSSettings.ECHConfigList)
	}
}

func TestBuildOutboundFromNode_Hysteria2PortsAndObfs(t *testing.T) {
	n, err := ParseURI("hysteria2://password@example.com:443?ports=50000-53000&obfs=salamander&obfs-password=obfspwd")
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	ob, err := buildOutboundFromNode(n)
	if err != nil {
		t.Fatalf("buildOutboundFromNode: %v", err)
	}
	if ob.Protocol != "hysteria" || ob.StreamSettings == nil || ob.StreamSettings.Network != "hysteria" {
		t.Fatalf("unexpected hysteria2 outbound: %+v", ob)
	}
	if ob.StreamSettings.HysteriaSettings == nil || ob.StreamSettings.HysteriaSettings.Auth != "password" {
		t.Fatalf("unexpected hysteriaSettings: %+v", ob.StreamSettings.HysteriaSettings)
	}
	if ob.StreamSettings.FinalMask == nil || len(ob.StreamSettings.FinalMask.UDP) != 2 {
		t.Fatalf("expected salamander + udphop finalmask, got %+v", ob.StreamSettings.FinalMask)
	}
}

func TestNormalizeSSMethod(t *testing.T) {
	tests := map[string]string{
		"chacha20-poly1305": "chacha20-ietf-poly1305",
		"chacha20poly1305":  "chacha20-ietf-poly1305",
		"chacha20-ietf":     "chacha20-ietf-poly1305",
		"aes-128-poly1305":  "aes-128-gcm",
		"aes-256-poly1305":  "aes-256-gcm",
		"aes-256-gcm":       "aes-256-gcm",
		"CHACHA20-POLY1305": "chacha20-ietf-poly1305",
	}
	for in, want := range tests {
		if got := normalizeSSMethod(in); got != want {
			t.Fatalf("normalizeSSMethod(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildSOCKSAndHTTP_NoPassword(t *testing.T) {
	obSocks, err := buildOutbound("socks://Tag@example.com:1080")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	socksSettings := obSocks.Settings.(xraySocksOutboundSettings)
	if len(socksSettings.Servers[0].Users) != 0 {
		t.Fatalf("expected empty socks users when no password, got %+v", socksSettings.Servers[0].Users)
	}

	obHTTP, err := buildOutbound("http://Tag@example.com:8080")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	httpSettings := obHTTP.Settings.(xrayHTTPOutboundSettings)
	if len(httpSettings.Servers[0].Users) != 0 {
		t.Fatalf("expected empty http users when no password, got %+v", httpSettings.Servers[0].Users)
	}
}
