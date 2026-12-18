package transport

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestConnectionIdentityEquivalentURIs(t *testing.T) {
	pairs := [][2]string{
		{"trojan://secret@proxy.example:443?type=ws&path=%2Fchat&host=ws.example&sni=tls.example#one", "trojan://secret@proxy.example:443?sni=tls.example&host=ws.example&path=/chat&type=ws#two"},
		{"vless://user@proxy.example:443#one", "vless://user@proxy.example?type=tcp#two"},
		{"hy2://secret@proxy.example:443#one", "hysteria2://secret@proxy.example:443#two"},
		{"vless://user@proxy.example:443?type=xhttp&path=%2Fx&mode=packet-up#one", "vless://user@proxy.example:443?mode=packet-up&path=/x&type=xhttp#two"},
		{"anytls://secret@proxy.example:443?sni=tls.example#one", "anytls://secret@proxy.example?peer=tls.example#two"},
	}
	resolver := NewIdentityResolver(NewIRCache())
	for i, pair := range pairs {
		a, okA := resolver.Identity(pair[0])
		b, okB := resolver.Identity(pair[1])
		if !okA || !okB || a != b {
			t.Fatalf("equivalent pair %d did not match", i)
		}
	}
	vmess := func(name string) string {
		data, err := json.Marshal(map[string]any{"add": "proxy.example", "port": 443, "id": "user", "ps": name, "net": "ws", "path": "/chat"})
		if err != nil {
			t.Fatal(err)
		}
		return "vmess://" + base64.StdEncoding.EncodeToString(data)
	}
	a, okA := resolver.Identity(vmess("first"))
	b, okB := resolver.Identity(vmess("second"))
	if !okA || !okB || a != b {
		t.Fatal("VMess display name affected identity")
	}
}

func TestConnectionIdentityProtectsConnectionDifferences(t *testing.T) {
	tests := []struct{ name, a, b string }{
		{"transport", "trojan://p@x:443", "trojan://p@x:443?type=ws"},
		{"ws path", "trojan://p@x:443?type=ws&path=/a", "trojan://p@x:443?type=ws&path=/b"},
		{"ws host", "trojan://p@x:443?type=ws&host=a", "trojan://p@x:443?type=ws&host=b"},
		{"ws early data", "trojan://p@x:443?type=ws&ed=100", "trojan://p@x:443?type=ws&ed=200"},
		{"xhttp path", "vless://u@x:443?type=xhttp&path=/a", "vless://u@x:443?type=xhttp&path=/b"},
		{"xhttp mode", "vless://u@x:443?type=xhttp&mode=packet-up", "vless://u@x:443?type=xhttp&mode=stream-up"},
		{"grpc service", "vless://u@x:443?type=grpc&serviceName=a", "vless://u@x:443?type=grpc&serviceName=b"},
		{"tls", "vless://u@x:443", "vless://u@x:443?security=tls"},
		{"sni", "trojan://p@x:443?sni=a", "trojan://p@x:443?sni=b"},
		{"certificate verification", "trojan://p@x:443", "trojan://p@x:443?allowInsecure=1"},
		{"fingerprint", "trojan://p@x:443?fp=chrome", "trojan://p@x:443?fp=firefox"},
		{"alpn order", "trojan://p@x:443?alpn=h2,http/1.1", "trojan://p@x:443?alpn=http/1.1,h2"},
		{"reality key", "vless://u@x:443?security=reality&pbk=a&sid=01", "vless://u@x:443?security=reality&pbk=b&sid=01"},
		{"reality short id", "vless://u@x:443?security=reality&pbk=a&sid=01", "vless://u@x:443?security=reality&pbk=a&sid=02"},
		{"flow", "vless://u@x:443?flow=xtls-rprx-vision", "vless://u@x:443"},
		{"packet encoding", "vless://u@x:443?packet_encoding=xudp", "vless://u@x:443?packet_encoding=packetaddr"},
		{"ech dns", "trojan://p@x:443?ech=pub%2Bhttps%3A%2F%2Fa%2Fdns-query", "trojan://p@x:443?ech=pub%2Bhttps%3A%2F%2Fb%2Fdns-query"},
		{"wireguard pubkey", "wireguard://sk@x:51820?publickey=a", "wireguard://sk@x:51820?publickey=b"},
		{"socks version", "socks4://u:p@x:1080", "socks5://u:p@x:1080"},
		{"https proxy", "http://u:p@x:443", "https://u:p@x:443"},
		{"credential boundary", "http://a:b%3Ac@x:80", "http://a%3Ab:c@x:80"},
		{"server", "trojan://p@x:443", "trojan://p@y:443"},
		{"port", "trojan://p@x:443", "trojan://p@x:8443"},
	}
	resolver := NewIdentityResolver(NewIRCache())
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, okA := resolver.Identity(tc.a)
			b, okB := resolver.Identity(tc.b)
			if !okA || !okB {
				t.Fatal("fixture did not parse as supported")
			}
			if a == b {
				t.Fatal("different connection configurations share identity")
			}
		})
	}
}

func TestConnectionIdentityAllParsedFieldsAndStableMaps(t *testing.T) {
	base := ParsedNode{Type: "vless", Server: "example", Port: 443, UUID: "user", Supported: true}
	changes := []func(*ParsedNode){
		func(n *ParsedNode) { n.SSHPrivateKey = "private-key-a" },
		func(n *ParsedNode) { n.SSHPrivateKeyPassphrase = "passphrase" },
		func(n *ParsedNode) { n.ServerPorts = []string{"1000:2000"} },
		func(n *ParsedNode) { n.ObfsPassword = "obfs-password" },
		func(n *ParsedNode) { n.ProtocolParam = "protocol-param" },
		func(n *ParsedNode) { n.PluginOptions = "obfs=tls" },
		func(n *ParsedNode) { n.UDPRelayMode = "native" },
		func(n *ParsedNode) { n.CongestionControl = "bbr" },
		func(n *ParsedNode) { n.Security = "aes-128-gcm" },
		func(n *ParsedNode) { n.AlterID = 2 },
		func(n *ParsedNode) { n.WGPublicKey = "wg-pub" },
	}
	key, _ := connectionIdentity(&base)
	for i, change := range changes {
		n := base
		change(&n)
		other, err := connectionIdentity(&n)
		if err != nil || other == key {
			t.Fatalf("connection field %d omitted", i)
		}
	}
	first := base
	first.RawURI = "first"
	first.Name = "first"
	first.Transport = &TransportOptions{Type: "http", Headers: map[string][]string{"A": {"1"}, "B": {"2"}}}
	second := first
	second.RawURI = "second"
	second.Name = "second"
	second.Transport = &TransportOptions{Type: "http", Headers: map[string][]string{"B": {"2"}, "A": {"1"}}}
	a, _ := connectionIdentity(&first)
	b, _ := connectionIdentity(&second)
	if a != b {
		t.Fatal("map insertion order/display metadata changed identity")
	}
	if first.RawURI != "first" || first.Name != "first" {
		t.Fatal("identity mutated cached node")
	}
}

func TestConnectionIdentityConservativeFallbackAndOpaqueKey(t *testing.T) {
	r := NewIdentityResolver(NewIRCache())
	for _, uri := range []string{"unknown://bad", "vless://u@x:443?type=quic#name", "tuic://u:pw@x:443#name", "vless://u@x:443?security=tls&fp=unknown", "vless://u@x:99999"} {
		if key, ok := r.Identity(uri); ok || key != uri {
			t.Fatalf("unsafe semantic fallback for %s: (%q, %v)", uri, key, ok)
		}
	}
	key, ok := r.Identity("trojan://unique-secret@proxy.example:443#display-name")
	if !ok || len(key) != len("connection-v2:")+64 || strings.Contains(key, "unique-secret") || strings.Contains(key, "proxy.example") {
		t.Fatal("identity is not an opaque digest")
	}
}
