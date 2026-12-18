package transport

import "testing"

func TestDNSOptionsForNode(t *testing.T) {
	const uuid = "12345678-1234-1234-1234-123456789012"
	cases := []struct {
		name       string
		uri        string
		wantNil    bool
		wantServer string
		wantPort   uint16
		wantPath   string
		wantECH    string
	}{
		{
			name:       "ECH节点带DoH",
			uri:        "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.alidns.com%2Fdns-query",
			wantServer: "dns.alidns.com",
			wantPort:   443,
			wantPath:   "/dns-query",
			wantECH:    "cloudflare-ech.com+https://dns.alidns.com/dns-query",
		},
		{
			name:       "ECH节点无DoH",
			uri:        "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com",
			wantServer: "doh.pub",
			wantPort:   443,
			wantPath:   "/dns-query",
			wantECH:    "cloudflare-ech.com+https://doh.pub/dns-query",
		},
		{
			name:       "TLS非ECH节点",
			uri:        "vless://" + uuid + "@example.com:443?security=tls",
			wantServer: "doh.pub",
			wantPort:   443,
			wantPath:   "/dns-query",
			wantECH:    "",
		},
		{
			name:    "无TLS节点",
			uri:     "ss://YWVzLTEyOC1nY206cGFzc3dvcmQ@example.com:443",
			wantNil: true,
		},
		{
			name:    "非法DoH非https",
			uri:     "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bftp%3A%2F%2Fx",
			wantNil: true,
		},
		{
			name:       "DoH非标准端口路径",
			uri:        "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.alidns.com%3A8443%2Fcustom",
			wantServer: "dns.alidns.com",
			wantPort:   8443,
			wantPath:   "/custom",
			wantECH:    "cloudflare-ech.com+https://dns.alidns.com:8443/custom",
		},
		{
			name:       "DoH带query透传",
			uri:        "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.example.com%2Fdns-query%3Ftoken%3Dxyz%26v%3D2",
			wantServer: "dns.example.com",
			wantPort:   443,
			wantPath:   "/dns-query?token=xyz&v=2",
			wantECH:    "cloudflare-ech.com+https://dns.example.com/dns-query?token=xyz&v=2",
		},
		{
			name:    "IP形式DoH",
			uri:     "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2F223.5.5.5%2Fdns-query",
			wantNil: true,
		},
		{
			name:    "DoH端口越界",
			uri:     "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.alidns.com%3A70000%2Fdns-query",
			wantNil: true,
		},
		{
			name:    "DoH端口为0",
			uri:     "vless://" + uuid + "@example.com:443?security=tls&ech=cloudflare-ech.com%2Bhttps%3A%2F%2Fdns.alidns.com%3A0%2Fdns-query",
			wantNil: true,
		},
		{
			name:    "nil节点",
			uri:     "",
			wantNil: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n *ParsedNode
			if tc.uri != "" {
				var err error
				n, err = NewIRCache().GetOrParse(tc.uri)
				if err != nil {
					t.Fatalf("GetOrParse returned error: %v", err)
				}
			}
			opts := dnsOptionsForNode(n)
			if tc.wantNil {
				if opts != nil {
					t.Fatalf("expected nil, got %#v", opts)
				}
				if gotECH := echConfigListForNode(n); gotECH != "" {
					t.Fatalf("expected empty echConfigList, got %q", gotECH)
				}
				return
			}
			if opts == nil {
				t.Fatal("expected non-nil DNS options")
			}
			if opts.BootstrapServer != "114.114.114.114" || opts.BootstrapPort != 53 {
				t.Fatalf("bootstrap = %s:%d, want 114.114.114.114:53", opts.BootstrapServer, opts.BootstrapPort)
			}
			if opts.Server != tc.wantServer {
				t.Fatalf("Server = %q, want %q", opts.Server, tc.wantServer)
			}
			if opts.ServerPort != tc.wantPort {
				t.Fatalf("ServerPort = %d, want %d", opts.ServerPort, tc.wantPort)
			}
			if opts.Path != tc.wantPath {
				t.Fatalf("Path = %q, want %q", opts.Path, tc.wantPath)
			}
			if gotECH := echConfigListForNode(n); gotECH != tc.wantECH {
				t.Fatalf("echConfigList = %q, want %q", gotECH, tc.wantECH)
			}
		})
	}
}
