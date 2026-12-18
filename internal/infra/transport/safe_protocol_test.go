package transport

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSafeProtocolOf_ExtractsCleanProtocolWithoutLeakingSecrets(t *testing.T) {
	singJSON := `{"type":"hysteria2","server":"203.0.113.99","server_port":8443,"password":"super-secret-hy2-pass","tls":{"enabled":true,"server_name":"hidden.example.com"}}`
	singURI := "sing-box://" + base64.RawURLEncoding.EncodeToString([]byte(singJSON)) + "#HK-Node"
	vmessJSON := `{"v":"2","ps":"VMessNode","add":"198.51.100.42","port":"443","id":"11111111-2222-3333-4444-555555555555","aid":"0","net":"ws","type":"none","tls":"tls"}`
	vmessURI := "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmessJSON))

	cache := NewIRCache()
	cases := []struct {
		uri  string
		want string
	}{
		{"express-race://direct", "direct"},
		{"direct", "direct"},
		{"vless://11111111-2222-3333-4444-555555555555@198.51.100.10:443?security=tls#VLESS", "vless"},
		{vmessURI, "vmess"},
		{"trojan://secret-trojan-pw@198.51.100.11:443#Trojan", "trojan"},
		{"ss://YWVzLTI1Ni1nY206c2VjcmV0LXNzLXB3@198.51.100.12:8388#SS", "ss"},
		{"socks5://user:secret-socks@198.51.100.13:1080", "socks5"},
		{"http://user:secret-http@198.51.100.14:8080", "http"},
		{"hy2://secret-hy2@198.51.100.15:443/?sni=secret.host.test#HY2", "hysteria2"},
		{"wg://privateKeySecret@198.51.100.16:51820/?publicKey=pubKeySecret", "wireguard"},
		{singURI, "hysteria2"},
		{"express-race://proxy", ""},
		{"evil-host.example.com:443/secret", ""},
		{"unknownproto://secret-pass@198.51.100.99:443", ""},
	}

	for _, tc := range cases {
		for _, c := range []*IRCache{nil, cache} {
			got := SafeProtocolOf(tc.uri, c)
			if got != tc.want {
				t.Fatalf("SafeProtocolOf(%q, cache=%v) = %q, want %q", tc.uri, c != nil, got, tc.want)
			}
			for _, forbidden := range []string{"198.51.100", "203.0.113", "secret", "example.com", "11111111"} {
				if strings.Contains(got, forbidden) {
					t.Fatalf("SafeProtocolOf leaked sensitive substring %q in %q", forbidden, got)
				}
			}
		}
	}
}
