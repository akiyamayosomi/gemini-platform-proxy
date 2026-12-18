package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func TestVerifyNodeConnectivityAndDownloadThreshold(t *testing.T) {
	for _, tt := range []struct {
		name      string
		probeErr  error
		rates     []float64
		wantSizes []int64
		wantOK    bool
	}{
		{name: "connectivity fails first", probeErr: errors.New("unavailable")},
		{name: "just above threshold", rates: []float64{1.01}, wantSizes: []int64{nodeSpeedFirstBytes}, wantOK: true},
		{name: "slow", rates: []float64{0.79}, wantSizes: []int64{nodeSpeedFirstBytes}},
		{name: "lower band boundary", rates: []float64{0.8, 1.0}, wantSizes: []int64{nodeSpeedFirstBytes, nodeSpeedRetestBytes}, wantOK: true},
		{name: "upper band boundary", rates: []float64{1.0, 0.99}, wantSizes: []int64{nodeSpeedFirstBytes, nodeSpeedRetestBytes}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var sizes []int64
			sess := &transport.Session{}
			probeChecked := false
			deps := ServerDeps{
				ConnectivityProbe: func(_ context.Context, used *transport.Session) error {
					probeChecked = used == sess
					return tt.probeErr
				},
				NodeDownload: func(_ context.Context, used *transport.Session, size int64) (float64, error) {
					if !probeChecked || used != sess || len(sizes) >= len(tt.rates) {
						t.Fatal("unexpected download")
					}
					rate := tt.rates[len(sizes)]
					sizes = append(sizes, size)
					return rate, nil
				},
			}
			_, err := verifyNode(t.Context(), deps, sess, time.Second)
			if (err == nil) != tt.wantOK || !slices.Equal(sizes, tt.wantSizes) {
				t.Fatalf("got sizes=%v err=%v", sizes, err)
			}
		})
	}
}

func TestDownloadSampleStreamsBodyAndSkipsSourceErrors(t *testing.T) {
	const size = 2_000_000
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("sample must request uncompressed bytes")
		}
		if r.URL.Path == "/busy" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Length", "2000000")
		var chunk [20_000]byte
		for range size / len(chunk) {
			if _, err := w.Write(chunk[:]); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	sess, err := transport.NewNetworkClient(nil).CreateSession(5, "", "test-speed")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	rate, err := measureDownloadSample(t.Context(), sess, server.URL, size)
	if err != nil || rate <= 0 {
		t.Fatalf("invalid rate %f or error %v", rate, err)
	}
	if _, err := measureDownloadSample(t.Context(), sess, server.URL+"/busy", size); !errors.Is(err, errNodeSpeedSource) {
		t.Fatalf("expected a source error, got %v", err)
	}
}

func TestProbeConnectivityURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(http.StatusNoContent)
		case "/200":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer server.Close()
	sess, err := transport.NewNetworkClient(nil).CreateSession(5, "", "test-connectivity")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := probeConnectivityURL(t.Context(), sess, server.URL+"/204"); err != nil {
		t.Fatalf("204 should succeed, got %v", err)
	}
	if err := probeConnectivityURL(t.Context(), sess, server.URL+"/200"); err != nil {
		t.Fatalf("200 should succeed, got %v", err)
	}
	if err := probeConnectivityURL(t.Context(), sess, server.URL+"/502"); err == nil {
		t.Fatal("502 must fail connectivity probe")
	}
}
