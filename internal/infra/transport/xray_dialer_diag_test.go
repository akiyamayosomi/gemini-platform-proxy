package transport

import (
	"context"
	"net"
	"testing"
	"time"
)

// TestDialerBlackhole_ClientTimeoutNotEnforced_Repro verifies that blackhole
// SOCKS5 exit nodes fail within the 15s secondHopDialTimeout budget instead of
// hanging indefinitely when tls-client performs HTTP/2 dial.
func TestDialerBlackhole_ClientTimeoutNotEnforced_Repro(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	doneLn := make(chan struct{})
	defer close(doneLn)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				<-doneLn
			}(conn)
		}
	}()

	blackholeURI := "socks5://" + ln.Addr().String()

	dialer := NewXrayDialer(&fakeCfg{}, DialerDeps{})
	defer dialer.StopAll()
	netClient := NewNetworkClient(dialer)

	sess, err := netClient.CreateSession(15, blackholeURI, "diag-repro")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	defer func() {
		done := make(chan struct{}, 1)
		go func() {
			sess.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resultCh := make(chan struct {
		elapsed time.Duration
		err     error
	}, 1)

	start := time.Now()
	go func() {
		_, reqErr := sess.Do(ctx, "GET", "https://www.google.com/", nil, nil)
		resultCh <- struct {
			elapsed time.Duration
			err     error
		}{time.Since(start), reqErr}
	}()

	var elapsed time.Duration
	select {
	case res := <-resultCh:
		elapsed = res.elapsed
		t.Logf("elapsed=%v, err=%v", elapsed, res.err)
	case <-ctx.Done():
		elapsed = time.Since(start)
		t.Logf("protection ctx expired at %v", elapsed)
	}

	if elapsed > 16*time.Second {
		t.Errorf("elapsed=%v > 16s (secondHopDialTimeout 15s not enforced during HTTP/2 dial)", elapsed)
	}
}
