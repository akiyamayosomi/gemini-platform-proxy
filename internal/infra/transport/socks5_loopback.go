package transport

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// dialNodeRawTCP 建立到代理节点自身的底层原始 TCP 连接：
// 统一处理 ForceNodeIPv6 AAAA 预解析、前置 SOCKS5 两跳隧道以及本地源 IP 绑定。
func dialNodeRawTCP(ctx context.Context, server string, port int, entry string, policy outboundPolicy) (net.Conn, error) {
	resolvedHost := server
	if policy.force && net.ParseIP(server) == nil {
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip6", server)
		if err != nil {
			return nil, fmt.Errorf("force_node_ipv6 resolve %q: %w", server, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("force_node_ipv6 resolve %q: no ipv6 address", server)
		}
		resolvedHost = ips[0].String()
	}
	targetAddr := net.JoinHostPort(resolvedHost, strconv.Itoa(port))
	if entry != "" {
		return dialViaSOCKS5(ctx, entry, "", "", targetAddr)
	}
	var d net.Dialer
	if policy.address != "" {
		if ip := net.ParseIP(policy.address); ip != nil {
			d.LocalAddr = &net.TCPAddr{IP: ip}
		}
	}
	return d.DialContext(ctx, "tcp", targetAddr)
}

// socks5DialFunc 返回一个直连指定 SOCKS5 地址的拨号函数。
// 用于自引用场景：第二跳 URI 与前置代理池内实例一致时，直接经回环 SOCKS 拨号。
func socks5DialFunc(socksAddr string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCtx, cancel := context.WithTimeout(ctx, secondHopDialTimeout)
		defer cancel()
		return dialViaSOCKS5(dialCtx, socksAddr, "", "", addr)
	}
}

// dialViaSOCKS5 使用纯 Go 标准库完成 RFC 1928 / RFC 1929 SOCKS5 TCP CONNECT 握手。
func dialViaSOCKS5(ctx context.Context, proxyAddr, username, password, targetAddr string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 dial to %s: %w", proxyAddr, err)
	}
	return handshakeSOCKS5OnConn(ctx, conn, username, password, targetAddr)
}

func handshakeSOCKS5OnConn(ctx context.Context, conn net.Conn, username, password, targetAddr string) (net.Conn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	handedOff := false
	defer func() {
		stopCancel()
		if !handedOff {
			_ = conn.Close()
		}
	}()

	// 1. 方法协商（无密码仅提供 0x00；有密码提供 0x00 与 0x02）
	var greet []byte
	if password != "" {
		greet = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greet = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greet); err != nil {
		return nil, fmt.Errorf("socks5 handshake write: %w", err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, fmt.Errorf("socks5 handshake read: %w", err)
	}
	if buf[0] != 0x05 {
		return nil, fmt.Errorf("socks5 invalid version: %d", buf[0])
	}
	switch buf[1] {
	case 0x00:
		// 无需认证
	case 0x02:
		if password == "" && username == "" {
			return nil, fmt.Errorf("socks5 server requires username/password auth")
		}
		if len(username) > 255 || len(password) > 255 {
			return nil, fmt.Errorf("socks5 credentials exceed 255 bytes")
		}
		authReq := make([]byte, 0, 3+len(username)+len(password))
		authReq = append(authReq, 0x01, byte(len(username)))
		authReq = append(authReq, username...)
		authReq = append(authReq, byte(len(password)))
		authReq = append(authReq, password...)
		if _, err := conn.Write(authReq); err != nil {
			return nil, fmt.Errorf("socks5 auth write: %w", err)
		}
		authResp := make([]byte, 2)
		if _, err := io.ReadFull(conn, authResp); err != nil {
			return nil, fmt.Errorf("socks5 auth read: %w", err)
		}
		if authResp[1] != 0x00 {
			return nil, fmt.Errorf("socks5 authentication failed: status=%d", authResp[1])
		}
	default:
		return nil, fmt.Errorf("socks5 handshake rejected: method=%d", buf[1])
	}

	// 2. CONNECT 请求
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 target parse: %w", err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("socks5 invalid target port: %q", portStr)
	}

	var atyp byte
	var addrBytes []byte
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			atyp = 0x01
			addrBytes = ip4
		} else {
			atyp = 0x04
			addrBytes = ip.To16()
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("socks5 target domain too long")
		}
		atyp = 0x03
		addrBytes = []byte(host)
	}

	req := make([]byte, 0, 6+len(addrBytes))
	req = append(req, 0x05, 0x01, 0x00, atyp)
	if atyp == 0x03 {
		req = append(req, byte(len(addrBytes)))
	}
	req = append(req, addrBytes...)
	req = append(req, byte(portNum>>8), byte(portNum))

	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("socks5 connect write: %w", err)
	}

	resp := make([]byte, 4)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("socks5 connect read: %w", err)
	}
	if resp[1] != 0x00 {
		return nil, fmt.Errorf("socks5 connect failed: code=%d", resp[1])
	}

	restLen := 0
	switch resp[3] {
	case 0x01:
		restLen = 4
	case 0x03:
		domainLenBuf := make([]byte, 1)
		if _, err := io.ReadFull(conn, domainLenBuf); err != nil {
			return nil, fmt.Errorf("socks5 response domain length read: %w", err)
		}
		restLen = int(domainLenBuf[0])
	case 0x04:
		restLen = 16
	default:
		return nil, fmt.Errorf("socks5 unknown response atyp: %d", resp[3])
	}
	rest := make([]byte, restLen+2)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return nil, fmt.Errorf("socks5 response read: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	handedOff = true
	return conn, nil
}

// handshakeSOCKS4OnConn 使用纯 Go 标准库完成 SOCKS4 / SOCKS4a TCP CONNECT 握手。
func handshakeSOCKS4OnConn(ctx context.Context, conn net.Conn, version, userID, targetAddr string) (net.Conn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	handedOff := false
	defer func() {
		stopCancel()
		if !handedOff {
			_ = conn.Close()
		}
	}()

	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("socks4 target parse: %w", err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("socks4 invalid target port: %q", portStr)
	}

	var ip4 [4]byte
	var domainSuffix []byte
	if parsedIP := net.ParseIP(host); parsedIP != nil {
		v4 := parsedIP.To4()
		if v4 == nil {
			return nil, fmt.Errorf("socks4 does not support IPv6 destination %q", host)
		}
		copy(ip4[:], v4)
	} else if version == "4a" {
		ip4 = [4]byte{0, 0, 0, 1}
		domainSuffix = append([]byte(host), 0x00)
	} else {
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil || len(addrs) == 0 {
			return nil, fmt.Errorf("socks4 resolve %q: %w", host, err)
		}
		ip4 = addrs[0].As4()
	}

	req := make([]byte, 0, 9+len(userID)+len(domainSuffix))
	req = append(req, 0x04, 0x01, byte(portNum>>8), byte(portNum))
	req = append(req, ip4[:]...)
	req = append(req, []byte(userID)...)
	req = append(req, 0x00)
	req = append(req, domainSuffix...)

	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("socks4 connect write: %w", err)
	}
	resp := make([]byte, 8)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("socks4 connect read: %w", err)
	}
	if resp[1] != 90 {
		return nil, fmt.Errorf("socks4 connect rejected: code=%d", resp[1])
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	handedOff = true
	return conn, nil
}

// bufferedConn 无损保留 HTTP CONNECT 响应头之后同包预读进 bufio.Reader 的隧道字节。
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

// dialViaHTTPConnect 使用纯 Go 标准库完成 HTTP CONNECT 隧道建立（含可选 Proxy-Authorization）。
func dialViaHTTPConnect(ctx context.Context, proxyAddr, username, password, targetAddr string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("http proxy dial to %s: %w", proxyAddr, err)
	}
	return handshakeHTTPConnectOnConn(ctx, conn, username, password, targetAddr)
}

func handshakeHTTPConnectOnConn(ctx context.Context, conn net.Conn, username, password, targetAddr string) (net.Conn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	handedOff := false
	defer func() {
		stopCancel()
		if !handedOff {
			_ = conn.Close()
		}
	}()

	reqStr := "CONNECT " + targetAddr + " HTTP/1.1\r\nHost: " + targetAddr + "\r\n"
	if password != "" {
		token := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		reqStr += "Proxy-Authorization: Basic " + token + "\r\n"
	}
	reqStr += "\r\n"

	if _, err := io.WriteString(conn, reqStr); err != nil {
		return nil, fmt.Errorf("http connect write: %w", err)
	}

	br := bufio.NewReader(conn)
	connectReq := &http.Request{Method: http.MethodConnect}
	resp, err := http.ReadResponse(br, connectReq)
	if err != nil {
		return nil, fmt.Errorf("http connect read response: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http connect failed: %s", resp.Status)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	handedOff = true
	if n := br.Buffered(); n > 0 {
		prefix := make([]byte, n)
		_, _ = io.ReadFull(br, prefix)
		return &bufferedConn{
			Conn: conn,
			r:    io.MultiReader(newBytesSliceReader(prefix), conn),
		}, nil
	}
	return conn, nil
}

func parsePinnedCertHashes(raw string) ([][32]byte, error) {
	var pins [][32]byte
	for part := range strings.SplitSeq(raw, ",") {
		cleaned := strings.ReplaceAll(strings.TrimSpace(part), ":", "")
		if cleaned == "" {
			continue
		}
		decoded, err := hex.DecodeString(cleaned)
		if err != nil || len(decoded) != sha256.Size {
			return nil, fmt.Errorf("invalid pinnedPeerCertSha256 %q", part)
		}
		var arr [32]byte
		copy(arr[:], decoded)
		pins = append(pins, arr)
	}
	if len(pins) == 0 {
		return nil, fmt.Errorf("empty pinnedPeerCertSha256")
	}
	return pins, nil
}

func makePinnedCertVerifier(pins [][32]byte) func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		for _, raw := range rawCerts {
			sum := sha256.Sum256(raw)
			for _, pin := range pins {
				if hmac.Equal(sum[:], pin[:]) {
					return nil
				}
			}
		}
		return fmt.Errorf("tls peer certificate sha256 does not match pinned fingerprint")
	}
}

func handshakeStdTLSOnConn(ctx context.Context, rawConn net.Conn, defaultServer string, tlsOpts *TLSOptions, nextProtos []string) (net.Conn, error) {
	tlsCfg := &tls.Config{
		ServerName: firstNonEmpty(tlsOpts.ServerName, defaultServer),
		NextProtos: nextProtos,
	}
	if pcs := strings.TrimSpace(tlsOpts.PinnedPeerCertSha256); pcs != "" {
		pins, err := parsePinnedCertHashes(pcs)
		if err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = makePinnedCertVerifier(pins)
	} else {
		tlsCfg.InsecureSkipVerify = tlsOpts.Insecure
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	tlsConn := tls.Client(rawConn, tlsCfg)
	err := tlsConn.HandshakeContext(ctx)
	stopCancel()
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("tls handshake with proxy: %w", err)
	}
	_ = rawConn.SetDeadline(time.Time{})
	return tlsConn, nil
}

type bytesSliceReader struct {
	b []byte
}

func newBytesSliceReader(b []byte) *bytesSliceReader {
	return &bytesSliceReader{b: b}
}

func (r *bytesSliceReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

type directHTTPOutbound struct {
	server   string
	port     int
	username string
	password string
	tlsOpts  *TLSOptions
	entry    string
	policy   outboundPolicy
}

func (o *directHTTPOutbound) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("http proxy does not support network %q", network)
	}
	conn, err := dialNodeRawTCP(ctx, o.server, o.port, o.entry, o.policy)
	if err != nil {
		return nil, fmt.Errorf("http proxy dial to %s:%d: %w", o.server, o.port, err)
	}
	if o.tlsOpts != nil && o.tlsOpts.Enabled {
		conn, err = handshakeStdTLSOnConn(ctx, conn, o.server, o.tlsOpts, []string{"http/1.1"})
		if err != nil {
			return nil, err
		}
	}
	return handshakeHTTPConnectOnConn(ctx, conn, o.username, o.password, addr)
}

type directSOCKS5Outbound struct {
	server   string
	port     int
	username string
	password string
	entry    string
	policy   outboundPolicy
}

func (o *directSOCKS5Outbound) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("direct socks5 fast-path only supports tcp, got %q", network)
	}
	conn, err := dialNodeRawTCP(ctx, o.server, o.port, o.entry, o.policy)
	if err != nil {
		return nil, fmt.Errorf("socks5 dial to %s:%d: %w", o.server, o.port, err)
	}
	return handshakeSOCKS5OnConn(ctx, conn, o.username, o.password, addr)
}

type socks4Outbound struct {
	server   string
	port     int
	version  string
	username string
	entry    string
	policy   outboundPolicy
}

func (o *socks4Outbound) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("socks4 does not support network %q", network)
	}
	conn, err := dialNodeRawTCP(ctx, o.server, o.port, o.entry, o.policy)
	if err != nil {
		return nil, err
	}
	return handshakeSOCKS4OnConn(ctx, conn, o.version, o.username, addr)
}

type nativeLoopbackSocksServer struct {
	ln     net.Listener
	dialer outboundDialer
	closed atomic.Bool
	wg     sync.WaitGroup
}

func startNativeSOCKS5Loopback(dialer outboundDialer) (boxCloser, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		if c, ok := dialer.(boxCloser); ok {
			_ = c.Close()
		}
		return nil, "", fmt.Errorf("native entry proxy listen failed: %w", err)
	}
	s := &nativeLoopbackSocksServer{
		ln:     ln,
		dialer: dialer,
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, ln.Addr().String(), nil
}

func (s *nativeLoopbackSocksServer) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return net.ErrClosed
	}
	err := s.ln.Close()
	if c, ok := s.dialer.(boxCloser); ok {
		_ = c.Close()
	}
	s.wg.Wait()
	return err
}

func (s *nativeLoopbackSocksServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serveConn(conn)
	}
}

func (s *nativeLoopbackSocksServer) serveConn(inConn net.Conn) {
	defer func() { _ = inConn.Close() }()
	_ = inConn.SetDeadline(time.Now().Add(secondHopDialTimeout))

	var hdr [2]byte
	if _, err := io.ReadFull(inConn, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(inConn, methods); err != nil {
		return
	}
	if _, err := inConn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var req [4]byte
	if _, err := io.ReadFull(inConn, req[:]); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		_, _ = inConn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	var host string
	switch req[3] {
	case 0x01:
		var ip4 [4]byte
		if _, err := io.ReadFull(inConn, ip4[:]); err != nil {
			return
		}
		host = net.IP(ip4[:]).String()
	case 0x03:
		var dlen [1]byte
		if _, err := io.ReadFull(inConn, dlen[:]); err != nil {
			return
		}
		dom := make([]byte, int(dlen[0]))
		if _, err := io.ReadFull(inConn, dom); err != nil {
			return
		}
		host = string(dom)
	case 0x04:
		var ip6 [16]byte
		if _, err := io.ReadFull(inConn, ip6[:]); err != nil {
			return
		}
		host = net.IP(ip6[:]).String()
	default:
		_, _ = inConn.Write([]byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(inConn, portBuf[:]); err != nil {
		return
	}
	port := int(portBuf[0])<<8 | int(portBuf[1])
	target := net.JoinHostPort(host, strconv.Itoa(port))

	ctx, cancel := context.WithTimeout(context.Background(), secondHopDialTimeout)
	outConn, err := s.dialer.DialContext(ctx, "tcp", target)
	cancel()
	if err != nil {
		_, _ = inConn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer func() { _ = outConn.Close() }()

	if _, err := inConn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	_ = inConn.SetDeadline(time.Time{})

	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(outConn, inConn)
		_ = outConn.Close()
		close(done)
	}()
	_, _ = io.Copy(inConn, outConn)
	_ = inConn.Close()
	<-done
}
