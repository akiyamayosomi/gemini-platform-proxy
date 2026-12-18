package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"

	"github.com/xtls/xray-core/common"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/net/cnc"
	"github.com/xtls/xray-core/common/session"
	core "github.com/xtls/xray-core/core"
	xoutbound "github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all"
	_ "github.com/xtls/xray-core/proxy/hysteria"
	_ "github.com/xtls/xray-core/proxy/shadowsocks_2022"
	xtransport "github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/internet"
	_ "github.com/xtls/xray-core/transport/internet/finalmask/salamander"
	_ "github.com/xtls/xray-core/transport/internet/finalmask/udphop"
	_ "github.com/xtls/xray-core/transport/internet/hysteria"
	"github.com/xtls/xray-core/transport/pipe"
)

const detourEntryTag = "detour-entry"

type instanceDialMeta struct {
	entrySocksAddr string
	forceNodeIPv6  bool
	plainTargetIP  string
}

var (
	//nolint:gochecknoglobals // Process-wide registry mapping active *core.Instance to per-instance detour/IPv6 metadata
	instanceDialRegistry sync.Map // map[*core.Instance]instanceDialMeta
	//nolint:gochecknoglobals // Serializes core.New so Xray's internal InitSystemDialer never races concurrently
	xrayCoreInitMu sync.Mutex
)

func init() {
	internet.UseAlternativeSystemDialer(&chainedXraySystemDialer{
		base: &internet.DefaultSystemDialer{},
	})
}

// chainedXraySystemDialer 按当前拨号上下文所属的 *core.Instance 精准执行：
//  1. ForceNodeIPv6 域名仅解析 AAAA 记录（保留外层 TLS ServerName 原域名）；
//  2. 两跳链式代理（TCP 直走回环 SOCKS5 零额外拷贝，UDP 走该实例自身的 detour-entry handler），
//     彻底规避 Xray 全局 internet.obm 在多实例并发下的覆盖与竞态。
type chainedXraySystemDialer struct {
	base *internet.DefaultSystemDialer
}

func (d *chainedXraySystemDialer) DestIpAddress() xnet.IP {
	return d.base.DestIpAddress()
}

func (d *chainedXraySystemDialer) Dial(ctx context.Context, src xnet.Address, dest xnet.Destination, sockopt *internet.SocketConfig) (xnet.Conn, error) {
	inst := core.FromContext(ctx)
	if inst != nil {
		if rawMeta, ok := instanceDialRegistry.Load(inst); ok {
			meta := rawMeta.(instanceDialMeta)

			// 若当前已在 detour-entry 出站内连回环 SOCKS5，直接放行底层拨号，防止自递归。
			inDetour := false
			if obs := session.OutboundsFromContext(ctx); len(obs) > 0 {
				if obs[len(obs)-1].Tag == detourEntryTag {
					inDetour = true
				}
			}

			if !inDetour {
				if meta.plainTargetIP != "" && dest.Address.Family().IsDomain() && dest.Address.Domain() == plainTargetPlaceholderDomain {
					dest.Address = xnet.ParseAddress(meta.plainTargetIP)
				}

				if meta.forceNodeIPv6 && dest.Address.Family().IsDomain() {
					ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip6", dest.Address.Domain())
					if err != nil || len(ips) == 0 {
						return nil, fmt.Errorf("force_node_ipv6 resolve %q: %w", dest.Address.Domain(), err)
					}
					v6 := ips[0].As16()
					dest.Address = xnet.IPAddress(v6[:])
				}

				if meta.entrySocksAddr != "" {
					if dest.Network == xnet.Network_TCP {
						return dialViaSOCKS5(ctx, meta.entrySocksAddr, "", "", dest.NetAddr())
					}
					if om, ok := inst.GetFeature(xoutbound.ManagerType()).(xoutbound.Manager); ok && om != nil {
						if h := om.GetHandler(detourEntryTag); h != nil {
							return redirectViaOutboundHandler(ctx, dest, detourEntryTag, h), nil
						}
					}
				}
			}
		}
	}
	return d.base.Dial(ctx, src, dest, sockopt)
}

func redirectViaOutboundHandler(ctx context.Context, dst xnet.Destination, tag string, h xoutbound.Handler) xnet.Conn {
	outbounds := session.OutboundsFromContext(ctx)
	ctx = session.ContextWithOutbounds(ctx, append(outbounds, &session.Outbound{
		Target: dst,
		Tag:    tag,
	}))
	ur, uw := pipe.New(pipe.OptionsFromContext(ctx)...)
	dr, dw := pipe.New(pipe.OptionsFromContext(ctx)...)
	go h.Dispatch(context.WithoutCancel(ctx), &xtransport.Link{Reader: ur, Writer: dw})

	var readerOpt cnc.ConnectionOption
	if dst.Network == xnet.Network_TCP {
		readerOpt = cnc.ConnectionOutputMulti(dr)
	} else {
		readerOpt = cnc.ConnectionOutputMultiUDP(dr)
	}
	return cnc.NewConnection(
		cnc.ConnectionInputMulti(uw),
		readerOpt,
		cnc.ConnectionOnClose(common.ChainedClosable{uw, dw}),
	)
}

type boxCloser interface {
	Close() error
}

// xrayInstance 封装 *core.Instance，保证 Close 仅执行一次且重复 Close 返回 net.ErrClosed。
type xrayInstance struct {
	inst   *core.Instance
	closed atomic.Bool
}

func newXrayInstanceFromConfig(cfg xrayConfig, meta instanceDialMeta) (*xrayInstance, error) {
	jsonBytes, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal xray config: %w", err)
	}
	pbCfg, err := serial.LoadJSONConfig(bytes.NewReader(jsonBytes))
	if err != nil {
		return nil, fmt.Errorf("load xray config: %w", err)
	}

	xrayCoreInitMu.Lock()
	inst, err := core.New(pbCfg)
	xrayCoreInitMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("xray core.New: %w", err)
	}

	if meta.entrySocksAddr != "" || meta.forceNodeIPv6 || meta.plainTargetIP != "" {
		instanceDialRegistry.Store(inst, meta)
	}
	if err := inst.Start(); err != nil {
		instanceDialRegistry.Delete(inst)
		_ = inst.Close()
		return nil, fmt.Errorf("xray core.Start: %w", err)
	}
	return &xrayInstance{inst: inst}, nil
}

func (x *xrayInstance) Close() error {
	if x == nil {
		return nil
	}
	if !x.closed.CompareAndSwap(false, true) {
		return net.ErrClosed
	}
	if x.inst != nil {
		instanceDialRegistry.Delete(x.inst)
		return x.inst.Close()
	}
	return nil
}

type outboundDialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

type xrayCoreOutbound struct {
	inst *core.Instance
}

func (o *xrayCoreOutbound) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if o == nil || o.inst == nil {
		return nil, fmt.Errorf("xray instance is nil")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid target address %q: %w", addr, err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("invalid target port %q", portStr)
	}
	netProto := xnet.Network_TCP
	if strings.HasPrefix(strings.ToLower(network), "udp") {
		netProto = xnet.Network_UDP
	}
	dest := xnet.Destination{
		Network: netProto,
		Address: xnet.ParseAddress(host),
		Port:    xnet.Port(portNum),
	}
	return core.Dial(ctx, o.inst, dest)
}

// NodeNamer 是拨号器对出口节点友好名查询的消费契约（生产实现 *exitpool.Manager）。
type NodeNamer interface {
	NodeName(rawURI string) string
}

// EntrySource 是拨号器对前置节点池的同步源消费契约（生产实现 *entrypool.EntryManager）。
type EntrySource interface {
	SelectableNodes() []entrypool.Node
}

type nopNodeNamer struct{}

func (nopNodeNamer) NodeName(string) string { return "" }

// DialerDeps 定义拨号器所需的缓存、节点名称查询与前置节点源依赖。
type DialerDeps struct {
	Cache   *IRCache
	Namer   NodeNamer
	Entries EntrySource
}

type nodeBox struct {
	box      boxCloser
	outbound outboundDialer
	closed   atomic.Bool
}

func wrapNativeNodeBox(fast outboundDialer) *nodeBox {
	var closer boxCloser = noopBoxCloser{}
	if c, ok := fast.(boxCloser); ok {
		closer = c
	}
	return &nodeBox{box: closer, outbound: fast}
}

func setOutboundDetour(o *xrayOutboundConfig, tag string) {
	if o == nil {
		return
	}
	o.ensureSockopt().DialerProxy = tag
}

// stripRuntimeGlobalTriggers 移除会触发 Xray 包级全局 obm/dnsClient 读取的字段，
// 改由 chainedXraySystemDialer 按 *core.Instance 零竞态精确执行。
func stripRuntimeGlobalTriggers(o *xrayOutboundConfig) {
	if o == nil || o.StreamSettings == nil || o.StreamSettings.Sockopt == nil {
		return
	}
	o.StreamSettings.Sockopt.DialerProxy = ""
	o.StreamSettings.Sockopt.DomainStrategy = ""
	if *o.StreamSettings.Sockopt == (xraySockoptConfig{}) {
		o.StreamSettings.Sockopt = nil
	}
}

// entryInstance 是池中一个运行中的常驻前置代理 Xray-core 实例。
type entryInstance struct {
	uri       string
	box       boxCloser
	socksAddr string
}

// entryPoolManager 管理多个常驻前置代理 Xray-core 实例。
type entryPoolManager struct {
	cfg       config.ConfigProvider
	deps      DialerDeps
	mu        sync.RWMutex
	instances map[string]*entryInstance // key=normalizeURI(raw_uri)
	order     []string                  // 稳定顺序的 socksAddr 列表
	rrIndex   atomic.Uint64
	stopped   bool
}

func newEntryPoolManager(deps DialerDeps) *entryPoolManager {
	return &entryPoolManager{deps: deps}
}

func (m *entryPoolManager) rebuildOrderLocked() {
	keys := make([]string, 0, len(m.instances))
	for k := range m.instances {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	order := make([]string, 0, len(keys))
	for _, k := range keys {
		order = append(order, m.instances[k].socksAddr)
	}
	m.order = order
}

// SyncEntryPool 从 entrynodes 加载可选前置节点，增量同步实例池。
func (m *entryPoolManager) SyncEntryPool() error {
	var selectable []entrypool.Node
	if m.deps.Entries != nil {
		selectable = m.deps.Entries.SelectableNodes()
	}
	desired := make(map[string]string, len(selectable))
	for _, n := range selectable {
		desired[normalizeURI(n.RawURI)] = n.RawURI
	}

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return fmt.Errorf("entry proxy pool已停止")
	}
	if m.instances == nil {
		m.instances = make(map[string]*entryInstance)
	}
	var toClose []*entryInstance
	for key, inst := range m.instances {
		if _, ok := desired[key]; !ok {
			toClose = append(toClose, inst)
			delete(m.instances, key)
		}
	}
	m.rebuildOrderLocked()
	var toStart []string
	for key := range desired {
		if _, ok := m.instances[key]; !ok {
			toStart = append(toStart, key)
		}
	}
	m.mu.Unlock()

	for _, inst := range toClose {
		log.Printf("[Transport] 关闭已失效的前置代理回环实例: %s (%s)", RedactURI(inst.uri), inst.socksAddr)
		if inst.box != nil {
			_ = inst.box.Close()
		}
	}

	for _, key := range toStart {
		rawURI := desired[key]
		newBox, newAddr, err := m.startEntryInstance(rawURI)
		if err != nil {
			log.Printf("[Transport] 前置代理启动失败，跳过: %s (%v)", RedactURI(rawURI), err)
			continue
		}
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			_ = newBox.Close()
			break
		}
		if m.instances == nil {
			m.instances = make(map[string]*entryInstance)
		}
		if _, exists := m.instances[key]; exists {
			m.mu.Unlock()
			_ = newBox.Close()
			continue
		}
		m.instances[key] = &entryInstance{uri: rawURI, box: newBox, socksAddr: newAddr}
		m.rebuildOrderLocked()
		m.mu.Unlock()
		log.Printf("[Transport] 前置代理回环实例已就绪: %s (%s)", RedactURI(rawURI), newAddr)
	}
	return nil
}

func (m *entryPoolManager) GetNextEntrySocksAddr() string {
	m.mu.RLock()
	if m.stopped || len(m.order) == 0 {
		m.mu.RUnlock()
		return ""
	}
	idx := (m.rrIndex.Add(1) - 1) % uint64(len(m.order))
	addr := m.order[idx]
	m.mu.RUnlock()
	return addr
}

func (m *entryPoolManager) Stopped() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stopped
}

func (m *entryPoolManager) socksAddrForURI(uri string) string {
	key := normalizeURI(uri)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if inst, ok := m.instances[key]; ok {
		return inst.socksAddr
	}
	return ""
}

func (m *entryPoolManager) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	for _, inst := range m.instances {
		if inst.box != nil {
			_ = inst.box.Close()
		}
	}
	m.instances = make(map[string]*entryInstance)
	m.order = nil
}

// RedactURI 仅保留 scheme://host:port，隐藏 URI 中的密码、UUID、Base64 载荷及查询参数密钥。
func RedactURI(raw string) string {
	if strings.HasPrefix(raw, nativeOutboundPrefix) {
		return nativeOutboundPrefix + "[redacted]"
	}
	before, after, found := strings.Cut(raw, "://")
	if !found {
		return raw
	}
	schemeLower := strings.ToLower(before)
	if schemeLower == "vmess" || schemeLower == "ssr" {
		return before + "://[redacted]"
	}
	hostPart := after
	if idx := strings.IndexAny(hostPart, "?#"); idx != -1 {
		hostPart = hostPart[:idx]
	}
	if atIdx := strings.LastIndex(hostPart, "@"); atIdx != -1 {
		hostPart = hostPart[atIdx+1:]
	} else if schemeLower == "ss" || schemeLower == "trojan" || schemeLower == "hysteria2" || schemeLower == "hy2" || schemeLower == "wireguard" || schemeLower == "wg" || schemeLower == "anytls" {
		return before + "://[redacted]"
	}
	hostPart = strings.TrimSuffix(hostPart, "/")
	if hostPart == "" {
		return before + "://[redacted]"
	}
	return before + "://" + hostPart
}

const (
	entryMaxEphemeralAttempts = 10
	secondHopDialTimeout      = 15 * time.Second
)

func (m *entryPoolManager) startEntryInstance(uri string) (boxCloser, string, error) {
	n, err := parseForDial(m.deps.Cache, uri)
	if err != nil {
		return nil, "", fmt.Errorf("parse entry node: %w", err)
	}
	if !n.Supported {
		return nil, "", fmt.Errorf("unsupported: %s", n.UnsupportedReason)
	}
	policy := captureOutboundPolicy(m.cfg)
	if n.Type == "anytls" {
		if fast := nativeOutbound(n, "", policy); fast != nil {
			return startNativeSOCKS5Loopback(fast)
		}
	}
	entryOb, err := buildOutboundFromNode(n)
	if err != nil {
		return nil, "", fmt.Errorf("build entry outbound: %w", err)
	}
	entryOb.Tag = "proxy"
	if err := populateInsecureCertPin(context.Background(), &entryOb, n, "", policy); err != nil {
		return nil, "", fmt.Errorf("entry cert pin probe: %w", err)
	}
	meta := instanceDialMeta{
		forceNodeIPv6: policy.force && net.ParseIP(n.Server) == nil,
	}
	if m.cfg != nil {
		applyIPV6Policy(&entryOb, n, m.cfg)
	}
	stripRuntimeGlobalTriggers(&entryOb)
	meta.plainTargetIP = applyPlainTargetPlaceholder(&entryOb)

	for attempt := 0; attempt < entryMaxEphemeralAttempts; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, "", fmt.Errorf("entry proxy: 临时端口监听失败: %w", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()

		cfg := xrayConfig{
			Log: &xrayLogConfig{LogLevel: "none"},
			Inbounds: []xrayInboundConfig{{
				Tag:      "entry-socks",
				Listen:   "127.0.0.1",
				Port:     port,
				Protocol: "socks",
				Settings: xraySocksInboundSettings{
					Auth: "noauth",
					UDP:  true,
					IP:   "127.0.0.1",
				},
			}},
			Outbounds: []xrayOutboundConfig{entryOb},
		}

		inst, err := newXrayInstanceFromConfig(cfg, meta)
		if err != nil {
			errStr := err.Error()
			if strings.Contains(errStr, "in use") ||
				strings.Contains(errStr, "address already in use") ||
				strings.Contains(errStr, "bind") ||
				strings.Contains(errStr, "Only one usage of each socket address") {
				continue
			}
			return nil, "", fmt.Errorf("entry xray start: %w", err)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		return inst, addr, nil
	}
	return nil, "", fmt.Errorf("entry proxy: 尝试了%d个临时端口后仍找不到可用端口", entryMaxEphemeralAttempts)
}

type xrayDialer struct {
	cfg        config.ConfigProvider
	deps       DialerDeps
	entry      *entryPoolManager
	boxBuilder func(uri string) (*nodeBox, error)
	outbounds  *outboundCache
}

// NewXrayDialer 创建基于嵌入式 Xray-core 的代理拨号器。
func NewXrayDialer(cfg config.ConfigProvider, deps DialerDeps) ProxyDialer {
	return newXrayDialer(cfg, deps)
}

// NewSingDialer 创建代理拨号器（同 NewXrayDialer）。
func NewSingDialer(cfg config.ConfigProvider, deps DialerDeps) ProxyDialer {
	return NewXrayDialer(cfg, deps)
}

func newXrayDialer(cfg config.ConfigProvider, deps DialerDeps) *xrayDialer {
	if deps.Cache == nil {
		deps.Cache = NewIRCache()
	}
	if deps.Namer == nil {
		deps.Namer = nopNodeNamer{}
	}
	d := &xrayDialer{
		cfg:   cfg,
		deps:  deps,
		entry: newEntryPoolManager(deps),
	}
	d.entry.cfg = cfg
	d.boxBuilder = d.newSecondHopBox
	d.outbounds = newOutboundCache(deps.Cache.Generation)
	return d
}

func (d *xrayDialer) GetNextEntrySocksAddr() string {
	return d.entry.GetNextEntrySocksAddr()
}

func (d *xrayDialer) Stopped() bool {
	return d.entry.Stopped()
}

func (d *xrayDialer) SyncEntryPool() error {
	return d.entry.SyncEntryPool()
}

func (d *xrayDialer) nodeName(uri string) string {
	if d.deps.Namer == nil {
		return ""
	}
	return d.deps.Namer.NodeName(uri)
}

func parseForDial(c *IRCache, uri string) (*ParsedNode, error) {
	if c == nil {
		return ParseURI(uri)
	}
	return c.GetOrParse(uri)
}

func (d *xrayDialer) CreateDialer(uri string, reqID string) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	if d.entry.Stopped() {
		return nil, nil, fmt.Errorf("entry proxy pool stopped")
	}
	if socksAddr := d.entry.socksAddrForURI(uri); socksAddr != "" {
		if d.cfg != nil && d.cfg.DebugMode() {
			log.Printf("[Transport] 请求ID=%s 出口 URI 命中前置代理池, 直接经回环", reqID)
		}
		return socks5DialFunc(socksAddr), func() {}, nil
	}

	if d.cfg != nil && d.cfg.DebugMode() {
		log.Printf("[Transport] 请求ID=%s 触发出口代理初始化: %s", reqID, d.nodeName(uri))
	}

	if d.outbounds != nil {
		entry := d.entry.GetNextEntrySocksAddr()
		policy := captureOutboundPolicy(d.cfg)
		key := outboundKey{uri: uri, entry: entry, force: policy.force, iface: policy.iface, address: policy.address, generation: d.deps.Cache.Generation()}
		nb, release, err := d.outbounds.acquire(key, func() (*nodeBox, error) { return d.newSecondHopBoxForRoute(uri, entry, policy) })
		if err != nil {
			return nil, nil, fmt.Errorf("create second-hop box: %w", err)
		}
		lease := newOutboundLease(nb, release)
		return lease.dial, lease.close, nil
	}
	nb, err := d.boxBuilder(uri)
	if err != nil {
		return nil, nil, fmt.Errorf("create second-hop box: %w", err)
	}
	return makeBoxDialFunc(nb), func() { closeNodeBox(nb) }, nil
}

func (d *xrayDialer) newSecondHopBox(uri string) (*nodeBox, error) {
	return d.newSecondHopBoxForRoute(uri, d.entry.GetNextEntrySocksAddr(), captureOutboundPolicy(d.cfg))
}

func (d *xrayDialer) newSecondHopBoxForRoute(uri, entryAddr string, policy outboundPolicy) (*nodeBox, error) {
	n, err := parseForDial(d.deps.Cache, uri)
	if err != nil {
		return nil, fmt.Errorf("parse outbound node: %w", err)
	}
	if !n.Supported {
		return nil, fmt.Errorf("unsupported: %s", n.UnsupportedReason)
	}
	if fast := nativeOutbound(n, entryAddr, policy); fast != nil {
		return wrapNativeNodeBox(fast), nil
	}

	node, err := buildOutboundFromNode(n)
	if err != nil {
		return nil, fmt.Errorf("build outbound: %w", err)
	}
	node.Tag = "proxy"
	if err := populateInsecureCertPin(context.Background(), &node, n, entryAddr, policy); err != nil {
		return nil, err
	}

	meta := instanceDialMeta{
		entrySocksAddr: entryAddr,
		forceNodeIPv6:  policy.force && net.ParseIP(n.Server) == nil,
	}

	if applyIPV6Policy(&node, n, policy) && d.cfg != nil && d.cfg.DebugMode() {
		log.Printf("[Transport] 出口节点应用了 IPv6 拨号策略: %s", RedactURI(uri))
	}

	// WireGuard 在 core.New/Start 阶段解析 endpoint，若开启 ForceNodeIPv6 且无前置则先行解析 IPv6 字面量。
	if n.Type == "wireguard" && meta.forceNodeIPv6 && entryAddr == "" {
		resCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ips, lookupErr := net.DefaultResolver.LookupNetIP(resCtx, "ip6", n.Server)
		cancel()
		if lookupErr != nil || len(ips) == 0 {
			return nil, fmt.Errorf("force_node_ipv6 resolve wireguard server %q: %v", n.Server, lookupErr)
		}
		setOutboundServerAddress(&node, n.Server, ips[0].String())
	}

	var outbounds []xrayOutboundConfig
	if entryAddr != "" {
		host, portStr, splitErr := net.SplitHostPort(entryAddr)
		if splitErr != nil {
			return nil, fmt.Errorf("invalid entry socks address %q: %w", entryAddr, splitErr)
		}
		portNum, _ := strconv.Atoi(portStr)
		setOutboundDetour(&node, detourEntryTag)
		runtimeNode := node
		stripRuntimeGlobalTriggers(&runtimeNode)
		meta.plainTargetIP = applyPlainTargetPlaceholder(&runtimeNode)
		outbounds = append(outbounds, runtimeNode, xrayOutboundConfig{
			Tag:      detourEntryTag,
			Protocol: "socks",
			Settings: xraySocksOutboundSettings{
				Servers: []xraySocksServer{{
					Address: host,
					Port:    uint16(portNum),
				}},
			},
		})
	} else {
		runtimeNode := node
		stripRuntimeGlobalTriggers(&runtimeNode)
		meta.plainTargetIP = applyPlainTargetPlaceholder(&runtimeNode)
		outbounds = append(outbounds, runtimeNode)
	}

	inst, err := newXrayInstanceFromConfig(xrayConfig{
		Log:       &xrayLogConfig{LogLevel: "none"},
		Outbounds: outbounds,
	}, meta)
	if err != nil {
		return nil, err
	}
	return &nodeBox{
		box:      inst,
		outbound: &xrayCoreOutbound{inst: inst.inst},
	}, nil
}

func (d *xrayDialer) TestEntryProxy(uri string) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	n, err := parseForDial(d.deps.Cache, uri)
	if err != nil {
		return nil, nil, fmt.Errorf("parse candidate node: %w", err)
	}
	if !n.Supported {
		return nil, nil, fmt.Errorf("unsupported: %s", n.UnsupportedReason)
	}
	policy := captureOutboundPolicy(d.cfg)
	if fast := nativeOutbound(n, "", policy); fast != nil {
		nb := wrapNativeNodeBox(fast)
		return makeBoxDialFunc(nb), func() { closeNodeBox(nb) }, nil
	}

	entryOb, err := buildOutboundFromNode(n)
	if err != nil {
		return nil, nil, fmt.Errorf("build candidate outbound: %w", err)
	}
	entryOb.Tag = "proxy"
	if err := populateInsecureCertPin(context.Background(), &entryOb, n, "", policy); err != nil {
		return nil, nil, fmt.Errorf("candidate cert pin probe: %w", err)
	}
	meta := instanceDialMeta{
		forceNodeIPv6: policy.force && net.ParseIP(n.Server) == nil,
	}
	if d.cfg != nil && applyIPV6Policy(&entryOb, n, d.cfg) && d.cfg.DebugMode() {
		log.Printf("[Transport] 测速候选节点应用了 IPv6 拨号策略: %s", RedactURI(uri))
	}
	stripRuntimeGlobalTriggers(&entryOb)
	meta.plainTargetIP = applyPlainTargetPlaceholder(&entryOb)

	inst, err := newXrayInstanceFromConfig(xrayConfig{
		Log:       &xrayLogConfig{LogLevel: "none"},
		Outbounds: []xrayOutboundConfig{entryOb},
	}, meta)
	if err != nil {
		return nil, nil, fmt.Errorf("candidate xray start: %w", err)
	}

	nb := &nodeBox{box: inst, outbound: &xrayCoreOutbound{inst: inst.inst}}
	return makeBoxDialFunc(nb), func() { closeNodeBox(nb) }, nil
}

func (d *xrayDialer) StopAll() {
	d.entry.stop()
	if d.outbounds != nil {
		d.outbounds.close()
	}
}

type cancelOnCloseConn struct {
	net.Conn
	once   sync.Once
	cancel func()
}

func (c *cancelOnCloseConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		err = c.Conn.Close()
	})
	return err
}

func makeBoxDialFunc(nb *nodeBox) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if nb.closed.Load() {
			return nil, fmt.Errorf("node box closed")
		}
		dialCtx, cancel := context.WithCancel(ctx)
		timer := time.AfterFunc(secondHopDialTimeout, cancel)

		type dialResult struct {
			conn net.Conn
			err  error
		}
		ch := make(chan dialResult, 1)
		go func() {
			conn, err := nb.outbound.DialContext(dialCtx, network, addr)
			ch <- dialResult{conn, err}
		}()

		select {
		case r := <-ch:
			timer.Stop()
			if r.err != nil {
				cancel()
				if r.conn != nil {
					_ = r.conn.Close()
				}
				return nil, r.err
			}
			if r.conn == nil {
				cancel()
				return nil, fmt.Errorf("outbound returned no connection")
			}
			if err := dialCtx.Err(); err != nil {
				cancel()
				_ = r.conn.Close()
				closeNodeBox(nb)
				return nil, fmt.Errorf("dial timeout after %v", secondHopDialTimeout)
			}
			return &cancelOnCloseConn{Conn: r.conn, cancel: cancel}, nil
		case <-dialCtx.Done():
			timer.Stop()
			closeNodeBox(nb)
			go func() {
				fallback := time.NewTimer(10 * time.Second)
				defer fallback.Stop()
				select {
				case r := <-ch:
					if r.conn != nil {
						_ = r.conn.Close()
					}
				case <-fallback.C:
				}
			}()
			return nil, fmt.Errorf("dial timeout after %v", secondHopDialTimeout)
		}
	}
}

func normalizeURI(uri string) string {
	uri = strings.TrimSpace(uri)
	uri = strings.TrimRight(uri, "/")
	return uri
}
