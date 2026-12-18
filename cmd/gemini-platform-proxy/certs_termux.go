package main

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

var defaultPublicDNSServers = []string{
	"223.5.5.5:53",
	"8.8.8.8:53",
}

func setupTermuxCerts() {
	// Termux 环境的 CA 证书位于 $PREFIX/etc/tls/，未手动指定 SSL_CERT_FILE 时自动探测。
	if (runtime.GOOS == "linux" || runtime.GOOS == "android") && os.Getenv("TERMUX_VERSION") != "" {
		if os.Getenv("SSL_CERT_FILE") == "" {
			prefix := os.Getenv("PREFIX")
			if prefix == "" {
				prefix = "/data/data/com.termux/files/usr"
			}
			candidates := []string{
				prefix + "/etc/tls/cert.pem",
				prefix + "/etc/ssl/certs/ca-certificates.crt",
				prefix + "/etc/pki/tls/certs/ca-bundle.crt",
			}
			for _, c := range candidates {
				if _, err := os.Stat(c); err == nil {
					_ = os.Setenv("SSL_CERT_FILE", c)
					break
				}
			}
		}
	}
	setupTermuxDNS(runtime.GOOS, os.Getenv("TERMUX_VERSION"), "/etc/resolv.conf")
}

func setupTermuxDNS(goos, termuxVersion, resolvConfPath string) {
	if goos != "android" && termuxVersion == "" {
		return
	}
	if _, err := os.Stat(resolvConfPath); !os.IsNotExist(err) {
		return
	}
	net.DefaultResolver = newFallbackDNSResolver(func() string {
		return os.Getenv("GPP_DNS_SERVER")
	})
}

func normalizeDNSServerAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
		return net.JoinHostPort(ip.String(), "53")
	}
	if host, port, err := net.SplitHostPort(s); err == nil && strings.TrimSpace(host) != "" && strings.TrimSpace(port) != "" {
		return net.JoinHostPort(strings.TrimSpace(host), strings.TrimSpace(port))
	}
	return net.JoinHostPort(s, "53")
}

func resolveFallbackDNSServers(rawEnv string) []string {
	fields := strings.FieldsFunc(rawEnv, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	custom := make([]string, 0, len(fields))
	for _, f := range fields {
		if addr := normalizeDNSServerAddr(f); addr != "" {
			custom = append(custom, addr)
		}
	}
	if len(custom) > 0 {
		return custom
	}
	return defaultPublicDNSServers
}

func newFallbackDNSResolver(getEnvDNS func() string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			rawEnv := ""
			if getEnvDNS != nil {
				rawEnv = getEnvDNS()
			}
			servers := resolveFallbackDNSServers(rawEnv)
			dialer := net.Dialer{Timeout: 3 * time.Second}
			var lastErr error
			for _, srv := range servers {
				conn, err := dialer.DialContext(ctx, network, srv)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errors.New("no fallback DNS server available")
		},
	}
}
