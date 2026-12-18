package transport

import (
	"container/list"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/apernet/quic-go"
	"github.com/xtls/xray-core/transport/internet/finalmask/salamander"
	"golang.org/x/sync/singleflight"
)

const (
	insecureCertPinCacheCapacity = 4096
	insecureCertProbeTimeout     = 5 * time.Second
)

type certPinCacheKey struct {
	proto     string
	server    string
	port      int
	sni       string
	alpn      string
	entryAddr string
	forceIPv6 bool
	localAddr string
	obfs      string
	obfsPass  string
}

type certPinCacheEntry struct {
	key certPinCacheKey
	pin string
}

type certPinLRU struct {
	mu       sync.Mutex
	capacity int
	order    list.List
	items    map[certPinCacheKey]*list.Element
	group    singleflight.Group
}

//nolint:gochecknoglobals // Shared process-wide bounded TOFU certificate SHA-256 fingerprint cache
var insecureCertPinCache = newCertPinLRU(insecureCertPinCacheCapacity)

func newCertPinLRU(capacity int) *certPinLRU {
	return &certPinLRU{
		capacity: capacity,
		items:    make(map[certPinCacheKey]*list.Element),
	}
}

func (c *certPinLRU) get(key certPinCacheKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return "", false
	}
	c.order.MoveToBack(elem)
	return elem.Value.(*certPinCacheEntry).pin, true
}

func (c *certPinLRU) put(key certPinCacheKey, pin string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		elem.Value.(*certPinCacheEntry).pin = pin
		c.order.MoveToBack(elem)
		return
	}
	elem := c.order.PushBack(&certPinCacheEntry{key: key, pin: pin})
	c.items[key] = elem
	for c.order.Len() > c.capacity {
		front := c.order.Front()
		if front == nil {
			break
		}
		c.order.Remove(front)
		delete(c.items, front.Value.(*certPinCacheEntry).key)
	}
}

func (c *certPinLRU) getOrProbe(key certPinCacheKey, sfKey string, probe func() (string, error)) (string, error) {
	if pin, ok := c.get(key); ok {
		return pin, nil
	}
	val, err, _ := c.group.Do(sfKey, func() (any, error) {
		if pin, ok := c.get(key); ok {
			return pin, nil
		}
		pin, err := probe()
		if err != nil {
			return "", err
		}
		c.put(key, pin)
		return pin, nil
	})
	if err != nil {
		return "", err
	}
	return val.(string), nil
}

func alpnOrDefault(alpn, fallback []string) []string {
	if len(alpn) > 0 {
		out := make([]string, len(alpn))
		copy(out, alpn)
		return out
	}
	if len(fallback) > 0 {
		out := make([]string, len(fallback))
		copy(out, fallback)
		return out
	}
	return nil
}

func needsInsecureCertPinProbe(n *ParsedNode) bool {
	return n != nil &&
		n.TLS != nil &&
		n.TLS.Enabled &&
		n.TLS.Reality == nil &&
		n.TLS.Insecure &&
		strings.TrimSpace(n.TLS.PinnedPeerCertSha256) == ""
}

func populateInsecureCertPin(ctx context.Context, ob *xrayOutboundConfig, n *ParsedNode, entryAddr string, policy outboundPolicy) error {
	if ob == nil || ob.StreamSettings == nil || ob.StreamSettings.TLSSettings == nil || !needsInsecureCertPinProbe(n) {
		return nil
	}
	sni := firstNonEmpty(n.TLS.ServerName, n.Server)
	proto := "tcp"
	var alpn []string
	if n.Type == "hysteria2" {
		proto = "quic"
		alpn = alpnOrDefault(n.TLS.ALPN, []string{"h3"})
	} else {
		alpn = alpnOrDefault(n.TLS.ALPN, nil)
	}

	key := certPinCacheKey{
		proto:     proto,
		server:    n.Server,
		port:      n.Port,
		sni:       sni,
		alpn:      strings.Join(alpn, ","),
		entryAddr: entryAddr,
		forceIPv6: policy.force,
		localAddr: policy.address,
		obfs:      strings.ToLower(strings.TrimSpace(n.Obfs)),
		obfsPass:  n.ObfsPassword,
	}
	sfKey := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%t|%s|%s|%s",
		key.proto, key.server, key.port, key.sni, key.alpn, key.entryAddr, key.forceIPv6, key.localAddr, key.obfs, key.obfsPass)

	pinHex, err := insecureCertPinCache.getOrProbe(key, sfKey, func() (string, error) {
		probeCtx, cancel := context.WithTimeout(ctx, insecureCertProbeTimeout)
		defer cancel()
		if n.Type == "hysteria2" {
			return probeQUICPeerCertPin(probeCtx, n, sni, alpn, entryAddr, policy)
		}
		return probeTCPPeerCertPin(probeCtx, n, sni, alpn, entryAddr, policy)
	})
	if err != nil {
		return fmt.Errorf("probe peer cert sha256 for %s: %w", RedactURI(n.RawURI), err)
	}
	ob.StreamSettings.TLSSettings.PinnedPeerCertSha256 = pinHex
	ob.StreamSettings.TLSSettings.VerifyPeerCertByName = ""
	return nil
}

func probeTCPPeerCertPin(ctx context.Context, n *ParsedNode, sni string, alpn []string, entryAddr string, policy outboundPolicy) (string, error) {
	rawConn, err := dialNodeRawTCP(ctx, n.Server, n.Port, entryAddr, policy)
	if err != nil {
		return "", err
	}
	defer func() { _ = rawConn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopCancel()

	tlsConn := tls.Client(rawConn, &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: true,
		NextProtos:         alpn,
	})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return "", err
	}
	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 || len(certs[0].Raw) == 0 {
		return "", fmt.Errorf("no peer certificates presented")
	}
	sum := sha256.Sum256(certs[0].Raw)
	_ = tlsConn.Close()
	return hex.EncodeToString(sum[:]), nil
}

func resolveQUICTargetUDPAddr(ctx context.Context, server string, port int, forceIPv6 bool) (*net.UDPAddr, error) {
	if ip := net.ParseIP(server); ip != nil {
		if forceIPv6 && ip.To4() != nil {
			return nil, fmt.Errorf("force_node_ipv6 enabled for ipv4 literal %q", server)
		}
		return &net.UDPAddr{IP: ip, Port: port}, nil
	}
	network := "ip"
	if forceIPv6 {
		network = "ip6"
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, network, server)
	if err != nil {
		return nil, fmt.Errorf("resolve quic server %q: %w", server, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve quic server %q: no ip addresses", server)
	}
	return &net.UDPAddr{IP: net.IP(ips[0].AsSlice()), Port: port}, nil
}

type salamanderProbePacketConn struct {
	net.PacketConn
	obfs *salamander.SalamanderObfuscator
}

func (c *salamanderProbePacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	buf := make([]byte, len(p)+8)
	for {
		n, addr, err := c.PacketConn.ReadFrom(buf)
		if err != nil {
			return 0, addr, err
		}
		if n <= 8 {
			continue
		}
		outLen := c.obfs.Deobfuscate(buf[:n], p)
		if outLen <= 0 {
			continue
		}
		return outLen, addr, nil
	}
}

func (c *salamanderProbePacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	buf := make([]byte, len(p)+8)
	outLen := c.obfs.Obfuscate(p, buf)
	if _, err := c.PacketConn.WriteTo(buf[:outLen], addr); err != nil {
		return 0, err
	}
	return len(p), nil
}

func probeQUICPeerCertPin(ctx context.Context, n *ParsedNode, sni string, alpn []string, entryAddr string, policy outboundPolicy) (string, error) {
	if entryAddr != "" {
		return "", fmt.Errorf("quic cert pin probe does not support chained entry %q", entryAddr)
	}
	udpAddr, err := resolveQUICTargetUDPAddr(ctx, n.Server, n.Port, policy.force)
	if err != nil {
		return "", err
	}

	var pktConn net.PacketConn
	if policy.address != "" {
		if localIP := net.ParseIP(policy.address); localIP != nil {
			pktConn, err = net.ListenUDP("udp", &net.UDPAddr{IP: localIP, Port: 0})
		}
	}
	if pktConn == nil && err == nil {
		listenNet := "udp"
		if udpAddr.IP.To4() != nil {
			listenNet = "udp4"
		} else {
			listenNet = "udp6"
		}
		pktConn, err = net.ListenPacket(listenNet, "")
	}
	if err != nil {
		return "", fmt.Errorf("listen local udp for quic probe: %w", err)
	}
	rawUDP := pktConn
	defer func() { _ = rawUDP.Close() }()

	if strings.EqualFold(n.Obfs, "salamander") && n.ObfsPassword != "" {
		obfs, obfsErr := salamander.NewSalamanderObfuscator([]byte(n.ObfsPassword))
		if obfsErr != nil {
			return "", fmt.Errorf("init salamander obfuscator: %w", obfsErr)
		}
		pktConn = &salamanderProbePacketConn{PacketConn: pktConn, obfs: obfs}
	}

	tr := &quic.Transport{
		Conn:                  pktConn,
		ConnectionIDGenerator: quic.ZeroLengthConnectionIDGenerator{},
	}
	defer func() { _ = tr.Close() }()

	tlsCfg := &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: true,
		NextProtos:         alpn,
	}
	quicCfg := &quic.Config{
		MaxIdleTimeout:       insecureCertProbeTimeout,
		HandshakeIdleTimeout: insecureCertProbeTimeout,
		ChromeParrot:         true,
		EnableDatagrams:      true,
		DisablePathManager:   true,
	}
	qconn, err := tr.DialEarly(ctx, udpAddr, tlsCfg, quicCfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = qconn.CloseWithError(0, "") }()

	certs := qconn.ConnectionState().TLS.PeerCertificates
	if len(certs) == 0 || len(certs[0].Raw) == 0 {
		return "", fmt.Errorf("no peer certificates presented over quic")
	}
	sum := sha256.Sum256(certs[0].Raw)
	return hex.EncodeToString(sum[:]), nil
}
