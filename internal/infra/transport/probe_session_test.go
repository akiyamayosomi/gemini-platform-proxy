package transport

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

type probeDialer struct {
	ProxyDialer
	dial func(context.Context, string, string) (net.Conn, error)
}

func (p probeDialer) CreateDialer(string, string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	return p.dial, func() {}, nil
}

func TestProbeConnectTimeoutStopsStalledDialAndTLS(t *testing.T) {
	for _, tlsStall := range []bool{false, true} {
		t.Run(map[bool]string{false: "dial", true: "TLS"}[tlsStall], func(t *testing.T) {
			var peer net.Conn
			dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
				if !tlsStall {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				var c net.Conn
				c, peer = net.Pipe()
				go func() { _, _ = io.Copy(io.Discard, peer) }()
				return c, nil
			}
			sess, err := NewNetworkClient(probeDialer{dial: dial}).CreateProbeSession(2, 80*time.Millisecond, "probe", "test")
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			_, _, err = sess.DoAndRead(ctx, "GET", "https://example.test", nil, nil)
			if peer != nil {
				peer.Close()
			}
			if err == nil || time.Since(start) > time.Second {
				t.Fatal("connection phase not bounded", err, time.Since(start))
			}
		})
	}
}

func TestProbeConnectDeadlineDoesNotLimitResponseReads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(180 * time.Millisecond)
		_, _ = io.WriteString(w, "token")
	}))
	defer server.Close()
	var dialer net.Dialer
	netClient := NewNetworkClient(probeDialer{dial: dialer.DialContext})
	for _, logging := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "logged"}[logging], func(t *testing.T) {
			if logging {
				netClient.SetHTTPLogRecorder(&fakeRecorder{enabled: true})
			}
			sess, err := netClient.CreateProbeSession(2, 80*time.Millisecond, "probe", "test")
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for range 2 {
				status, body, err := sess.DoAndRead(ctx, "GET", server.URL, nil, nil)
				if err != nil || status != 200 || string(body) != "token" {
					t.Fatal("connection budget leaked into verification", status, err)
				}
			}
		})
	}
}

func TestProbeResponseStillUsesWholeVerificationDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	var dialer net.Dialer
	sess, err := NewNetworkClient(probeDialer{dial: dialer.DialContext}).CreateProbeSession(2, time.Second, "probe", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, _, err = sess.DoAndRead(ctx, "GET", server.URL, nil, nil)
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("verification deadline ignored", err)
	}
}

func TestProbeTLSReadyReleasesDeadlineForHTTP1AndHTTP2(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "HTTP1", true: "HTTP2"}[h2], func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(300 * time.Millisecond)
				_, _ = io.WriteString(w, "token")
			}))
			server.EnableHTTP2 = h2
			server.StartTLS()
			defer server.Close()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			var dialer net.Dialer
			client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), tls_client.WithTimeoutSeconds(2), tls_client.WithClientProfile(profiles.Chrome_144), tls_client.WithTransportOptions(&tls_client.TransportOptions{RootCAs: roots}), tls_client.WithDialContext(probeConnectDialer(dialer.DialContext, 150*time.Millisecond)))
			if err != nil {
				t.Fatal(err)
			}
			sess := &Session{client: client, rec: nopHTTPLogRecorder{}, probeConnectTimeout: 150 * time.Millisecond}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for range 2 {
				response, err := sess.Do(ctx, "GET", server.URL, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || string(body) != "token" || response.ProtoMajor != map[bool]int{false: 1, true: 2}[h2] {
					t.Fatal(response.Proto, err, string(body))
				}
			}
		})
	}
}
