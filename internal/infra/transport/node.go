package transport

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// ParsedNode 是代理节点的中间表示（IR）：URI 解析的唯一产物。
// 导入期解析一次并缓存，展示/去重/拨号全部读 IR。
// RawURI 是身份键，与 exitpool.Node.RawURI 严格一致（不 trim、不归一）。
type ParsedNode struct {
	RawURI string // 身份键，与 exitpool.Node.RawURI 相同
	Type   string // vless/vmess/ss/trojan/hysteria2/wireguard/socks5/http/hysteria/tuic/ssr/anytls/ssh
	Name   string
	Server string
	Port   int

	UUID     string // vless/vmess/tuic
	Password string // trojan/hy2/tuic(userinfo 的 password 部分)/ss/anytls
	Username string // socks/http/ssh（无密码时保留用户名）
	Cipher   string // ss/ssr（ss 已归一）/vmess（恒 "auto"）
	Security string // vmess scy，默认 "auto"
	AlterID  int    // vmess

	// Encryption 仅 vless 使用（默认空串等价 "none"，支持后量子 mlkem768x25519plus...）。
	Encryption string `json:",omitempty"`

	// SOCKSVersion 仅 socks 使用：socks4://→"4"、socks4a://→"4a"、socks5/socks5h/socks→"5"。
	SOCKSVersion string

	// SSHPrivateKey / SSHPrivateKeyPassphrase 仅 ssh 使用（v2rayN 分享格式 pk/psk 参数）。
	SSHPrivateKey           string
	SSHPrivateKeyPassphrase string

	// WireGuard 专属参数
	WGSecretKey    string   `json:",omitempty"`
	WGPublicKey    string   `json:",omitempty"`
	WGPreSharedKey string   `json:",omitempty"`
	WGLocalAddress []string `json:",omitempty"`
	WGReserved     []byte   `json:",omitempty"`
	WGMTU          int      `json:",omitempty"`
	WGKeepAlive    int      `json:",omitempty"`

	TLS       *TLSOptions
	Transport *TransportOptions // nil=裸 TCP；不支持传输保留原始 Type 供 capability 判定

	Flow              string   // vless/trojan
	PacketEncoding    string   // vless（packet_encoding 或 packetAddr/xudp=true→"packetaddr"）
	ServerPorts       []string // hysteria2（归一为 "a:b" 格式）
	Obfs              string   // hysteria/hy2/ssr
	ObfsPassword      string   // hy2
	AuthString        string   // hysteria
	CongestionControl string   // tuic
	UDPRelayMode      string   // tuic
	Plugin            string   // ss（小写原始插件名）
	PluginOptions     string   // ss（分段 join(";")）
	Protocol          string   // ssr
	ProtocolParam     string   // ssr
	ObfsParam         string   // ssr

	NativeOutbound json.RawMessage `json:",omitempty"` // canonical standalone outbound JSON (tag stripped)

	Supported         bool   // 能力标注，解析尾部统一填充
	UnsupportedReason string // 如 "protocol anytls not supported by xray-core"
}

type TLSOptions struct {
	Enabled              bool
	ServerName           string // sni
	Insecure             bool
	ALPN                 []string
	Fingerprint          string // uTLS 指纹；Reality 无显式 fp 时补 "chrome"
	PinnedPeerCertSha256 string `json:",omitempty"` // Xray v26 pcs 参数
	VerifyPeerCertByName string `json:",omitempty"` // Xray v26 vcn 参数
	Reality              *RealityOptions
	ECH                  *ECHOptions // v2rayN 风格 ech 参数（Encrypted Client Hello）
}

// ECHOptions 记录 v2rayN 风格 ech 参数（Encrypted Client Hello）。
// PublicName 为 ECH 公钥名（TLS 外层 SNI）；ConfigURL 为 ECH 配置拉取用的
// DoH 地址（"" 表示 URI 未提供，构建时使用默认 DoH）。
type ECHOptions struct {
	PublicName string
	ConfigURL  string
}

type RealityOptions struct {
	PublicKey string
	ShortID   string
}

type TransportOptions struct {
	Type                string // ws/grpc/http/httpupgrade/xhttp/splithttp/kcp；tcp/none/raw/tcpheader→解析期置 nil
	Path                string
	Host                string
	Headers             map[string][]string
	ServiceName         string          // grpc
	Authority           string          `json:",omitempty"` // grpc
	MultiMode           bool            `json:",omitempty"` // grpc
	Method              string          // http
	Mode                string          `json:",omitempty"` // xhttp/splithttp
	Extra               json.RawMessage `json:",omitempty"` // xhttp/splithttp extra JSON
	Seed                string          `json:",omitempty"` // kcp seed
	HeaderType          string          `json:",omitempty"` // kcp header type
	MaxEarlyData        uint32          // ws 0-RTT early data
	EarlyDataHeaderName string          // ws early data header
}

// Xray-core v26.11.9 实际支持的出站协议白名单。
//
//nolint:gochecknoglobals // Constant-like whitelist
var supportedProtocols = map[string]bool{
	"vless":     true,
	"vmess":     true,
	"trojan":    true,
	"ss":        true,
	"socks5":    true,
	"http":      true,
	"hysteria2": true,
	"wireguard": true,
	"anytls":    true,
}

// Xray-core 支持的传输层类型白名单（hysteria2 使用专属 Hysteria 传输）。
//
//nolint:gochecknoglobals // Constant-like whitelist
var supportedTransports = map[string]bool{
	"ws":          true,
	"grpc":        true,
	"http":        true,
	"httpupgrade": true,
	"xhttp":       true,
	"splithttp":   true,
	"kcp":         true,
}

// 等价裸 TCP，解析期降级为 Transport=nil。
//
//nolint:gochecknoglobals // Constant-like whitelist
var tcpAliases = map[string]bool{
	"tcp": true, "none": true, "raw": true, "tcpheader": true, "": true,
}

// validUTLSFingerprints 是受支持的 uTLS 客户端指纹白名单（chrome_* 扩展别名在构建配置时映射为 "chrome"）。
//
//nolint:gochecknoglobals // Constant-like whitelist
var validUTLSFingerprints = map[string]bool{
	"":       true,
	"chrome": true, "firefox": true, "safari": true, "ios": true,
	"android": true, "edge": true, "360": true, "qq": true,
	"random": true, "randomized": true, "randomizednoalpn": true,
	"chrome_psk": true, "chrome_psk_shuffle": true,
	"chrome_padding_psk_shuffle": true, "chrome_pq": true, "chrome_pq_psk": true,
}

// normalizeXrayFingerprint 将合法的 uTLS 指纹名归一为 Xray-core 接受的预设名。
func normalizeXrayFingerprint(fp string) string {
	switch strings.ToLower(strings.TrimSpace(fp)) {
	case "":
		return ""
	case "chrome_psk", "chrome_psk_shuffle", "chrome_padding_psk_shuffle", "chrome_pq", "chrome_pq_psk":
		return "chrome"
	default:
		return strings.ToLower(strings.TrimSpace(fp))
	}
}

// applyCapability 是全局唯一 capability 判定点（各解析器尾部调用）。
// 依次判定协议层、TLS uTLS 指纹与传输层。
func applyCapability(n *ParsedNode) {
	if n.Type != "" && !supportedProtocols[n.Type] {
		n.Supported = false
		n.UnsupportedReason = "protocol " + n.Type + " not supported by xray-core"
		return
	}
	if n.TLS != nil && !validUTLSFingerprints[strings.ToLower(strings.TrimSpace(n.TLS.Fingerprint))] {
		n.Supported = false
		n.UnsupportedReason = "tls fingerprint " + n.TLS.Fingerprint + " not supported by xray-core"
		return
	}
	if n.Transport == nil {
		n.Supported = true
		return
	}
	if !supportedTransports[n.Transport.Type] {
		n.Supported = false
		n.UnsupportedReason = "transport " + n.Transport.Type + " not supported by xray-core"
		return
	}
	if n.Type == "anytls" {
		n.Supported = false
		n.UnsupportedReason = "anytls with transport " + n.Transport.Type + " not supported by xray-core"
		return
	}
	if n.TLS != nil && n.TLS.Reality != nil {
		switch n.Transport.Type {
		case "grpc", "xhttp", "splithttp", "http":
		default:
			n.Supported = false
			n.UnsupportedReason = "reality with transport " + n.Transport.Type + " not supported by xray-core"
			return
		}
	}
	n.Supported = true
}

// knownSafeProtocols 是允许公开统计展示的纯协议类型白名单，从根源阻断任何节点 IP、域名、端口或密码混入。
//
//nolint:gochecknoglobals // Constant-like whitelist
var knownSafeProtocols = map[string]bool{
	"direct":    true,
	"vless":     true,
	"vmess":     true,
	"trojan":    true,
	"ss":        true,
	"socks5":    true,
	"socks4":    true,
	"socks4a":   true,
	"http":      true,
	"hysteria2": true,
	"hysteria":  true,
	"wireguard": true,
	"tuic":      true,
	"ssr":       true,
	"anytls":    true,
	"ssh":       true,
}

func normalizeSafeProtocolName(raw string) string {
	switch s := strings.ToLower(strings.TrimSpace(raw)); s {
	case "direct":
		return "direct"
	case "hy2", "hysteria2":
		return "hysteria2"
	case "wg", "wireguard":
		return "wireguard"
	case "socks", "socks5", "socks5h":
		return "socks5"
	case "https", "http":
		return "http"
	case "shadowsocks", "ss":
		return "ss"
	case "shadowsocksr", "ssr":
		return "ssr"
	default:
		if knownSafeProtocols[s] {
			return s
		}
		return ""
	}
}

// SafeProtocolOf 从节点 URI 或 IRCache 中安全提取纯协议名（如 "vless"、"vmess"、"ss"、"direct" 等）。
// 返回值严格受静态协议白名单约束，绝不包含任何节点地址、域名、端口或认证凭据。
func SafeProtocolOf(rawURI string, cache *IRCache) string {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" || trimmed == "express-race://proxy" {
		return ""
	}
	if p := normalizeSafeProtocolName(trimmed); p != "" && !strings.Contains(trimmed, "://") {
		return p
	}
	lower := strings.ToLower(trimmed)
	if lower == "express-race://direct" || lower == "direct" || strings.HasPrefix(lower, "direct://") {
		return "direct"
	}
	if cache != nil {
		if parsed, err := cache.GetOrParse(rawURI); err == nil && parsed != nil {
			if p := normalizeSafeProtocolName(parsed.Type); p != "" {
				return p
			}
		}
	} else {
		if parsed, err := ParseURI(rawURI); err == nil && parsed != nil {
			if p := normalizeSafeProtocolName(parsed.Type); p != "" {
				return p
			}
		}
	}
	if strings.HasPrefix(trimmed, nativeOutboundPrefix) {
		payload, _, _ := strings.Cut(strings.TrimPrefix(trimmed, nativeOutboundPrefix), "#")
		data, err := base64.RawURLEncoding.DecodeString(payload)
		if err != nil {
			data, err = base64.StdEncoding.DecodeString(padB64(payload))
		}
		if err == nil {
			var header struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(data, &header) == nil {
				return normalizeSafeProtocolName(header.Type)
			}
		}
		return ""
	}
	if scheme, _, hasScheme := strings.Cut(trimmed, "://"); hasScheme {
		return normalizeSafeProtocolName(scheme)
	}
	return ""
}
