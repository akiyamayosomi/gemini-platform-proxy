package express

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
)

// HandshakeReport 描述一次真机回环 TLS + HTTP/2 握手与出站请求头自检结果。
type HandshakeReport struct {
	OK          bool              `json:"ok"`
	Mode        string            `json:"mode"`
	TLSVersion  string            `json:"tls_version"`
	ALPN        string            `json:"alpn"`
	CipherSuite string            `json:"cipher_suite"`
	Proto       string            `json:"proto"`
	Headers     map[string]string `json:"headers"`
}

var loopbackCertOnce = sync.OnceValues(func() (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(cryptorand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}, nil
})

// VerifyLoopbackHandshake 在本机 127.0.0.1:0 临时启动自签名 TLS + HTTP/2 靶机，
// 使用与真实 Express 出站完全相同的请求路径与伪装头/uTLS 发送一次测试请求（零外网流量）。
func VerifyLoopbackHandshake(ctx context.Context, settings config.ExpressSettings) (*HandshakeReport, error) {
	cert, err := loopbackCertOnce()
	if err != nil {
		return nil, fmt.Errorf("generate loopback cert: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback: %w", err)
	}
	defer func() { _ = ln.Close() }()

	settings = config.NormalizeExpressSettings(settings)
	settings.Enabled = true
	mode := settings.HeaderMode()

	var mu sync.Mutex
	var captured HandshakeReport

	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h2", "http/1.1"},
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			hdrs := make(map[string]string, len(r.Header))
			for k, vv := range r.Header {
				if strings.EqualFold(k, "X-Goog-Api-Key") {
					continue
				}
				hdrs[k] = strings.Join(vv, ", ")
			}
			var tlsVer, alpn, cipher string
			if r.TLS != nil {
				tlsVer = tls.VersionName(r.TLS.Version)
				alpn = r.TLS.NegotiatedProtocol
				cipher = tls.CipherSuiteName(r.TLS.CipherSuite)
			}
			if alpn == "" && r.ProtoMajor == 1 {
				alpn = "http/1.1"
			}
			mu.Lock()
			captured = HandshakeReport{
				OK:          true,
				Mode:        mode,
				TLSVersion:  tlsVer,
				ALPN:        alpn,
				CipherSuite: cipher,
				Proto:       r.Proto,
				Headers:     hdrs,
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
		}),
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	go func() {
		_ = srv.ServeTLS(ln, "", "")
	}()

	svc := New(Options{
		Direct:             true,
		InsecureSkipVerify: true,
		Endpoint:           "https://" + ln.Addr().String() + "/v1/publishers/google/models/",
		Settings:           func() config.ExpressSettings { return settings },
	})
	defer svc.Close()

	body := spool.NewLimited(256)
	defer func() { _ = body.Close() }()
	_, _ = io.WriteString(body, `{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`)

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	incoming := http.Header{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
		"User-Agent":   {"client-forward-preview/1.0"},
	}
	resp, _, openErr := svc.Open(probeCtx, Request{
		SingleAttempt:  true,
		UpstreamAPIKey: "loopback-probe-placeholder",
		Path:           "v1/projects/loopback-verify/locations/global/publishers/google/models/gemini-4-argon:generateContent",
		Model:          "gemini-4-argon",
		Action:         "generateContent",
		Headers:        incoming,
		ClientHeaders:  incoming,
		Body:           body,
	})
	if openErr != nil {
		return nil, openErr
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	mu.Lock()
	report := captured
	mu.Unlock()
	if !report.OK {
		return nil, fmt.Errorf("loopback target did not record handshake")
	}
	return &report, nil
}
