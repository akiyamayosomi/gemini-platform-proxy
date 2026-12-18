package transport

import (
	"fmt"
	"strings"
	"testing"
)

func TestApplyCapability(t *testing.T) {
	tests := []struct {
		name        string
		nodeType    string
		tls         *TLSOptions
		transport   *TransportOptions
		wantSupport bool
	}{
		{name: "nil transport (bare tcp)", wantSupport: true},
		{name: "ws", transport: &TransportOptions{Type: "ws"}, wantSupport: true},
		{name: "httpupgrade", transport: &TransportOptions{Type: "httpupgrade"}, wantSupport: true},
		{name: "grpc", transport: &TransportOptions{Type: "grpc"}, wantSupport: true},
		{name: "http", transport: &TransportOptions{Type: "http"}, wantSupport: true},
		{name: "xhttp", transport: &TransportOptions{Type: "xhttp"}, wantSupport: true},
		{name: "splithttp", transport: &TransportOptions{Type: "splithttp"}, wantSupport: true},
		{name: "kcp", transport: &TransportOptions{Type: "kcp"}, wantSupport: true},
		{name: "quic deprecated", transport: &TransportOptions{Type: "quic"}, wantSupport: false},
		{name: "h2 raw alias", transport: &TransportOptions{Type: "h2"}, wantSupport: false},
		{name: "protocol vless", nodeType: "vless", wantSupport: true},
		{name: "protocol hysteria2", nodeType: "hysteria2", wantSupport: true},
		{name: "protocol wireguard", nodeType: "wireguard", wantSupport: true},
		{name: "protocol anytls supported", nodeType: "anytls", wantSupport: true},
		{name: "anytls with ws unsupported", nodeType: "anytls", transport: &TransportOptions{Type: "ws"}, wantSupport: false},
		{name: "reality with bare tcp supported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, wantSupport: true},
		{name: "reality with grpc supported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "grpc"}, wantSupport: true},
		{name: "reality with xhttp supported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "xhttp"}, wantSupport: true},
		{name: "reality with splithttp supported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "splithttp"}, wantSupport: true},
		{name: "reality with http supported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "http"}, wantSupport: true},
		{name: "reality with ws unsupported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "ws"}, wantSupport: false},
		{name: "reality with httpupgrade unsupported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "httpupgrade"}, wantSupport: false},
		{name: "reality with kcp unsupported", nodeType: "vless", tls: &TLSOptions{Enabled: true, Reality: &RealityOptions{PublicKey: "pk"}}, transport: &TransportOptions{Type: "kcp"}, wantSupport: false},
		{name: "protocol tuic unsupported", nodeType: "tuic", wantSupport: false},
		{name: "protocol hysteria v1 unsupported", nodeType: "hysteria", wantSupport: false},
		{name: "protocol ssr unsupported", nodeType: "ssr", wantSupport: false},
		{name: "protocol ssh unsupported", nodeType: "ssh", wantSupport: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := &ParsedNode{Type: tt.nodeType, TLS: tt.tls, Transport: tt.transport}
			applyCapability(n)
			if n.Supported != tt.wantSupport {
				t.Fatalf("Supported = %v, want %v (reason=%q)", n.Supported, tt.wantSupport, n.UnsupportedReason)
			}
			if !tt.wantSupport && !strings.Contains(n.UnsupportedReason, "not supported by xray-core") {
				t.Fatalf("UnsupportedReason = %q, want contains 'not supported by xray-core'", n.UnsupportedReason)
			}
		})
	}
}

func TestTCPAliasesRegistry(t *testing.T) {
	want := map[string]bool{"tcp": true, "none": true, "raw": true, "tcpheader": true, "": true}
	for alias := range tcpAliases {
		if !want[alias] {
			t.Fatalf("unexpected tcp alias %q", alias)
		}
	}
	for alias := range want {
		if !tcpAliases[alias] {
			t.Fatalf("missing tcp alias %q", alias)
		}
		if supportedTransports[alias] {
			t.Fatalf("tcp alias %q must not be in supportedTransports", alias)
		}
	}
}

func TestIRCacheWarmAndInvalidate(t *testing.T) {
	c := NewIRCache()
	uri := "vless://uuid@example.com:443"
	n := &ParsedNode{RawURI: uri, Type: "vless", Supported: true}

	tests := []struct {
		name string
		act  func()
		peek func() *ParsedNode
		want *ParsedNode
	}{
		{
			name: "Warm 命中",
			act:  func() { c.Warm(n) },
			peek: func() *ParsedNode { return c.peek(uri) },
			want: n,
		},
		{
			name: "InvalidateOne 后未命中",
			act:  func() { c.InvalidateOne(uri) },
			peek: func() *ParsedNode { return c.peek(uri) },
			want: nil,
		},
		{
			name: "Warm(nil) 不产生条目",
			act:  func() { c.Warm(nil) },
			peek: func() *ParsedNode { return c.peek("vless://other@example.com:443") },
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.act()
			if got := tt.peek(); got != tt.want {
				t.Fatalf("cache entry = %p, want %p", got, tt.want)
			}
		})
	}
}

func TestIRCacheLargePoolRetainsDefinitions(t *testing.T) {
	c := NewIRCache()
	const count = 20937
	for i := 0; i < count; i++ {
		c.Warm(&ParsedNode{RawURI: fmt.Sprintf("socks5://h%d.example.com:1080", i), Type: "socks5", Supported: true})
	}
	if len(c.m) != count || c.Generation() != 0 {
		t.Fatalf("cache lost definitions or invalidated outbounds: size=%d generation=%d", len(c.m), c.Generation())
	}
	for i := 0; i < count; i++ {
		if c.peek(fmt.Sprintf("socks5://h%d.example.com:1080", i)) == nil {
			t.Fatal("configured definition evicted")
		}
	}
}

func TestIRCacheInvalidateBatch(t *testing.T) {
	c := NewIRCache()
	uris := []string{"socks5://a:1080", "socks5://b:1080", "socks5://c:1080"}
	for _, u := range uris {
		c.Warm(&ParsedNode{RawURI: u, Type: "socks5", Supported: true})
	}
	c.InvalidateBatch([]string{uris[0], uris[1]})
	for _, u := range uris[:2] {
		if got := c.peek(u); got != nil {
			t.Fatalf("batch invalidate left %s in cache", u)
		}
	}
	if got := c.peek(uris[2]); got == nil {
		t.Fatalf("batch invalidate must not touch %s", uris[2])
	}
	c.InvalidateBatch(nil)
	c.InvalidateBatch([]string{"socks5://ghost:1080"})
}

func TestIRCacheCheckSupportedBatch(t *testing.T) {
	c := NewIRCache()
	supportedURI := "vless://uuid@example.com:443"
	xhttpURI := "vless://uuid@example.com:443?type=xhttp"
	unsupportedURI := "vless://uuid@example.com:443?type=quic"
	c.Warm(&ParsedNode{RawURI: supportedURI, Type: "vless", Supported: true})

	got := c.CheckSupportedBatch([]string{supportedURI, xhttpURI, unsupportedURI, "unknown://bad"})
	if !got[supportedURI] {
		t.Errorf("supportedURI 应判定支持, got %v", got)
	}
	if !got[xhttpURI] {
		t.Errorf("xhttpURI 应判定支持, got %v", got)
	}
	if got[unsupportedURI] {
		t.Errorf("unsupportedURI (quic) 应判定不支持, got %v", got)
	}
	if got["unknown://bad"] {
		t.Errorf("解析失败 URI 应判定不支持, got %v", got)
	}
	if got := c.CheckSupportedBatch(nil); len(got) != 0 {
		t.Errorf("空列表应返回空 map, got %v", got)
	}
	if got := c.peek(unsupportedURI); got == nil {
		t.Error("补算的 unsupportedURI 应已缓存")
	}
}

func TestIRCachePrewarm(t *testing.T) {
	c := NewIRCache()
	uris := []string{
		"vless://uuid@example.com:443",
		"socks5://user:pass@example.com:1080",
		"vless://uuid2@example.com:443",
		"unknown://bad-scheme",
	}
	c.Prewarm(uris)
	for _, u := range uris[:3] {
		if got := c.peek(u); got == nil {
			t.Errorf("Prewarm 后 %s 应已缓存", u)
		}
	}
	if got := c.peek(uris[3]); got != nil {
		t.Errorf("解析失败的 URI 不应缓存: %s", uris[3])
	}
	c.Prewarm(uris)
	c.Prewarm(nil)
}
