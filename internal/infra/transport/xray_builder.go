package transport

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/xtls/xray-core/common/geodata"
)

// plainTargetPlaceholderDomain 用于绕开 Xray v26 对公网无 TLS 明文 vless/trojan 的 JSON 解析期拦截，
// 运行期在 chainedXraySystemDialer.Dial 中零损耗还原为真实目标地址。
const plainTargetPlaceholderDomain = "plain-ip-target.internal"

type xrayConfig struct {
	Log       *xrayLogConfig       `json:"log,omitempty"`
	Inbounds  []xrayInboundConfig  `json:"inbounds,omitempty"`
	Outbounds []xrayOutboundConfig `json:"outbounds"`
}

type xrayLogConfig struct {
	LogLevel string `json:"loglevel"`
}

type xrayInboundConfig struct {
	Tag      string `json:"tag,omitempty"`
	Listen   string `json:"listen,omitempty"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Settings any    `json:"settings,omitempty"`
}

type xraySocksInboundSettings struct {
	Auth string `json:"auth"`
	UDP  bool   `json:"udp"`
	IP   string `json:"ip,omitempty"`
}

type xrayOutboundConfig struct {
	Tag              string            `json:"tag,omitempty"`
	Protocol         string            `json:"protocol"`
	SendThrough      string            `json:"sendThrough,omitempty"`
	Settings         any               `json:"settings,omitempty"`
	StreamSettings   *xrayStreamConfig `json:"streamSettings,omitempty"`
	SOCKSVersionHint string            `json:"-"`
}

func (o *xrayOutboundConfig) ensureStream() *xrayStreamConfig {
	if o.StreamSettings == nil {
		o.StreamSettings = &xrayStreamConfig{}
	}
	return o.StreamSettings
}

func (o *xrayOutboundConfig) ensureSockopt() *xraySockoptConfig {
	ss := o.ensureStream()
	if ss.Sockopt == nil {
		ss.Sockopt = &xraySockoptConfig{}
	}
	return ss.Sockopt
}

type xrayUserPass struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

type xrayVLESSUser struct {
	ID         string `json:"id"`
	Encryption string `json:"encryption"`
	Flow       string `json:"flow,omitempty"`
}

type xrayVLESSVnext struct {
	Address string          `json:"address"`
	Port    uint16          `json:"port"`
	Users   []xrayVLESSUser `json:"users"`
}

type xrayVLESSOutboundSettings struct {
	Vnext []xrayVLESSVnext `json:"vnext"`
}

type xrayVMessUser struct {
	ID       string `json:"id"`
	Security string `json:"security,omitempty"`
}

type xrayVMessVnext struct {
	Address string          `json:"address"`
	Port    uint16          `json:"port"`
	Users   []xrayVMessUser `json:"users"`
}

type xrayVMessOutboundSettings struct {
	Vnext []xrayVMessVnext `json:"vnext"`
}

type xrayTrojanServer struct {
	Address  string `json:"address"`
	Port     uint16 `json:"port"`
	Password string `json:"password"`
}

type xrayTrojanOutboundSettings struct {
	Servers []xrayTrojanServer `json:"servers"`
}

type xrayShadowsocksServer struct {
	Address  string `json:"address"`
	Port     uint16 `json:"port"`
	Method   string `json:"method"`
	Password string `json:"password"`
}

type xrayShadowsocksOutboundSettings struct {
	Servers []xrayShadowsocksServer `json:"servers"`
}

type xrayHysteriaOutboundSettings struct {
	Version int32  `json:"version"`
	Address string `json:"address"`
	Port    uint16 `json:"port"`
}

type xraySocksServer struct {
	Address string         `json:"address"`
	Port    uint16         `json:"port"`
	Users   []xrayUserPass `json:"users,omitempty"`
}

type xraySocksOutboundSettings struct {
	Servers []xraySocksServer `json:"servers"`
}

type xrayHTTPServer struct {
	Address string         `json:"address"`
	Port    uint16         `json:"port"`
	Users   []xrayUserPass `json:"users,omitempty"`
}

type xrayHTTPOutboundSettings struct {
	Servers []xrayHTTPServer `json:"servers"`
}

type xrayWireGuardPeer struct {
	PublicKey    string   `json:"publicKey"`
	PreSharedKey string   `json:"preSharedKey,omitempty"`
	Endpoint     string   `json:"endpoint"`
	KeepAlive    int      `json:"keepAlive,omitempty"`
	AllowedIPs   []string `json:"allowedIPs,omitempty"`
}

type xrayWireGuardOutboundSettings struct {
	NoKernelTun bool                `json:"noKernelTun"`
	SecretKey   string              `json:"secretKey"`
	Address     []string            `json:"address,omitempty"`
	Peers       []xrayWireGuardPeer `json:"peers"`
	MTU         int                 `json:"mtu,omitempty"`
	Reserved    []int               `json:"reserved,omitempty"`
}

type xrayStreamConfig struct {
	Network             string                 `json:"network,omitempty"`
	Security            string                 `json:"security,omitempty"`
	TLSSettings         *xrayTLSConfig         `json:"tlsSettings,omitempty"`
	RealitySettings     *xrayRealityConfig     `json:"realitySettings,omitempty"`
	TCPSettings         *xrayTCPConfig         `json:"tcpSettings,omitempty"`
	WSSettings          *xrayWSConfig          `json:"wsSettings,omitempty"`
	GRPCSettings        *xrayGRPCConfig        `json:"grpcSettings,omitempty"`
	HTTPUpgradeSettings *xrayHTTPUpgradeConfig `json:"httpupgradeSettings,omitempty"`
	XHTTPSettings       *xraySplitHTTPConfig   `json:"xhttpSettings,omitempty"`
	KCPSettings         *xrayKCPConfig         `json:"kcpSettings,omitempty"`
	HysteriaSettings    *xrayHysteriaTransport `json:"hysteriaSettings,omitempty"`
	FinalMask           *xrayFinalMaskConfig   `json:"finalmask,omitempty"`
	Sockopt             *xraySockoptConfig     `json:"sockopt,omitempty"`
}

type xrayTLSCertConfig struct {
	Certificate []string `json:"certificate,omitempty"`
	Key         []string `json:"key,omitempty"`
	Usage       string   `json:"usage,omitempty"`
}

type xrayTLSConfig struct {
	ServerName           string              `json:"serverName,omitempty"`
	ALPN                 []string            `json:"alpn,omitempty"`
	Fingerprint          string              `json:"fingerprint,omitempty"`
	PinnedPeerCertSha256 string              `json:"pinnedPeerCertSha256,omitempty"`
	VerifyPeerCertByName string              `json:"verifyPeerCertByName,omitempty"`
	ECHConfigList        string              `json:"echConfigList,omitempty"`
	Certificates         []xrayTLSCertConfig `json:"certificates,omitempty"`
}

type xrayRealityConfig struct {
	ServerName  string `json:"serverName,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	PublicKey   string `json:"publicKey"`
	ShortID     string `json:"shortId,omitempty"`
}

type xrayTCPConfig struct {
	Header map[string]any `json:"header,omitempty"`
}

type xrayWSConfig struct {
	Path    string            `json:"path,omitempty"`
	Host    string            `json:"host,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type xrayGRPCConfig struct {
	ServiceName string `json:"serviceName,omitempty"`
	Authority   string `json:"authority,omitempty"`
	MultiMode   bool   `json:"multiMode,omitempty"`
}

type xrayHTTPUpgradeConfig struct {
	Path    string            `json:"path,omitempty"`
	Host    string            `json:"host,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type xraySplitHTTPConfig struct {
	Path    string            `json:"path,omitempty"`
	Host    string            `json:"host,omitempty"`
	Mode    string            `json:"mode,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Extra   json.RawMessage   `json:"extra,omitempty"`
}

type xrayKCPConfig struct{}

type xrayHysteriaTransport struct {
	Version int32  `json:"version"`
	Auth    string `json:"auth,omitempty"`
}

type xrayMaskItem struct {
	Type     string `json:"type"`
	Settings any    `json:"settings,omitempty"`
}

type xrayFinalMaskConfig struct {
	TCP []xrayMaskItem `json:"tcp,omitempty"`
	UDP []xrayMaskItem `json:"udp,omitempty"`
}

type xraySockoptConfig struct {
	DialerProxy    string `json:"dialerProxy,omitempty"`
	DomainStrategy string `json:"domainStrategy,omitempty"`
	Interface      string `json:"interface,omitempty"`
}

// buildOutbound 薄壳：即时解析（不经 IR 缓存）→ capability 早失败 → 从 IR 构建 Xray 出站配置。
func buildOutbound(uri string) (xrayOutboundConfig, error) {
	n, err := ParseURI(uri)
	if err != nil {
		return xrayOutboundConfig{}, err
	}
	if !n.Supported {
		return xrayOutboundConfig{}, fmt.Errorf("unsupported: %s", n.UnsupportedReason)
	}
	return buildOutboundFromNode(n)
}

// buildOutboundFromNode 从 ParsedNode 构建 Xray-core 出站配置。
func buildOutboundFromNode(n *ParsedNode) (xrayOutboundConfig, error) {
	if n == nil {
		return xrayOutboundConfig{}, fmt.Errorf("nil parsed node")
	}
	if !n.Supported {
		reason := n.UnsupportedReason
		if reason == "" {
			reason = "node type " + n.Type + " not supported by xray-core"
		}
		return xrayOutboundConfig{}, fmt.Errorf("unsupported: %s", reason)
	}
	if n.Server == "" || n.Port <= 0 || n.Port > 65535 {
		return xrayOutboundConfig{}, fmt.Errorf("%s: missing server or port", n.Type)
	}

	h := sha256.Sum256([]byte(n.RawURI))
	tag := fmt.Sprintf("node-%x", h[:8])
	ob := xrayOutboundConfig{Tag: tag}

	switch n.Type {
	case "vless":
		if n.UUID == "" {
			return xrayOutboundConfig{}, fmt.Errorf("vless: missing uuid")
		}
		enc := n.Encryption
		if enc == "" {
			enc = "none"
		}
		ob.Protocol = "vless"
		ob.Settings = xrayVLESSOutboundSettings{
			Vnext: []xrayVLESSVnext{{
				Address: n.Server,
				Port:    uint16(n.Port),
				Users: []xrayVLESSUser{{
					ID:         n.UUID,
					Encryption: enc,
					Flow:       n.Flow,
				}},
			}},
		}
		ob.StreamSettings = buildStreamSettingsFromIR(n)

	case "vmess":
		if n.UUID == "" {
			return xrayOutboundConfig{}, fmt.Errorf("vmess: missing uuid")
		}
		security := firstNonEmpty(n.Security, "auto")
		ob.Protocol = "vmess"
		ob.Settings = xrayVMessOutboundSettings{
			Vnext: []xrayVMessVnext{{
				Address: n.Server,
				Port:    uint16(n.Port),
				Users: []xrayVMessUser{{
					ID:       n.UUID,
					Security: security,
				}},
			}},
		}
		ob.StreamSettings = buildStreamSettingsFromIR(n)

	case "trojan":
		if n.Password == "" {
			return xrayOutboundConfig{}, fmt.Errorf("trojan: missing password")
		}
		ob.Protocol = "trojan"
		ob.Settings = xrayTrojanOutboundSettings{
			Servers: []xrayTrojanServer{{
				Address:  n.Server,
				Port:     uint16(n.Port),
				Password: n.Password,
			}},
		}
		ob.StreamSettings = buildStreamSettingsFromIR(n)

	case "ss":
		if n.Cipher == "" || n.Password == "" {
			return xrayOutboundConfig{}, fmt.Errorf("ss: missing method or password")
		}
		ob.Protocol = "shadowsocks"
		ob.Settings = xrayShadowsocksOutboundSettings{
			Servers: []xrayShadowsocksServer{{
				Address:  n.Server,
				Port:     uint16(n.Port),
				Method:   n.Cipher,
				Password: n.Password,
			}},
		}
		ob.StreamSettings = buildSSPluginStreamSettings(n)

	case "hysteria2":
		if n.Password == "" {
			return xrayOutboundConfig{}, fmt.Errorf("hysteria2: missing password")
		}
		ob.Protocol = "hysteria"
		ob.Settings = xrayHysteriaOutboundSettings{
			Version: 2,
			Address: n.Server,
			Port:    uint16(n.Port),
		}
		ob.StreamSettings = buildHysteria2StreamSettings(n)

	case "wireguard":
		if n.WGSecretKey == "" || n.WGPublicKey == "" {
			return xrayOutboundConfig{}, fmt.Errorf("wireguard: missing secretKey or publicKey")
		}
		peer := xrayWireGuardPeer{
			PublicKey:    n.WGPublicKey,
			PreSharedKey: n.WGPreSharedKey,
			Endpoint:     net.JoinHostPort(n.Server, strconv.Itoa(n.Port)),
			KeepAlive:    n.WGKeepAlive,
		}
		wgSettings := xrayWireGuardOutboundSettings{
			NoKernelTun: true,
			SecretKey:   n.WGSecretKey,
			Address:     n.WGLocalAddress,
			Peers:       []xrayWireGuardPeer{peer},
			MTU:         n.WGMTU,
		}
		if len(n.WGReserved) == 3 {
			wgSettings.Reserved = []int{int(n.WGReserved[0]), int(n.WGReserved[1]), int(n.WGReserved[2])}
		}
		ob.Protocol = "wireguard"
		ob.Settings = wgSettings

	case "socks5":
		ob.Protocol = "socks"
		srv := xraySocksServer{
			Address: n.Server,
			Port:    uint16(n.Port),
		}
		if n.Password != "" {
			srv.Users = []xrayUserPass{{User: n.Username, Pass: n.Password}}
		}
		if n.SOCKSVersion != "" && n.SOCKSVersion != "5" {
			ob.SOCKSVersionHint = n.SOCKSVersion
		}
		ob.Settings = xraySocksOutboundSettings{Servers: []xraySocksServer{srv}}
		ob.StreamSettings = buildStreamSettingsFromIR(n)

	case "http":
		ob.Protocol = "http"
		srv := xrayHTTPServer{
			Address: n.Server,
			Port:    uint16(n.Port),
		}
		if n.Password != "" {
			srv.Users = []xrayUserPass{{User: n.Username, Pass: n.Password}}
		}
		ob.Settings = xrayHTTPOutboundSettings{Servers: []xrayHTTPServer{srv}}
		ob.StreamSettings = buildStreamSettingsFromIR(n)

	default:
		return xrayOutboundConfig{}, fmt.Errorf("protocol %s not supported by xray-core", n.Type)
	}

	return ob, nil
}

func isXrayProhibitedPlainAddress(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	if ip := net.ParseIP(addr); ip != nil {
		return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
	}
	domain := strings.TrimSuffix(strings.ToLower(addr), ".")
	return !geodata.GetPrivateDomainMatcher().MatchAny(domain)
}

func preserveTransportHostForPlaceholder(ss *xrayStreamConfig, origAddr string) {
	if ss == nil || origAddr == "" {
		return
	}
	if ss.WSSettings != nil && ss.WSSettings.Host == "" {
		ss.WSSettings.Host = origAddr
	}
	if ss.HTTPUpgradeSettings != nil && ss.HTTPUpgradeSettings.Host == "" {
		ss.HTTPUpgradeSettings.Host = origAddr
	}
	if ss.XHTTPSettings != nil && ss.XHTTPSettings.Host == "" {
		ss.XHTTPSettings.Host = origAddr
	}
}

// applyPlainTargetPlaceholder 在运行期构建 Xray 实例前，将无 TLS/加密的公网 vless/trojan 地址
// 替换为内部占位域名并返回原始目标地址，供 chainedXraySystemDialer 在拨号时精确还原。
func applyPlainTargetPlaceholder(ob *xrayOutboundConfig) string {
	if ob == nil {
		return ""
	}
	if ob.StreamSettings != nil && strings.TrimSpace(ob.StreamSettings.Security) != "" {
		return ""
	}
	switch s := ob.Settings.(type) {
	case xrayVLESSOutboundSettings:
		if len(s.Vnext) == 0 || len(s.Vnext[0].Users) == 0 {
			return ""
		}
		enc := strings.TrimSpace(s.Vnext[0].Users[0].Encryption)
		if enc != "" && enc != "none" {
			return ""
		}
		orig := strings.TrimSpace(s.Vnext[0].Address)
		if !isXrayProhibitedPlainAddress(orig) {
			return ""
		}
		preserveTransportHostForPlaceholder(ob.StreamSettings, orig)
		s.Vnext[0].Address = plainTargetPlaceholderDomain
		ob.Settings = s
		return orig
	case xrayTrojanOutboundSettings:
		if len(s.Servers) == 0 {
			return ""
		}
		orig := strings.TrimSpace(s.Servers[0].Address)
		if !isXrayProhibitedPlainAddress(orig) {
			return ""
		}
		preserveTransportHostForPlaceholder(ob.StreamSettings, orig)
		s.Servers[0].Address = plainTargetPlaceholderDomain
		ob.Settings = s
		return orig
	}
	return ""
}

// setOutboundServerAddress 在启用 ForceNodeIPv6 预解析时替换出站目标地址，
// 同时确保 TLS ServerName / 传输层 Host 保留原节点域名。
func setOutboundServerAddress(ob *xrayOutboundConfig, originalDomain, resolvedIP string) {
	if ob == nil || resolvedIP == "" {
		return
	}
	switch s := ob.Settings.(type) {
	case xrayVLESSOutboundSettings:
		if len(s.Vnext) > 0 {
			s.Vnext[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayVMessOutboundSettings:
		if len(s.Vnext) > 0 {
			s.Vnext[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayTrojanOutboundSettings:
		if len(s.Servers) > 0 {
			s.Servers[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayShadowsocksOutboundSettings:
		if len(s.Servers) > 0 {
			s.Servers[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayHysteriaOutboundSettings:
		s.Address = resolvedIP
		ob.Settings = s
	case xraySocksOutboundSettings:
		if len(s.Servers) > 0 {
			s.Servers[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayHTTPOutboundSettings:
		if len(s.Servers) > 0 {
			s.Servers[0].Address = resolvedIP
			ob.Settings = s
		}
	case xrayWireGuardOutboundSettings:
		if len(s.Peers) > 0 {
			_, portStr, err := net.SplitHostPort(s.Peers[0].Endpoint)
			if err == nil {
				s.Peers[0].Endpoint = net.JoinHostPort(resolvedIP, portStr)
				ob.Settings = s
			}
		}
	}

	if ob.StreamSettings != nil && originalDomain != "" {
		if ob.StreamSettings.TLSSettings != nil && ob.StreamSettings.TLSSettings.ServerName == "" {
			ob.StreamSettings.TLSSettings.ServerName = originalDomain
		}
		if ob.StreamSettings.RealitySettings != nil && ob.StreamSettings.RealitySettings.ServerName == "" {
			ob.StreamSettings.RealitySettings.ServerName = originalDomain
		}
	}
}

func buildStreamSettingsFromIR(n *ParsedNode) *xrayStreamConfig {
	ss := &xrayStreamConfig{}
	hasContent := false

	if n.Transport != nil && n.Transport.Type != "" {
		hasContent = true
		t := n.Transport
		nonHostHeaders := flattenNonHostHeaders(t.Headers)
		host := t.Host
		if host == "" {
			host = extractHostHeader(t.Headers)
		}

		switch t.Type {
		case "ws":
			ss.Network = "ws"
			wsPath := firstNonEmpty(t.Path, "/")
			if t.MaxEarlyData > 0 {
				wsPath = appendEarlyDataQuery(wsPath, t.MaxEarlyData)
			}
			ss.WSSettings = &xrayWSConfig{
				Path:    wsPath,
				Host:    host,
				Headers: nonHostHeaders,
			}
		case "grpc":
			ss.Network = "grpc"
			ss.GRPCSettings = &xrayGRPCConfig{
				ServiceName: t.ServiceName,
				Authority:   t.Authority,
				MultiMode:   t.MultiMode,
			}
		case "httpupgrade":
			ss.Network = "httpupgrade"
			ss.HTTPUpgradeSettings = &xrayHTTPUpgradeConfig{
				Path:    firstNonEmpty(t.Path, "/"),
				Host:    host,
				Headers: nonHostHeaders,
			}
		case "xhttp", "splithttp":
			ss.Network = "xhttp"
			ss.XHTTPSettings = &xraySplitHTTPConfig{
				Path:    firstNonEmpty(t.Path, "/"),
				Host:    host,
				Mode:    t.Mode,
				Headers: nonHostHeaders,
				Extra:   t.Extra,
			}
		case "http":
			// H2 ("http") 传输映射为 Xray-core 的 XHTTP stream-one 模式。
			ss.Network = "xhttp"
			ss.XHTTPSettings = &xraySplitHTTPConfig{
				Path:    firstNonEmpty(t.Path, "/"),
				Host:    host,
				Mode:    "stream-one",
				Headers: nonHostHeaders,
			}
		case "kcp":
			ss.Network = "kcp"
			ss.KCPSettings = &xrayKCPConfig{}
			if t.HeaderType != "" || t.Seed != "" {
				hdr := strings.ToLower(strings.TrimSpace(t.HeaderType))
				switch hdr {
				case "none":
					hdr = ""
				case "wechat-video":
					hdr = "wechat"
				}
				ss.FinalMask = &xrayFinalMaskConfig{
					UDP: []xrayMaskItem{{
						Type: "mkcp-legacy",
						Settings: map[string]string{
							"header": hdr,
							"value":  t.Seed,
						},
					}},
				}
			}
		}
	}

	if applySecurityToStream(ss, n, nil) {
		hasContent = true
	}

	if !hasContent {
		return nil
	}
	return ss
}

func buildHysteria2StreamSettings(n *ParsedNode) *xrayStreamConfig {
	ss := &xrayStreamConfig{
		Network: "hysteria",
		HysteriaSettings: &xrayHysteriaTransport{
			Version: 2,
			Auth:    n.Password,
		},
	}
	applySecurityToStream(ss, n, []string{"h3"})

	var udpMasks []xrayMaskItem
	if strings.EqualFold(n.Obfs, "salamander") && n.ObfsPassword != "" {
		udpMasks = append(udpMasks, xrayMaskItem{
			Type:     "salamander",
			Settings: map[string]string{"password": n.ObfsPassword},
		})
	}
	if len(n.ServerPorts) > 0 {
		if portList := convertColonRangesToDash(n.ServerPorts); portList != "" {
			udpMasks = append(udpMasks, xrayMaskItem{
				Type: "udphop",
				Settings: map[string]any{
					"mode":        "intervalRemote",
					"remotePorts": portList,
				},
			})
		}
	}
	if len(udpMasks) > 0 {
		ss.FinalMask = &xrayFinalMaskConfig{UDP: udpMasks}
	}
	return ss
}

func buildSSPluginStreamSettings(n *ParsedNode) *xrayStreamConfig {
	base := buildStreamSettingsFromIR(n)
	if n.Plugin == "" {
		return base
	}
	kv := parseSemicolonKV(n.PluginOptions)
	switch n.Plugin {
	case "obfs", "simple-obfs", "obfs-local":
		mode := strings.ToLower(firstNonEmpty(kv["obfs"], kv["mode"]))
		if mode == "http" {
			host := firstNonEmpty(kv["obfs-host"], kv["host"], n.Server)
			path := firstNonEmpty(kv["obfs-uri"], kv["path"], "/")
			if base == nil {
				base = &xrayStreamConfig{}
			}
			base.Network = "tcp"
			base.TCPSettings = &xrayTCPConfig{
				Header: map[string]any{
					"type": "http",
					"request": map[string]any{
						"path":    []string{path},
						"headers": map[string]any{"Host": []string{host}},
					},
				},
			}
		}
	case "v2ray-plugin":
		mode := strings.ToLower(firstNonEmpty(kv["mode"], "websocket"))
		if mode == "websocket" || mode == "ws" {
			if base == nil {
				base = &xrayStreamConfig{}
			}
			base.Network = "ws"
			base.WSSettings = &xrayWSConfig{
				Path: firstNonEmpty(kv["path"], "/"),
				Host: firstNonEmpty(kv["host"], n.Server),
			}
			if _, hasTLS := kv["tls"]; hasTLS || kv["obfs-tls"] == "true" {
				base.Security = "tls"
				base.TLSSettings = &xrayTLSConfig{
					ServerName: firstNonEmpty(kv["host"], n.Server),
				}
			}
		}
	}
	return base
}

func applySecurityToStream(ss *xrayStreamConfig, n *ParsedNode, defaultALPN []string) bool {
	if n.TLS == nil || !n.TLS.Enabled {
		return false
	}
	t := n.TLS
	if t.Reality != nil {
		ss.Security = "reality"
		ss.RealitySettings = &xrayRealityConfig{
			ServerName:  t.ServerName,
			Fingerprint: firstNonEmpty(normalizeXrayFingerprint(t.Fingerprint), "chrome"),
			PublicKey:   t.Reality.PublicKey,
			ShortID:     t.Reality.ShortID,
		}
		return true
	}

	ss.Security = "tls"
	alpn := t.ALPN
	if len(alpn) == 0 && len(defaultALPN) > 0 {
		alpn = defaultALPN
	}
	tlsCfg := &xrayTLSConfig{
		ServerName:           t.ServerName,
		ALPN:                 alpn,
		Fingerprint:          normalizeXrayFingerprint(t.Fingerprint),
		PinnedPeerCertSha256: t.PinnedPeerCertSha256,
		VerifyPeerCertByName: t.VerifyPeerCertByName,
		ECHConfigList:        echConfigListForNode(n),
	}
	ss.TLSSettings = tlsCfg
	return true
}

func flattenNonHostHeaders(headers map[string][]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	var out map[string]string
	for k, v := range headers {
		if strings.EqualFold(k, "Host") || len(v) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(headers))
		}
		out[k] = strings.Join(v, ", ")
	}
	return out
}

func extractHostHeader(headers map[string][]string) string {
	for k, v := range headers {
		if strings.EqualFold(k, "Host") && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

func appendEarlyDataQuery(rawPath string, ed uint32) string {
	u, err := url.Parse(rawPath)
	if err != nil {
		return rawPath
	}
	q := u.Query()
	if q.Get("ed") == "" {
		q.Set("ed", strconv.FormatUint(uint64(ed), 10))
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func convertColonRangesToDash(ranges []string) string {
	var parts []string
	for _, r := range ranges {
		start, end, ok := strings.Cut(r, ":")
		if !ok {
			continue
		}
		if start == end {
			parts = append(parts, start)
		} else {
			parts = append(parts, start+"-"+end)
		}
	}
	return strings.Join(parts, ",")
}

func parseSemicolonKV(opts string) map[string]string {
	out := make(map[string]string)
	for seg := range strings.SplitSeq(opts, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			out[strings.ToLower(seg)] = "true"
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// parseHysteria2Ports 将订阅源中的端口范围写法（如 "50000-53000"、"30000,30002"）
// 转换为 IR 统一存储的冒号范围格式（如 "50000:53000"）。
// 无法解析时返回 false，调用方应回退使用主端口 ServerPort。
func parseHysteria2Ports(raw string) ([]string, bool) {
	items := strings.Split(raw, ",")
	var out []string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, ":") {
			if validPortRange(item) {
				out = append(out, item)
			}
			continue
		}
		if dashIdx := strings.Index(item, "-"); dashIdx != -1 {
			start, err1 := strconv.Atoi(strings.TrimSpace(item[:dashIdx]))
			end, err2 := strconv.Atoi(strings.TrimSpace(item[dashIdx+1:]))
			if err1 == nil && err2 == nil && start >= 1 && start <= 65535 && end >= start && end <= 65535 {
				out = append(out, fmt.Sprintf("%d:%d", start, end))
			}
			continue
		}
		if p, err := strconv.Atoi(item); err == nil && p >= 1 && p <= 65535 {
			out = append(out, fmt.Sprintf("%d:%d", p, p))
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func validPortRange(s string) bool {
	startStr, endStr, _ := strings.Cut(s, ":")
	start, err1 := strconv.Atoi(startStr)
	end, err2 := strconv.Atoi(endStr)
	if err1 != nil || err2 != nil {
		return false
	}
	return start >= 1 && start <= 65535 && end >= start && end <= 65535
}

func normalizeSSMethod(method string) string {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "chacha20-poly1305", "chacha20poly1305", "chacha20-ietf":
		return "chacha20-ietf-poly1305"
	case "aes-128-poly1305":
		return "aes-128-gcm"
	case "aes-256-poly1305":
		return "aes-256-gcm"
	}
	return method
}

func padB64(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "-", "+"), "_", "/")
	if pad := len(s) % 4; pad != 0 {
		s += strings.Repeat("=", 4-pad)
	}
	return s
}
