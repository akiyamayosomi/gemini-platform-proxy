package transport

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	xtls "github.com/xtls/xray-core/transport/internet/tls"
)

const (
	anytlsHeaderSize           = 7
	anytlsMaxFramePayload      = 32768
	anytlsMaxStreamBufferBytes = 16 * 1024 * 1024
	anytlsIdleSessionTimeout   = 60 * time.Second
	anytlsIdleSweepInterval    = 15 * time.Second
	anytlsMaxStreamsPerSession = 64
	anytlsControlWriteTimeout  = 5 * time.Second
	anytlsClientVersionBanner  = "v=2\nclient=anytls/0.0.11\npadding-md5="

	cmdWaste               uint8 = 0
	cmdSYN                 uint8 = 1
	cmdPSH                 uint8 = 2
	cmdFIN                 uint8 = 3
	cmdSettings            uint8 = 4
	cmdAlert               uint8 = 5
	cmdUpdatePaddingScheme uint8 = 6
	cmdSYNACK              uint8 = 7
	cmdHeartRequest        uint8 = 8
	cmdHeartResponse       uint8 = 9
	cmdServerSettings      uint8 = 10
)

const defaultAnyTLSPaddingSchemeRaw = "stop=8\n" +
	"0=30-30\n" +
	"1=100-400\n" +
	"2=400-500,c,500-1000,c,500-1000,c,500-1000,c,500-1000\n" +
	"3=9-9,500-1000\n" +
	"4=500-1000\n" +
	"5=500-1000\n" +
	"6=500-1000\n" +
	"7=500-1000"

type anytlsPaddingStep struct {
	check bool
	min   int
	max   int
}

type anytlsPaddingScheme struct {
	raw   []byte
	md5   string
	stop  uint32
	rules map[uint32][]anytlsPaddingStep
}

var defaultAnyTLSPaddingScheme = mustParseDefaultAnyTLSPaddingScheme()

func mustParseDefaultAnyTLSPaddingScheme() *anytlsPaddingScheme {
	scheme, err := parseAnyTLSPaddingScheme([]byte(defaultAnyTLSPaddingSchemeRaw))
	if err != nil {
		panic(err)
	}
	return scheme
}

func parseAnyTLSPaddingScheme(raw []byte) (*anytlsPaddingScheme, error) {
	rules := make(map[uint32][]anytlsPaddingStep)
	var stop uint32
	hasStop := false

	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if strings.EqualFold(k, "stop") {
			parsedStop, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid padding stop %q: %w", v, err)
			}
			stop = uint32(parsedStop)
			hasStop = true
			continue
		}
		pktIdx, err := strconv.ParseUint(k, 10, 32)
		if err != nil {
			continue
		}
		var steps []anytlsPaddingStep
		for seg := range strings.SplitSeq(v, ",") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if strings.EqualFold(seg, "c") {
				steps = append(steps, anytlsPaddingStep{check: true})
				continue
			}
			minStr, maxStr, hasDash := strings.Cut(seg, "-")
			if !hasDash {
				val, convErr := strconv.Atoi(seg)
				if convErr != nil || val < 0 || val > 65535 {
					return nil, fmt.Errorf("invalid padding size %q", seg)
				}
				steps = append(steps, anytlsPaddingStep{min: val, max: val})
				continue
			}
			minVal, err1 := strconv.Atoi(strings.TrimSpace(minStr))
			maxVal, err2 := strconv.Atoi(strings.TrimSpace(maxStr))
			if err1 != nil || err2 != nil || minVal < 0 || maxVal < minVal || maxVal > 65535 {
				return nil, fmt.Errorf("invalid padding range %q", seg)
			}
			steps = append(steps, anytlsPaddingStep{min: minVal, max: maxVal})
		}
		if len(steps) > 0 {
			rules[uint32(pktIdx)] = steps
		}
	}
	if !hasStop && len(rules) == 0 {
		return nil, errors.New("empty anytls padding scheme")
	}
	rawCopy := make([]byte, len(raw))
	copy(rawCopy, raw)
	sum := md5.Sum(rawCopy)
	return &anytlsPaddingScheme{
		raw:   rawCopy,
		md5:   hex.EncodeToString(sum[:]),
		stop:  stop,
		rules: rules,
	}, nil
}

func pickAnyTLSPaddingLen(minVal, maxVal int) int {
	if maxVal <= minVal {
		return minVal
	}
	return minVal + rand.IntN(maxVal-minVal+1)
}

func (s *anytlsPaddingScheme) packetZeroPadLen() int {
	if s == nil {
		return 30
	}
	steps := s.rules[0]
	for _, st := range steps {
		if !st.check {
			return pickAnyTLSPaddingLen(st.min, st.max)
		}
	}
	return 0
}

func appendAnyTLSFrame(dst []byte, cmd uint8, streamID uint32, data []byte) []byte {
	var hdr [anytlsHeaderSize]byte
	hdr[0] = cmd
	binary.BigEndian.PutUint32(hdr[1:5], streamID)
	binary.BigEndian.PutUint16(hdr[5:7], uint16(len(data)))
	dst = append(dst, hdr[:]...)
	dst = append(dst, data...)
	return dst
}

func encodeSOCKS5TargetAddr(targetAddr string) ([]byte, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("anytls target parse %q: %w", targetAddr, err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("anytls invalid target port %q", portStr)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			out := make([]byte, 1+4+2)
			out[0] = 0x01
			copy(out[1:5], ip4)
			binary.BigEndian.PutUint16(out[5:7], uint16(portNum))
			return out, nil
		}
		ip16 := ip.To16()
		out := make([]byte, 1+16+2)
		out[0] = 0x04
		copy(out[1:17], ip16)
		binary.BigEndian.PutUint16(out[17:19], uint16(portNum))
		return out, nil
	}
	if len(host) == 0 || len(host) > 255 {
		return nil, fmt.Errorf("anytls invalid target domain %q", host)
	}
	out := make([]byte, 2+len(host)+2)
	out[0] = 0x03
	out[1] = byte(len(host))
	copy(out[2:2+len(host)], host)
	binary.BigEndian.PutUint16(out[2+len(host):], uint16(portNum))
	return out, nil
}

func writeFullConn(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

// anytlsClient 实现 AnyTLS v2 客户端连接复用池（同时满足 outboundDialer 与 boxCloser）。
type anytlsClient struct {
	server   string
	port     int
	password string
	tlsOpts  TLSOptions
	entry    string
	policy   outboundPolicy

	schemePtr atomic.Pointer[anytlsPaddingScheme]

	mu       sync.Mutex
	sessions []*anytlsSession
	nextSeq  uint64
	closed   atomic.Bool
	stopCh   chan struct{}
}

func newAnyTLSClient(n *ParsedNode, entry string, policy outboundPolicy) *anytlsClient {
	var tlsOpts TLSOptions
	if n.TLS != nil {
		tlsOpts = *n.TLS
		tlsOpts.ALPN = slices.Clone(n.TLS.ALPN)
	}
	c := &anytlsClient{
		server:   n.Server,
		port:     n.Port,
		password: n.Password,
		tlsOpts:  tlsOpts,
		entry:    entry,
		policy:   policy,
		stopCh:   make(chan struct{}),
	}
	c.schemePtr.Store(defaultAnyTLSPaddingScheme)
	go c.idleSweepLoop()
	return c
}

func (c *anytlsClient) loadPaddingScheme() *anytlsPaddingScheme {
	if s := c.schemePtr.Load(); s != nil {
		return s
	}
	return defaultAnyTLSPaddingScheme
}

func (c *anytlsClient) updatePaddingScheme(raw []byte) {
	if parsed, err := parseAnyTLSPaddingScheme(raw); err == nil {
		c.schemePtr.Store(parsed)
	}
}

func (c *anytlsClient) idleSweepLoop() {
	ticker := time.NewTicker(anytlsIdleSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.evictIdleSessions(time.Now())
		case <-c.stopCh:
			return
		}
	}
}

func (c *anytlsClient) evictIdleSessions(now time.Time) {
	var expired []*anytlsSession
	c.mu.Lock()
	kept := c.sessions[:0]
	for _, s := range c.sessions {
		if s.isClosed() {
			continue
		}
		if s.isIdleExpired(now) {
			expired = append(expired, s)
			continue
		}
		kept = append(kept, s)
	}
	for i := len(kept); i < len(c.sessions); i++ {
		c.sessions[i] = nil
	}
	c.sessions = kept
	c.mu.Unlock()

	for _, s := range expired {
		s.closeWithError(net.ErrClosed)
	}
}

func (c *anytlsClient) removeSession(target *anytlsSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, s := range c.sessions {
		if s == target {
			last := len(c.sessions) - 1
			c.sessions[i] = c.sessions[last]
			c.sessions[last] = nil
			c.sessions = c.sessions[:last]
			return
		}
	}
}

func (c *anytlsClient) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return net.ErrClosed
	}
	close(c.stopCh)
	c.mu.Lock()
	sessions := c.sessions
	c.sessions = nil
	c.mu.Unlock()
	for _, s := range sessions {
		s.closeWithError(net.ErrClosed)
	}
	return nil
}

func (c *anytlsClient) pickReusableSession(now time.Time) *anytlsSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil
	}
	var bestIdle *anytlsSession
	var bestActive *anytlsSession
	kept := c.sessions[:0]
	for _, s := range c.sessions {
		if s.isClosed() {
			continue
		}
		if s.isIdleExpired(now) {
			go s.closeWithError(net.ErrClosed)
			continue
		}
		kept = append(kept, s)
		active := s.activeStreamCount()
		if active >= anytlsMaxStreamsPerSession {
			continue
		}
		if active == 0 {
			if bestIdle == nil || s.seq > bestIdle.seq {
				bestIdle = s
			}
		} else {
			if bestActive == nil || s.seq > bestActive.seq {
				bestActive = s
			}
		}
	}
	for i := len(kept); i < len(c.sessions); i++ {
		c.sessions[i] = nil
	}
	c.sessions = kept
	if bestIdle != nil {
		return bestIdle
	}
	return bestActive
}

func (c *anytlsClient) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("anytls only supports tcp, got %q", network)
	}
	if c.closed.Load() {
		return nil, net.ErrClosed
	}
	socksAddr, err := encodeSOCKS5TargetAddr(addr)
	if err != nil {
		return nil, err
	}

	if reusable := c.pickReusableSession(time.Now()); reusable != nil {
		conn, openErr := reusable.openStream(ctx, socksAddr)
		if openErr == nil {
			return conn, nil
		}
		reusable.closeWithError(openErr)
		c.removeSession(reusable)
	}

	sess, err := c.dialNewSession(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := sess.openStream(ctx, socksAddr)
	if err != nil {
		sess.closeWithError(err)
		c.removeSession(sess)
		return nil, err
	}
	return conn, nil
}

func (c *anytlsClient) dialTLS(ctx context.Context) (net.Conn, error) {
	rawConn, err := dialNodeRawTCP(ctx, c.server, c.port, c.entry, c.policy)
	if err != nil {
		return nil, fmt.Errorf("anytls tcp dial to %s:%d: %w", c.server, c.port, err)
	}
	sni := firstNonEmpty(c.tlsOpts.ServerName, c.server)
	tlsCfg := &tls.Config{
		ServerName: sni,
		NextProtos: slices.Clone(c.tlsOpts.ALPN),
	}
	if pcs := strings.TrimSpace(c.tlsOpts.PinnedPeerCertSha256); pcs != "" {
		pins, parseErr := parsePinnedCertHashes(pcs)
		if parseErr != nil {
			_ = rawConn.Close()
			return nil, parseErr
		}
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = makePinnedCertVerifier(pins)
	} else {
		tlsCfg.InsecureSkipVerify = c.tlsOpts.Insecure
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = rawConn.Close() })

	var tlsConn net.Conn
	if fp := strings.TrimSpace(c.tlsOpts.Fingerprint); fp != "" {
		fpID := xtls.GetFingerprint(normalizeXrayFingerprint(fp))
		if fpID == nil {
			stopCancel()
			_ = rawConn.Close()
			return nil, fmt.Errorf("anytls unsupported utls fingerprint %q", fp)
		}
		uconn := xtls.UClient(rawConn, tlsCfg, fpID)
		tlsIface, ok := uconn.(xtls.Interface)
		if !ok {
			stopCancel()
			_ = rawConn.Close()
			return nil, errors.New("anytls internal utls interface assertion failed")
		}
		if err := tlsIface.HandshakeContext(ctx); err != nil {
			stopCancel()
			_ = rawConn.Close()
			return nil, fmt.Errorf("anytls utls handshake: %w", err)
		}
		if !tlsCfg.InsecureSkipVerify {
			if err := tlsIface.VerifyHostname(sni); err != nil {
				stopCancel()
				_ = rawConn.Close()
				return nil, fmt.Errorf("anytls utls hostname verify: %w", err)
			}
		}
		tlsConn = uconn
	} else {
		stdConn := tls.Client(rawConn, tlsCfg)
		if err := stdConn.HandshakeContext(ctx); err != nil {
			stopCancel()
			_ = rawConn.Close()
			return nil, fmt.Errorf("anytls tls handshake: %w", err)
		}
		tlsConn = stdConn
	}

	stopCancel()
	if err := ctx.Err(); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	_ = rawConn.SetDeadline(time.Time{})
	return tlsConn, nil
}

func (c *anytlsClient) dialNewSession(ctx context.Context) (*anytlsSession, error) {
	tlsConn, err := c.dialTLS(ctx)
	if err != nil {
		return nil, err
	}
	scheme := c.loadPaddingScheme()

	// Packet 0: [32B sha256(password)] + [2B BigEndian pad0Len] + [pad0Len bytes of 0]
	sum := sha256.Sum256([]byte(c.password))
	pad0Len := scheme.packetZeroPadLen()
	if pad0Len < 0 {
		pad0Len = 0
	} else if pad0Len > 65535 {
		pad0Len = 65535
	}
	authPkt := make([]byte, 32+2+pad0Len)
	copy(authPkt[:32], sum[:])
	binary.BigEndian.PutUint16(authPkt[32:34], uint16(pad0Len))

	if deadline, ok := ctx.Deadline(); ok {
		_ = tlsConn.SetWriteDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = tlsConn.Close() })
	writeErr := writeFullConn(tlsConn, authPkt)
	stopCancel()
	if writeErr != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("anytls write auth packet: %w", writeErr)
	}
	_ = tlsConn.SetWriteDeadline(time.Time{})

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		_ = tlsConn.Close()
		return nil, net.ErrClosed
	}
	c.nextSeq++
	seq := c.nextSeq
	sess := &anytlsSession{
		owner:      c,
		conn:       tlsConn,
		seq:        seq,
		scheme:     scheme,
		pktIndex:   1, // Packet 0 已发送，下一次应用层写出从第 1 号规则开始
		streams:    make(map[uint32]*anytlsStream),
		heartCh:    make(chan uint32, 8),
		doneCh:     make(chan struct{}),
		idleSinceN: atomic.Int64{},
	}
	sess.idleSinceN.Store(time.Now().UnixNano())
	c.sessions = append(c.sessions, sess)
	c.mu.Unlock()

	go sess.heartReplyLoop()
	go sess.readLoop()
	return sess, nil
}

type anytlsSession struct {
	owner  *anytlsClient
	conn   net.Conn
	seq    uint64
	scheme *anytlsPaddingScheme

	writeMu      sync.Mutex
	pktIndex     uint32
	settingsSent bool

	streamsMu  sync.RWMutex
	streams    map[uint32]*anytlsStream
	nextStream atomic.Uint32
	idleSinceN atomic.Int64

	peerVersion atomic.Uint32
	closed      atomic.Bool
	closeErrMu  sync.Mutex
	closeErr    error
	heartCh     chan uint32
	doneCh      chan struct{}
}

func (s *anytlsSession) isClosed() bool {
	return s.closed.Load()
}

func (s *anytlsSession) activeStreamCount() int {
	s.streamsMu.RLock()
	n := len(s.streams)
	s.streamsMu.RUnlock()
	return n
}

func (s *anytlsSession) isIdleExpired(now time.Time) bool {
	if s.activeStreamCount() > 0 {
		return false
	}
	idleNs := s.idleSinceN.Load()
	if idleNs == 0 {
		return false
	}
	return now.Sub(time.Unix(0, idleNs)) >= anytlsIdleSessionTimeout
}

func (s *anytlsSession) closeWithError(err error) {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	if err == nil {
		err = net.ErrClosed
	}
	s.closeErrMu.Lock()
	s.closeErr = err
	s.closeErrMu.Unlock()

	close(s.doneCh)
	_ = s.conn.Close()

	s.streamsMu.Lock()
	streams := make([]*anytlsStream, 0, len(s.streams))
	for _, st := range s.streams {
		streams = append(streams, st)
	}
	clear(s.streams)
	s.streamsMu.Unlock()

	for _, st := range streams {
		st.onSessionClosed(err)
	}
}

func (s *anytlsSession) getCloseError() error {
	s.closeErrMu.Lock()
	err := s.closeErr
	s.closeErrMu.Unlock()
	if err == nil {
		return net.ErrClosed
	}
	return err
}

func (s *anytlsSession) openStream(ctx context.Context, socksAddrBytes []byte) (net.Conn, error) {
	if s.isClosed() {
		return nil, s.getCloseError()
	}
	streamID := s.nextStream.Add(1)
	st := newAnyTLSStream(s, streamID)

	s.streamsMu.Lock()
	if s.isClosed() {
		s.streamsMu.Unlock()
		return nil, s.getCloseError()
	}
	s.streams[streamID] = st
	s.idleSinceN.Store(0)
	s.streamsMu.Unlock()

	// 合并发送 cmdSYN(streamID) + cmdPSH(streamID, socksAddrBytes)
	// 若是新建 Session 的首个 Stream，writeRawFrames 会自动把 cmdSettings 合并进同一批次按第 1 号规则填充写出。
	batch := make([]byte, 0, anytlsHeaderSize*2+len(socksAddrBytes))
	batch = appendAnyTLSFrame(batch, cmdSYN, streamID, nil)
	batch = appendAnyTLSFrame(batch, cmdPSH, streamID, socksAddrBytes)

	if err := s.writeFramesWithContext(ctx, batch); err != nil {
		s.unregisterStream(streamID)
		return nil, err
	}
	return st, nil
}

func (s *anytlsSession) unregisterStream(streamID uint32) {
	s.streamsMu.Lock()
	delete(s.streams, streamID)
	empty := len(s.streams) == 0
	s.streamsMu.Unlock()
	if empty {
		s.idleSinceN.Store(time.Now().UnixNano())
	}
}

func (s *anytlsSession) writeFramesWithContext(ctx context.Context, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.isClosed() {
		return s.getCloseError()
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = s.conn.SetWriteDeadline(deadline)
		defer func() { _ = s.conn.SetWriteDeadline(time.Time{}) }()
	}
	stopCancel := context.AfterFunc(ctx, func() { s.closeWithError(ctx.Err()) })
	err := s.writeRawFramesLocked(payload)
	stopCancel()
	if err != nil {
		s.closeWithError(err)
		return err
	}
	return nil
}

func (s *anytlsSession) writeFramesWithDeadline(deadline time.Time, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.isClosed() {
		return s.getCloseError()
	}
	if !deadline.IsZero() {
		_ = s.conn.SetWriteDeadline(deadline)
		defer func() { _ = s.conn.SetWriteDeadline(time.Time{}) }()
	}
	if err := s.writeRawFramesLocked(payload); err != nil {
		s.closeWithError(err)
		return err
	}
	return nil
}

func (s *anytlsSession) writeRawFramesLocked(payload []byte) error {
	if !s.settingsSent {
		settingsData := []byte(anytlsClientVersionBanner + s.scheme.md5)
		combined := make([]byte, 0, anytlsHeaderSize+len(settingsData)+len(payload))
		combined = appendAnyTLSFrame(combined, cmdSettings, 0, settingsData)
		combined = append(combined, payload...)
		payload = combined
		s.settingsSent = true
	}

	if s.scheme == nil || s.pktIndex >= s.scheme.stop {
		return writeFullConn(s.conn, payload)
	}

	pkt := s.pktIndex
	s.pktIndex++
	steps := s.scheme.rules[pkt]
	if len(steps) == 0 {
		return writeFullConn(s.conn, payload)
	}

	rem := payload
	for _, step := range steps {
		if step.check {
			if len(rem) == 0 {
				break
			}
			continue
		}
		targetLen := pickAnyTLSPaddingLen(step.min, step.max)
		if targetLen <= 0 {
			continue
		}
		if len(rem) >= targetLen {
			if err := writeFullConn(s.conn, rem[:targetLen]); err != nil {
				return err
			}
			rem = rem[targetLen:]
		} else if len(rem) > 0 {
			padNeed := targetLen - len(rem)
			var pktBuf []byte
			if padNeed >= anytlsHeaderSize {
				wasteDataLen := padNeed - anytlsHeaderSize
				pktBuf = make([]byte, len(rem)+anytlsHeaderSize+wasteDataLen)
				copy(pktBuf, rem)
				binary.BigEndian.PutUint16(pktBuf[len(rem)+5:len(rem)+7], uint16(wasteDataLen))
			} else {
				pktBuf = make([]byte, len(rem)+anytlsHeaderSize)
				copy(pktBuf, rem)
			}
			rem = nil
			if err := writeFullConn(s.conn, pktBuf); err != nil {
				return err
			}
		} else {
			wasteDataLen := 0
			if targetLen > anytlsHeaderSize {
				wasteDataLen = targetLen - anytlsHeaderSize
			}
			pktBuf := make([]byte, anytlsHeaderSize+wasteDataLen)
			binary.BigEndian.PutUint16(pktBuf[5:7], uint16(wasteDataLen))
			if err := writeFullConn(s.conn, pktBuf); err != nil {
				return err
			}
		}
	}
	if len(rem) > 0 {
		return writeFullConn(s.conn, rem)
	}
	return nil
}

func (s *anytlsSession) heartReplyLoop() {
	for {
		select {
		case <-s.doneCh:
			return
		case streamID := <-s.heartCh:
			frame := appendAnyTLSFrame(nil, cmdHeartResponse, streamID, nil)
			_ = s.writeFramesWithDeadline(time.Now().Add(anytlsControlWriteTimeout), frame)
		}
	}
}

func (s *anytlsSession) readLoop() {
	br := bufio.NewReaderSize(s.conn, 32*1024)
	var hdr [anytlsHeaderSize]byte

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			s.closeWithError(err)
			s.owner.removeSession(s)
			return
		}
		cmd := hdr[0]
		streamID := binary.BigEndian.Uint32(hdr[1:5])
		dataLen := int(binary.BigEndian.Uint16(hdr[5:7]))

		var data []byte
		if dataLen > 0 {
			data = make([]byte, dataLen)
			if _, err := io.ReadFull(br, data); err != nil {
				s.closeWithError(err)
				s.owner.removeSession(s)
				return
			}
		}

		switch cmd {
		case cmdWaste:
			// 丢弃填充数据
		case cmdServerSettings:
			s.peerVersion.Store(2)
		case cmdUpdatePaddingScheme:
			if len(data) > 0 {
				s.owner.updatePaddingScheme(data)
			}
		case cmdHeartRequest:
			select {
			case s.heartCh <- streamID:
			default:
			}
		case cmdHeartResponse:
			// 忽略心跳响应
		case cmdAlert:
			alertMsg := strings.TrimSpace(string(data))
			if alertMsg == "" {
				alertMsg = "unspecified alert"
			}
			s.closeWithError(fmt.Errorf("anytls server alert: %s", alertMsg))
			s.owner.removeSession(s)
			return
		case cmdSYNACK:
			s.streamsMu.RLock()
			st := s.streams[streamID]
			s.streamsMu.RUnlock()
			if st != nil && len(data) > 0 {
				s.unregisterStream(streamID)
				st.onRemoteError(fmt.Errorf("anytls remote connect failed: %s", string(data)))
			}
		case cmdPSH:
			if len(data) == 0 {
				continue
			}
			s.streamsMu.RLock()
			st := s.streams[streamID]
			s.streamsMu.RUnlock()
			if st != nil {
				if !st.pushData(data) {
					s.unregisterStream(streamID)
					go s.sendFIN(streamID)
				}
			}
		case cmdFIN:
			s.streamsMu.RLock()
			st := s.streams[streamID]
			s.streamsMu.RUnlock()
			s.unregisterStream(streamID)
			if st != nil {
				st.onRemoteFIN()
			}
		}
	}
}

func (s *anytlsSession) sendFIN(streamID uint32) {
	if s.isClosed() {
		return
	}
	frame := appendAnyTLSFrame(nil, cmdFIN, streamID, nil)
	_ = s.writeFramesWithDeadline(time.Now().Add(anytlsControlWriteTimeout), frame)
}

type anytlsDeadline struct {
	mu     sync.Mutex
	timer  *time.Timer
	cancel chan struct{}
}

func newAnyTLSDeadline() anytlsDeadline {
	return anytlsDeadline{cancel: make(chan struct{})}
}

func (d *anytlsDeadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.timer != nil && !d.timer.Stop() {
		<-d.cancel
	}
	d.timer = nil

	closed := false
	select {
	case <-d.cancel:
		closed = true
	default:
	}

	if t.IsZero() {
		if closed {
			d.cancel = make(chan struct{})
		}
		return
	}
	if d0 := time.Until(t); d0 > 0 {
		if closed {
			d.cancel = make(chan struct{})
		}
		ch := d.cancel
		d.timer = time.AfterFunc(d0, func() { close(ch) })
		return
	}
	if !closed {
		close(d.cancel)
	}
}

func (d *anytlsDeadline) wait() chan struct{} {
	d.mu.Lock()
	ch := d.cancel
	d.mu.Unlock()
	return ch
}

type anytlsStream struct {
	sess     *anytlsSession
	streamID uint32

	mu          sync.Mutex
	chunks      [][]byte
	buffered    int
	peerEOF     bool
	remoteErr   error
	localClosed bool
	notifyCh    chan struct{}

	writeDeadlineMu sync.Mutex
	writeDeadline   time.Time
	readDeadline    anytlsDeadline
	closeOnce       sync.Once
}

func newAnyTLSStream(sess *anytlsSession, streamID uint32) *anytlsStream {
	return &anytlsStream{
		sess:         sess,
		streamID:     streamID,
		notifyCh:     make(chan struct{}, 1),
		readDeadline: newAnyTLSDeadline(),
	}
}

func (st *anytlsStream) signal() {
	select {
	case st.notifyCh <- struct{}{}:
	default:
	}
}

func (st *anytlsStream) pushData(data []byte) bool {
	st.mu.Lock()
	if st.localClosed || st.peerEOF || st.remoteErr != nil {
		st.mu.Unlock()
		return false
	}
	if st.buffered+len(data) > anytlsMaxStreamBufferBytes {
		st.remoteErr = errors.New("anytls stream receive buffer overflow")
		st.mu.Unlock()
		st.signal()
		return false
	}
	st.chunks = append(st.chunks, data)
	st.buffered += len(data)
	st.mu.Unlock()
	st.signal()
	return true
}

func (st *anytlsStream) onRemoteFIN() {
	st.mu.Lock()
	st.peerEOF = true
	st.mu.Unlock()
	st.signal()
}

func (st *anytlsStream) onRemoteError(err error) {
	st.mu.Lock()
	if st.remoteErr == nil {
		st.remoteErr = err
	}
	st.peerEOF = true
	st.mu.Unlock()
	st.signal()
}

func (st *anytlsStream) onSessionClosed(err error) {
	st.mu.Lock()
	if st.remoteErr == nil && !st.peerEOF {
		if errors.Is(err, io.EOF) {
			st.peerEOF = true
		} else {
			st.remoteErr = err
		}
	}
	st.mu.Unlock()
	st.signal()
}

func (st *anytlsStream) Read(p []byte) (int, error) {
	for {
		st.mu.Lock()
		if st.localClosed {
			st.mu.Unlock()
			return 0, net.ErrClosed
		}
		if len(st.chunks) > 0 {
			head := st.chunks[0]
			n := copy(p, head)
			st.buffered -= n
			if n == len(head) {
				st.chunks[0] = nil
				st.chunks = st.chunks[1:]
				if len(st.chunks) == 0 {
					st.chunks = nil
				}
			} else {
				st.chunks[0] = head[n:]
			}
			hasMore := len(st.chunks) > 0 || st.peerEOF || st.remoteErr != nil
			st.mu.Unlock()
			if hasMore {
				st.signal()
			}
			return n, nil
		}
		if st.remoteErr != nil {
			err := st.remoteErr
			st.mu.Unlock()
			return 0, err
		}
		if st.peerEOF {
			st.mu.Unlock()
			return 0, io.EOF
		}
		st.mu.Unlock()

		deadlineCh := st.readDeadline.wait()
		select {
		case <-deadlineCh:
			return 0, os.ErrDeadlineExceeded
		default:
		}

		select {
		case <-st.notifyCh:
		case <-deadlineCh:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (st *anytlsStream) Write(p []byte) (int, error) {
	st.mu.Lock()
	localClosed := st.localClosed
	remoteErr := st.remoteErr
	st.mu.Unlock()
	if localClosed {
		return 0, net.ErrClosed
	}
	if remoteErr != nil {
		return 0, remoteErr
	}
	if len(p) == 0 {
		return 0, nil
	}

	st.writeDeadlineMu.Lock()
	dl := st.writeDeadline
	st.writeDeadlineMu.Unlock()
	if !dl.IsZero() && !time.Now().Before(dl) {
		return 0, os.ErrDeadlineExceeded
	}

	written := 0
	rem := p
	for len(rem) > 0 {
		chunk := rem
		if len(chunk) > anytlsMaxFramePayload {
			chunk = chunk[:anytlsMaxFramePayload]
		}
		frame := appendAnyTLSFrame(make([]byte, 0, anytlsHeaderSize+len(chunk)), cmdPSH, st.streamID, chunk)
		if err := st.sess.writeFramesWithDeadline(dl, frame); err != nil {
			return written, err
		}
		written += len(chunk)
		rem = rem[len(chunk):]
	}
	return written, nil
}

func (st *anytlsStream) Close() error {
	st.closeOnce.Do(func() {
		st.mu.Lock()
		alreadyRemoteClosed := st.peerEOF || st.remoteErr != nil
		st.localClosed = true
		st.chunks = nil
		st.buffered = 0
		st.mu.Unlock()

		st.readDeadline.set(time.Time{})
		st.signal()
		st.sess.unregisterStream(st.streamID)

		// 按 AnyTLS 规范：若已收到对端 cmdFIN/cmdSYNACK 错误关闭，无需再回发 cmdFIN；
		// 本地主动关闭时发送一帧 cmdFIN 通知服务端释放对应代理流。
		if !alreadyRemoteClosed && !st.sess.isClosed() {
			st.sess.sendFIN(st.streamID)
		}
	})
	return nil
}

func (st *anytlsStream) LocalAddr() net.Addr {
	return st.sess.conn.LocalAddr()
}

func (st *anytlsStream) RemoteAddr() net.Addr {
	return st.sess.conn.RemoteAddr()
}

func (st *anytlsStream) SetDeadline(t time.Time) error {
	_ = st.SetReadDeadline(t)
	return st.SetWriteDeadline(t)
}

func (st *anytlsStream) SetReadDeadline(t time.Time) error {
	st.readDeadline.set(t)
	return nil
}

func (st *anytlsStream) SetWriteDeadline(t time.Time) error {
	st.writeDeadlineMu.Lock()
	st.writeDeadline = t
	st.writeDeadlineMu.Unlock()
	return nil
}
