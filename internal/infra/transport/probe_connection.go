package transport

import (
	"context"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// probeConnectConn 跟踪探测连接的握手超时状态（0=连接中，1=就绪，2=超时，3=已关闭）。
type probeConnectConn struct {
	net.Conn
	state     atomic.Uint32
	timer     *time.Timer
	closeOnce sync.Once
	closeErr  error
	cancel    context.CancelFunc
}

func newProbeConnectConn(conn net.Conn, wait time.Duration, cancel context.CancelFunc) *probeConnectConn {
	c := &probeConnectConn{Conn: conn, cancel: cancel}
	c.timer = time.AfterFunc(wait, func() {
		if c.state.CompareAndSwap(0, 2) {
			_ = c.closeSocket()
		}
	})
	return c
}

func (c *probeConnectConn) ready() {
	if c.state.CompareAndSwap(0, 1) {
		c.timer.Stop()
	}
}

func (c *probeConnectConn) closeSocket() error {
	c.closeOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		c.closeErr = c.Conn.Close()
	})
	return c.closeErr
}

func (c *probeConnectConn) Close() error {
	c.state.CompareAndSwap(0, 3)
	c.timer.Stop()
	return c.closeSocket()
}

func (c *probeConnectConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil && c.state.Load() == 2 {
		err = os.ErrDeadlineExceeded
	}
	return n, err
}

func (c *probeConnectConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil && c.state.Load() == 2 {
		err = os.ErrDeadlineExceeded
	}
	return n, err
}

func finishProbeConnect(conn net.Conn) {
	// tls-client's uTLS connection exposes the raw stream through NetConn.
	if tlsConn, ok := conn.(interface{ NetConn() net.Conn }); ok {
		conn = tlsConn.NetConn()
	}
	if probe, ok := conn.(*probeConnectConn); ok {
		probe.ready()
	}
}
