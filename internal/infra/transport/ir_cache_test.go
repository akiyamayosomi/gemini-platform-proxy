package transport

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestIRIdentityResolver_SharesKeyByCred(t *testing.T) {
	resolver := NewIdentityResolver(NewIRCache())
	uriA := "vless://12345678-1234-1234-1234-123456789012@cf.example.com:443?security=tls#name-a"
	uriB := "vless://12345678-1234-1234-1234-123456789012@cf.example.com:443?security=tls#name-b"
	keyA, okA := resolver.Identity(uriA)
	keyB, okB := resolver.Identity(uriB)
	if !okA || !okB || keyA != keyB {
		t.Fatalf("same server/cred with different fragments should share a key: %q vs %q (ok=%v,%v)", keyA, keyB, okA, okB)
	}
	if !strings.HasPrefix(keyA, "connection-v2:") || strings.Contains(keyA, "12345678") {
		t.Fatalf("unexpected identity key: %q", keyA)
	}

	payload, err := json.Marshal(map[string]any{
		"add":  "cf.example.com",
		"port": 443,
		"id":   "aa11bb22-cc33-dd44-ee55-ff6601122334",
		"ps":   "test",
	})
	if err != nil {
		t.Fatalf("Marshal returned error: %v", err)
	}
	vmessKey, okV := resolver.Identity("vmess://" + base64.StdEncoding.EncodeToString(payload))
	if !okV {
		t.Fatalf("vmess identity should parse")
	}
	if vmessKey == keyA {
		t.Fatalf("vmess and vless with different credentials must not share a key")
	}
	if !strings.HasPrefix(vmessKey, "connection-v2:") {
		t.Fatalf("unexpected vmess identity key: %q", vmessKey)
	}
}

func TestIRIdentityResolver_Fallbacks(t *testing.T) {
	resolver := NewIdentityResolver(NewIRCache())

	key, ok := resolver.Identity("unknown://bad-scheme")
	if ok || key != "unknown://bad-scheme" {
		t.Fatalf("expected (rawURI,false) fallback, got (%q,%v)", key, ok)
	}

	if resolver.Supported("vless://u@example.com:443?type=quic") {
		t.Fatal("quic transport 应判不支持")
	}
	if !resolver.Supported("anytls://pw@example.com:443") {
		t.Fatal("anytls 协议应判支持")
	}
	if resolver.Supported("tuic://u:pw@example.com:443") {
		t.Fatal("tuic 协议应判不支持")
	}
	if !resolver.Supported("vless://u@example.com:443?type=xhttp") {
		t.Fatal("xhttp transport 应判支持")
	}
	if !resolver.Supported("vless://u@example.com:443") {
		t.Fatal("裸 tcp 应判支持")
	}
}
