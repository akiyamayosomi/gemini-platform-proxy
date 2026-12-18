package importer

import (
	"encoding/base64"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestImportSingBoxSubscription(t *testing.T) {
	content := `{
		"outbounds":[
			{"type":"selector","tag":"auto","outbounds":["VLESS + 测试"]},
			{"type":"vless","tag":"VLESS + 测试","server":"example.test","server_port":443,
			 "uuid":"12345678-1234-1234-1234-123456789012","tls":{"enabled":true,"server_name":"tls.example.test"}},
			{"type":"hysteria2","tag":"hopping","server":"example.test","server_ports":["4000:4010"],
			 "password":"example-password","tls":{"enabled":true}},
			{"type":"anytls","tag":"legacy-anytls","server":"example.test","server_port":443,
			 "password":"example-password","tls":{"enabled":true,"server_name":"tls.example.test"}},
			{"type":"http","tag":"requires detour","server":"example.test","server_port":80,"detour":"auto"},
			{"type":"ssh","tag":"requires a file","server":"example.test","server_port":22,"private_key_path":"/tmp/local-key"}
		],
		"proxies":[{"type":"socks5","name":"legacy","server":"example.test","port":1080}]
	}`
	for _, source := range []string{content, base64.StdEncoding.EncodeToString([]byte(content))} {
		nodes := ParseImportedNodes(source)
		if len(nodes) != 4 {
			t.Fatalf("expected 4 standalone supported nodes, got %d", len(nodes))
		}
		wantNames := []string{"legacy", "VLESS + 测试", "hopping", "legacy-anytls"}
		wantDisabled := []bool{false, false, false, false}
		for i, want := range wantNames {
			node := nodes[i]
			parsed, err := transport.ParseURI(node.RawURI)
			if err != nil || node.Disabled != wantDisabled[i] || node.Name != want || parsed.Name != want {
				t.Fatalf("bad round trip for %s: disabled=%v(want %v) err=%v", want, node.Disabled, wantDisabled[i], err)
			}
		}
	}
}

func TestImportClashAnyTLSTLSSettings(t *testing.T) {
	nodes := ParseImportedNodes(`proxies:
  - name: AnyTLS
    type: anytls
    server: example.test
    port: 443
    password: example-password
    sni: other.example.test
    skip-cert-verify: true
    client-fingerprint: chrome
    alpn: [h2, http/1.1]
`)
	if len(nodes) != 1 || nodes[0].Disabled {
		t.Fatal("expected imported AnyTLS node enabled with native AnyTLS v2 outbound")
	}
	node, err := transport.ParseURI(nodes[0].RawURI)
	if err != nil {
		t.Fatal(err)
	}
	if !node.TLS.Insecure || node.TLS.ServerName != "other.example.test" || node.TLS.Fingerprint != "chrome" ||
		len(node.TLS.ALPN) != 2 || node.TLS.ALPN[1] != "http/1.1" {
		t.Fatalf("incorrect TLS settings: %+v", node.TLS)
	}
}

func TestImportXrayJSONSubscriptionAndSingleOutbound(t *testing.T) {
	xrayDoc := `{
		"log": {"loglevel": "warning"},
		"outbounds": [
			{
				"tag": "XHTTP-Reality",
				"protocol": "vless",
				"settings": {
					"vnext": [{
						"address": "xhttp.example.com",
						"port": 443,
						"users": [{"id": "12345678-1234-1234-1234-123456789012", "encryption": "none"}]
					}]
				},
				"streamSettings": {
					"network": "xhttp",
					"security": "reality",
					"realitySettings": {
						"serverName": "www.microsoft.com",
						"fingerprint": "chrome",
						"publicKey": "pubkey123",
						"shortId": "0102"
					},
					"xhttpSettings": {
						"path": "/api/v1",
						"host": "cdn.example.com",
						"mode": "packet-up",
						"extra": {"noGRPCHeader": true}
					}
				}
			},
			{
				"tag": "Hy2-Xray",
				"protocol": "hysteria",
				"settings": {"version": 2, "address": "hy2.example.com", "port": 8443},
				"streamSettings": {
					"network": "hysteria",
					"security": "tls",
					"tlsSettings": {"serverName": "hy2.example.com", "alpn": ["h3"]},
					"hysteriaSettings": {"version": 2, "auth": "hy2-secret"},
					"finalmask": {
						"udp": [
							{"type": "salamander", "settings": {"password": "sala-pw"}},
							{"type": "udphop", "settings": {"mode": "intervalRemote", "remotePorts": "20000-30000"}}
						]
					}
				}
			},
			{
				"tag": "WG-Xray",
				"protocol": "wireguard",
				"settings": {
					"secretKey": "wg-secret",
					"address": ["10.0.0.2/32"],
					"peers": [{
						"publicKey": "wg-pub",
						"endpoint": "wg.example.com:51820",
						"keepAlive": 25
					}],
					"mtu": 1400,
					"reserved": [1, 2, 3]
				}
			},
			{
				"tag": "chained-must-skip",
				"protocol": "socks",
				"settings": {"address": "1.2.3.4", "port": 1080},
				"streamSettings": {"sockopt": {"dialerProxy": "other"}}
			},
			{
				"tag": "direct",
				"protocol": "freedom"
			}
		]
	}`

	nodes := ParseImportedNodes(xrayDoc)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 standalone Xray proxy nodes, got %d: %+v", len(nodes), nodes)
	}
	for _, n := range nodes {
		if n.Disabled {
			t.Fatalf("expected Xray node %q to be enabled", n.Name)
		}
	}

	p0, err := transport.ParseURI(nodes[0].RawURI)
	if err != nil || p0.Transport == nil || p0.Transport.Type != "xhttp" || p0.Transport.Path != "/api/v1" || p0.Transport.Mode != "packet-up" {
		t.Fatalf("unexpected XHTTP parsed node: %+v err=%v", p0, err)
	}
	if p0.TLS == nil || p0.TLS.Reality == nil || p0.TLS.Reality.PublicKey != "pubkey123" {
		t.Fatalf("unexpected Reality parsed node: %+v", p0.TLS)
	}

	p1, err := transport.ParseURI(nodes[1].RawURI)
	if err != nil || p1.Type != "hysteria2" || p1.Obfs != "salamander" || len(p1.ServerPorts) != 1 || p1.ServerPorts[0] != "20000:30000" {
		t.Fatalf("unexpected Hy2 parsed node: %+v err=%v", p1, err)
	}

	p2, err := transport.ParseURI(nodes[2].RawURI)
	if err != nil || p2.Type != "wireguard" || p2.WGPublicKey != "wg-pub" || p2.WGMTU != 1400 {
		t.Fatalf("unexpected WireGuard parsed node: %+v err=%v", p2, err)
	}

	// 单个 Xray v26 扁平简化 outbound JSON 对象直接导入
	singleXray := `{
		"tag": "Single-Flat-VLESS",
		"protocol": "vless",
		"settings": {
			"address": "flat.example.com",
			"port": 443,
			"id": "12345678-1234-1234-1234-123456789012",
			"encryption": "none",
			"flow": "xtls-rprx-vision"
		},
		"streamSettings": {
			"network": "splithttp",
			"security": "tls",
			"tlsSettings": {"serverName": "flat.example.com", "alpn": ["h2", "http/1.1"]},
			"splithttpSettings": {"path": "/flat"}
		}
	}`
	singleNodes := ParseImportedNodes(singleXray)
	if len(singleNodes) != 1 || singleNodes[0].Disabled || singleNodes[0].Name != "Single-Flat-VLESS" {
		t.Fatalf("unexpected single Xray outbound import: %+v", singleNodes)
	}
	ps, err := transport.ParseURI(singleNodes[0].RawURI)
	if err != nil || ps.Transport == nil || ps.Transport.Type != "splithttp" || ps.Transport.Path != "/flat" {
		t.Fatalf("unexpected single splithttp IR: %+v err=%v", ps, err)
	}
}
