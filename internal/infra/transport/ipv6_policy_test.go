package transport

import (
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestApplyIPV6Policy_ForceNodeIPv6Domain(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{ForceNodeIPv6: true}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if !applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected applyIPV6Policy to report change")
	}
	if ob.StreamSettings == nil || ob.StreamSettings.Sockopt == nil {
		t.Fatal("expected StreamSettings.Sockopt to be set")
	}
	if ob.StreamSettings.Sockopt.DomainStrategy != "ForceIPv6" {
		t.Fatalf("DomainStrategy = %q, want ForceIPv6", ob.StreamSettings.Sockopt.DomainStrategy)
	}
}

func TestApplyIPV6Policy_ForceNodeIPv6Off(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected no change when disabled")
	}
	if ob.StreamSettings != nil && ob.StreamSettings.Sockopt != nil {
		t.Fatalf("expected no Sockopt, got %+v", ob.StreamSettings.Sockopt)
	}
}

func TestApplyIPV6Policy_ForceNodeIPv6IPNode(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@1.2.3.4:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{ForceNodeIPv6: true}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@1.2.3.4:443")

	if applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected no change for IP node")
	}
	if ob.StreamSettings != nil && ob.StreamSettings.Sockopt != nil {
		t.Fatalf("expected no Sockopt for IP node, got %+v", ob.StreamSettings.Sockopt)
	}
}

func TestApplyIPV6Policy_HostBindInterface(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{HostIPv6Interface: "eth0"}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if !applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected change")
	}
	if ob.StreamSettings == nil || ob.StreamSettings.Sockopt == nil || ob.StreamSettings.Sockopt.Interface != "eth0" {
		t.Fatalf("Sockopt = %+v, want Interface=eth0", ob.StreamSettings)
	}
	if ob.SendThrough != "" {
		t.Fatalf("SendThrough should be empty, got %q", ob.SendThrough)
	}
}

func TestApplyIPV6Policy_HostBindAddress(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{HostIPv6Address: "2001:db8::1"}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if !applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected change")
	}
	if ob.SendThrough != "2001:db8::1" {
		t.Fatalf("SendThrough = %q, want 2001:db8::1", ob.SendThrough)
	}
	if ob.StreamSettings != nil && ob.StreamSettings.Sockopt != nil && ob.StreamSettings.Sockopt.Interface != "" {
		t.Fatalf("Interface should be empty when address set, got %q", ob.StreamSettings.Sockopt.Interface)
	}
}

func TestApplyIPV6Policy_AddressPrecedence(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{
		HostIPv6Interface: "eth0",
		HostIPv6Address:   "2001:db8::2",
	}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if !applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected change")
	}
	if ob.SendThrough != "2001:db8::2" {
		t.Fatalf("SendThrough = %q, want 2001:db8::2 (address precedence)", ob.SendThrough)
	}
	if ob.StreamSettings != nil && ob.StreamSettings.Sockopt != nil && ob.StreamSettings.Sockopt.Interface != "" {
		t.Fatalf("Interface should be empty when address present, got %q", ob.StreamSettings.Sockopt.Interface)
	}
}

func TestApplyIPV6Policy_InvalidAddress(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{HostIPv6Address: "not-an-ip"}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected no change for invalid address")
	}
	if ob.SendThrough != "" {
		t.Fatalf("SendThrough should be empty for invalid address, got %q", ob.SendThrough)
	}
}

func TestApplyIPV6Policy_AllOff(t *testing.T) {
	ob, err := buildOutbound("vless://12345678-1234-1234-1234-123456789012@example.com:443")
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	cfg := config.StaticProvider(config.AppConfig{}) //nolint:exhaustruct
	n, _ := ParseURI("vless://12345678-1234-1234-1234-123456789012@example.com:443")

	if applyIPV6Policy(&ob, n, cfg) {
		t.Fatal("expected no change when all off")
	}
}
