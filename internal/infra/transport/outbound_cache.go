package transport

import (
	"container/list"
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const outboundCacheCapacity = 128
const outboundIdleTTL = 2 * time.Minute

type outboundPolicy struct {
	config.ConfigProvider
	force          bool
	iface, address string
}

func (p outboundPolicy) ForceNodeIPv6() bool       { return p.force }
func (p outboundPolicy) HostIPv6Interface() string { return p.iface }
func (p outboundPolicy) HostIPv6Address() string   { return p.address }
func captureOutboundPolicy(cfg config.ConfigProvider) outboundPolicy {
	p := outboundPolicy{ConfigProvider: cfg}
	if cfg != nil {
		p.force, p.iface, p.address = cfg.ForceNodeIPv6(), cfg.HostIPv6Interface(), cfg.HostIPv6Address()
	}
	return p
}

type outboundKey struct {
	uri, entry, iface, address string
	force                      bool
	generation                 uint64
}
type cachedOutbound struct {
	key       outboundKey
	idle      *list.Element
	node      *nodeBox
	err       error
	ready     chan struct{}
	refs      int
	idleSince time.Time
	retired   bool
}
type outboundCache struct {
	idle       list.List // oldest idle instance first; active instances never consume this budget
	mu         sync.Mutex
	entries    map[outboundKey]*cachedOutbound
	retired    map[*cachedOutbound]struct{} // active leases removed from route lookup
	capacity   int
	ttl        time.Duration
	closed     bool
	stop       chan struct{}
	done       chan struct{}
	generation func() uint64
}

func newOutboundCache(generation func() uint64) *outboundCache {
	c := &outboundCache{entries: make(map[outboundKey]*cachedOutbound), retired: make(map[*cachedOutbound]struct{}), capacity: outboundCacheCapacity, ttl: outboundIdleTTL, stop: make(chan struct{}), done: make(chan struct{}), generation: generation}
	go func() {
		defer close(c.done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				c.prune(time.Now())
			case <-c.stop:
				return
			}
		}
	}()
	return c
}

func closeNodeBox(node *nodeBox) {
	if node != nil && node.closed.CompareAndSwap(false, true) {
		_ = node.box.Close()
	}
}

func buildCachedOutbound(build func() (*nodeBox, error)) (node *nodeBox, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("outbound initialization panic: %v", recovered)
		}
	}()
	node, err = build()
	if err == nil && node == nil {
		err = fmt.Errorf("outbound initialization returned no instance")
	}
	return node, err
}

func (c *outboundCache) prune(now time.Time) {
	var closeNodes []*nodeBox
	generation := c.generation()
	c.mu.Lock()
	for key, entry := range c.entries {
		if key.generation != generation || (entry.refs == 0 && now.Sub(entry.idleSince) >= c.ttl) {
			delete(c.entries, key)
			if entry.idle != nil {
				c.idle.Remove(entry.idle)
				entry.idle = nil
			}
			entry.retired = true
			if entry.refs == 0 {
				closeNodes = append(closeNodes, entry.node)
			} else {
				c.retired[entry] = struct{}{}
			}
		}
	}
	c.mu.Unlock()
	for _, node := range closeNodes {
		closeNodeBox(node)
	}
}

func (c *outboundCache) acquire(key outboundKey, build func() (*nodeBox, error)) (*nodeBox, func(), error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, nil, fmt.Errorf("outbound cache stopped")
	}
	entry := c.entries[key]
	if entry == nil {
		// 在途与正在初始化的路由均注册到表中，保证并发请求共享同一次单飞构建。
		entry = &cachedOutbound{key: key, ready: make(chan struct{}), refs: 1}
		c.entries[key] = entry
		c.mu.Unlock()
		node, err := buildCachedOutbound(build)
		c.mu.Lock()
		entry.node, entry.err = node, err
		if err != nil || c.closed || key.generation != c.generation() {
			if c.entries[key] == entry {
				delete(c.entries, key)
			}
			entry.retired = true
			c.retired[entry] = struct{}{}
		}
		if c.closed && err == nil {
			entry.err = fmt.Errorf("outbound cache stopped")
		}
		close(entry.ready)
		c.mu.Unlock()
	} else {
		if entry.idle != nil {
			c.idle.Remove(entry.idle)
			entry.idle = nil
		}
		entry.refs++
		c.mu.Unlock()
		<-entry.ready
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			var nodes []*nodeBox
			c.mu.Lock()
			entry.refs--
			if entry.refs == 0 {
				if entry.retired {
					delete(c.retired, entry)
					nodes = append(nodes, entry.node)
				} else {
					entry.idleSince = time.Now()
					entry.idle = c.idle.PushBack(entry)
					for c.idle.Len() > max(0, c.capacity) {
						old := c.idle.Front().Value.(*cachedOutbound)
						c.idle.Remove(old.idle)
						old.idle = nil
						delete(c.entries, old.key)
						old.retired = true
						nodes = append(nodes, old.node)
					}
				}
			}
			c.mu.Unlock()
			for _, node := range nodes {
				closeNodeBox(node)
			}
		})
	}
	if entry.err != nil {
		release()
		return nil, nil, entry.err
	}
	return entry.node, release, nil
}

func (c *outboundCache) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.stop)
	var nodes []*nodeBox
	for key, entry := range c.entries {
		entry.retired = true
		nodes = append(nodes, entry.node)
		delete(c.entries, key)
	}
	c.idle.Init()
	for entry := range c.retired {
		nodes = append(nodes, entry.node)
	}
	clear(c.retired)
	c.mu.Unlock()
	for _, node := range nodes {
		closeNodeBox(node)
	}
	<-c.done
}

// outboundLease 管理单次会话借用的连接集合，关闭时仅断开自身连接并归还底层实例引用。
type outboundLease struct {
	mu          sync.Mutex
	node        *nodeBox
	release     func()
	closed      bool
	connections map[*leasedConn]struct{}
	ctx         context.Context
	cancel      context.CancelFunc
}
type leasedConn struct {
	net.Conn
	owner    *outboundLease
	once     sync.Once
	stopDial func()
}

func (c *leasedConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.stopDial != nil {
			c.stopDial()
		}
		err = c.Conn.Close()
		c.owner.mu.Lock()
		delete(c.owner.connections, c)
		c.owner.mu.Unlock()
	})
	return err
}

func newOutboundLease(node *nodeBox, release func()) *outboundLease {
	ctx, cancel := context.WithCancel(context.Background())
	return &outboundLease{node: node, release: release, connections: make(map[*leasedConn]struct{}), ctx: ctx, cancel: cancel}
}
func (l *outboundLease) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	l.cancel()
	connections := make([]*leasedConn, 0, len(l.connections))
	for conn := range l.connections {
		connections = append(connections, conn)
	}
	l.mu.Unlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
	l.release()
}
func (l *outboundLease) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed || l.node.closed.Load() {
		return nil, fmt.Errorf("node lease closed")
	}
	dialCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(secondHopDialTimeout, cancel)
	stop := context.AfterFunc(l.ctx, cancel)
	cleanup := func() { timer.Stop(); stop(); cancel() }
	handedOff := false
	defer func() {
		if !handedOff {
			cleanup()
		}
	}()
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result)
	go func() {
		conn, err := l.node.outbound.DialContext(dialCtx, network, addr)
		select {
		case ch <- result{conn, err}:
		case <-dialCtx.Done():
			if conn != nil {
				_ = conn.Close()
			}
		}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			if r.conn != nil {
				_ = r.conn.Close()
			}
			return nil, r.err
		}
		if r.conn == nil {
			return nil, fmt.Errorf("outbound returned no connection")
		}
		if err := dialCtx.Err(); err != nil {
			_ = r.conn.Close()
			return nil, err
		}
		// 停止建连定时器并将上下文取消函数移交连接持有，避免后续数据传输受建连超时影响。
		timer.Stop()
		wrapped := &leasedConn{Conn: r.conn, owner: l, stopDial: cleanup}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			_ = r.conn.Close()
			return nil, fmt.Errorf("node lease closed")
		}
		l.connections[wrapped] = struct{}{}
		l.mu.Unlock()
		handedOff = true
		return wrapped, nil
	case <-dialCtx.Done():
		return nil, fmt.Errorf("dial timeout after %v", secondHopDialTimeout)
	}
}

type noopBoxCloser struct{}

func (noopBoxCloser) Close() error { return nil }

// nativeOutbound 为 HTTP/HTTPS CONNECT、SOCKS5、SOCKS4/4a（以及 AnyTLS）节点提供标准库直通拨号实现；
// 支持 sing-box:// 独立出站、两跳前置代理与 IPv6 拨号策略，其余协议与传输层由 Xray-core 处理。
func nativeOutbound(n *ParsedNode, entry string, policy outboundPolicy) outboundDialer {
	if n == nil || policy.iface != "" || n.Transport != nil {
		return nil
	}
	switch n.Type {
	case "socks5":
		if n.TLS != nil && n.TLS.Enabled {
			return nil
		}
		if n.SOCKSVersion == "4" || n.SOCKSVersion == "4a" {
			return &socks4Outbound{
				server:   n.Server,
				port:     n.Port,
				version:  n.SOCKSVersion,
				username: n.Username,
				entry:    entry,
				policy:   policy,
			}
		}
		return &directSOCKS5Outbound{
			server:   n.Server,
			port:     n.Port,
			username: n.Username,
			password: n.Password,
			entry:    entry,
			policy:   policy,
		}
	case "http":
		if n.TLS != nil && (n.TLS.Reality != nil || n.TLS.ECH != nil) {
			return nil
		}
		var tlsCopy *TLSOptions
		if n.TLS != nil && n.TLS.Enabled {
			cp := *n.TLS
			tlsCopy = &cp
		}
		return &directHTTPOutbound{
			server:   n.Server,
			port:     n.Port,
			username: n.Username,
			password: n.Password,
			tlsOpts:  tlsCopy,
			entry:    entry,
			policy:   policy,
		}
	case "anytls":
		if n.Password == "" || n.TLS == nil || !n.TLS.Enabled || n.TLS.Reality != nil || n.TLS.ECH != nil {
			return nil
		}
		return newAnyTLSClient(n, entry, policy)
	}
	return nil
}
