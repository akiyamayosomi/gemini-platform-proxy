package transport

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

const nativeOutboundPrefix = "sing-box://"

// jsonStringList 解析 JSON 单字符串或字符串数组。
type jsonStringList []string

func (l *jsonStringList) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		if single != "" {
			*l = []string{single}
		} else {
			*l = nil
		}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(data, &multi); err == nil {
		*l = multi
		return nil
	}
	return errors.New("expected string or []string")
}

// jsonHTTPHeaders 兼容 {"K": "v"} 与 {"K": ["v1", "v2"]}。
type jsonHTTPHeaders map[string][]string

func (h *jsonHTTPHeaders) UnmarshalJSON(data []byte) error {
	var raw map[string]jsonStringList
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make(map[string][]string, len(raw))
	for k, v := range raw {
		out[k] = []string(v)
	}
	*h = out
	return nil
}

// jsonSingObfs 兼容 Hysteria v1 字符串 obfs 与 Hysteria2 {"type":"salamander","password":"..."}。
type jsonSingObfs struct {
	Type     string `json:"type"`
	Password string `json:"password"`
}

func (o *jsonSingObfs) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		o.Type = s
		return nil
	}
	type alias jsonSingObfs
	var obj alias
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*o = jsonSingObfs(obj)
	return nil
}

// jsonWGReserved 兼容 [1, 2, 3] 数字数组与 Base64 字符串。
type jsonWGReserved []byte

func (r *jsonWGReserved) UnmarshalJSON(data []byte) error {
	var b64 string
	if err := json.Unmarshal(data, &b64); err == nil {
		if b64 == "" {
			*r = nil
			return nil
		}
		dec, err := base64.StdEncoding.DecodeString(padB64(b64))
		if err != nil {
			return err
		}
		*r = dec
		return nil
	}
	var nums []uint8
	if err := json.Unmarshal(data, &nums); err != nil {
		return err
	}
	*r = nums
	return nil
}

type rawSingTLS struct {
	Enabled               bool           `json:"enabled"`
	ServerName            string         `json:"server_name"`
	Insecure              bool           `json:"insecure"`
	ALPN                  jsonStringList `json:"alpn"`
	CertificatePath       string         `json:"certificate_path"`
	ClientCertificatePath string         `json:"client_certificate_path"`
	ClientKeyPath         string         `json:"client_key_path"`
	KeyPath               string         `json:"key_path"`
	UTLS                  *struct {
		Enabled     bool   `json:"enabled"`
		Fingerprint string `json:"fingerprint"`
	} `json:"utls"`
	Reality *struct {
		Enabled   bool   `json:"enabled"`
		PublicKey string `json:"public_key"`
		ShortID   string `json:"short_id"`
	} `json:"reality"`
	ECH *struct {
		Enabled         bool   `json:"enabled"`
		QueryServerName string `json:"query_server_name"`
		ConfigPath      string `json:"config_path"`
	} `json:"ech"`
}

type rawSingTransport struct {
	Type                string          `json:"type"`
	Path                string          `json:"path"`
	Host                jsonStringList  `json:"host"`
	Headers             jsonHTTPHeaders `json:"headers"`
	ServiceName         string          `json:"service_name"`
	Method              string          `json:"method"`
	Mode                string          `json:"mode"`
	MaxEarlyData        uint32          `json:"max_early_data"`
	EarlyDataHeaderName string          `json:"early_data_header_name"`
}

type rawSingWGPeer struct {
	Server       string         `json:"server"`
	ServerPort   int            `json:"server_port"`
	PublicKey    string         `json:"public_key"`
	PreSharedKey string         `json:"pre_shared_key"`
	Reserved     jsonWGReserved `json:"reserved"`
}

type rawSingOutbound struct {
	Type        string         `json:"type"`
	Tag         string         `json:"tag"`
	Server      string         `json:"server"`
	ServerPort  int            `json:"server_port"`
	ServerPorts jsonStringList `json:"server_ports"`

	UUID           string `json:"uuid"`
	Password       string `json:"password"`
	Username       string `json:"username"`
	User           string `json:"user"`
	Method         string `json:"method"`
	Security       string `json:"security"`
	AlterID        int    `json:"alter_id"`
	Flow           string `json:"flow"`
	PacketEncoding string `json:"packet_encoding"`
	Version        string `json:"version"`

	Obfs              *jsonSingObfs `json:"obfs"`
	ObfsParam         string        `json:"obfs_param"`
	Protocol          string        `json:"protocol"`
	ProtocolParam     string        `json:"protocol_param"`
	AuthStr           string        `json:"auth_str"`
	Auth              string        `json:"auth"`
	CongestionControl string        `json:"congestion_control"`
	UDPRelayMode      string        `json:"udp_relay_mode"`
	Plugin            string        `json:"plugin"`
	PluginOpts        string        `json:"plugin_opts"`

	// SSH 参数
	PrivateKey           jsonStringList `json:"private_key"`
	PrivateKeyPath       string         `json:"private_key_path"`
	PrivateKeyPassphrase string         `json:"private_key_passphrase"`

	// WireGuard 参数（仅当 type=="wireguard" 时 private_key 作为 WG 私钥）
	LocalAddress  jsonStringList  `json:"local_address"`
	PeerPublicKey string          `json:"peer_public_key"`
	PreSharedKey  string          `json:"pre_shared_key"`
	Reserved      jsonWGReserved  `json:"reserved"`
	MTU           int             `json:"mtu"`
	Peers         []rawSingWGPeer `json:"peers"`

	TLS       *rawSingTLS       `json:"tls"`
	Transport *rawSingTransport `json:"transport"`

	// Dialer 安全审计字段：独立节点禁止依赖外部路由或宿主机网络绑定
	Detour              string          `json:"detour"`
	BindInterface       string          `json:"bind_interface"`
	ProtectPath         string          `json:"protect_path"`
	NetNs               string          `json:"netns"`
	Inet4BindAddress    string          `json:"inet4_bind_address"`
	Inet6BindAddress    string          `json:"inet6_bind_address"`
	RoutingMark         int             `json:"routing_mark"`
	DomainResolver      json.RawMessage `json:"domain_resolver"`
	NetworkStrategy     string          `json:"network_strategy"`
	NetworkType         jsonStringList  `json:"network_type"`
	FallbackNetworkType jsonStringList  `json:"fallback_network_type"`
	TCPFastOpen         bool            `json:"tcp_fast_open"`
}

func hasNonNullJSON(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

// ParseNativeOutbound 解析独立出站 JSON 配置并转换为 *ParsedNode。
func ParseNativeOutbound(data []byte) (*ParsedNode, error) {
	var rawMap map[string]any
	if err := json.Unmarshal(data, &rawMap); err != nil || len(rawMap) == 0 {
		return nil, errors.New("invalid sing-box outbound options")
	}
	var raw rawSingOutbound
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("invalid sing-box outbound options")
	}

	nodeType := strings.ToLower(strings.TrimSpace(raw.Type))
	switch nodeType {
	case "socks":
		nodeType = "socks5"
	case "shadowsocks":
		nodeType = "ss"
	case "shadowsocksr":
		nodeType = "ssr"
	case "http", "vmess", "vless", "trojan", "hysteria2", "wireguard",
		"ssh", "anytls", "hysteria", "tuic", "ssr":
	default:
		return nil, errors.New("sing-box outbound is not a supported standalone proxy")
	}

	server := strings.TrimSpace(raw.Server)
	port := raw.ServerPort
	switch nodeType {
	case "hysteria", "hysteria2":
		port = firstHopPort(port, raw.ServerPorts)
	case "wireguard":
		if (server == "" || port == 0) && len(raw.Peers) > 0 {
			if server == "" {
				server = strings.TrimSpace(raw.Peers[0].Server)
			}
			if port == 0 {
				port = raw.Peers[0].ServerPort
			}
		}
	}
	if server == "" || port <= 0 || port > 65535 {
		return nil, errors.New("sing-box outbound needs a server and port")
	}

	if raw.Detour != "" || raw.BindInterface != "" || raw.ProtectPath != "" ||
		raw.NetNs != "" || raw.Inet4BindAddress != "" || raw.Inet6BindAddress != "" ||
		raw.RoutingMark != 0 || hasNonNullJSON(raw.DomainResolver) || raw.NetworkStrategy != "" ||
		len(raw.NetworkType) > 0 || len(raw.FallbackNetworkType) > 0 {
		return nil, errors.New("sing-box outbound depends on external routing or host configuration")
	}
	if raw.PrivateKeyPath != "" {
		return nil, errors.New("sing-box outbound references a local SSH key")
	}

	name := strings.TrimSpace(raw.Tag)
	node := &ParsedNode{
		Type:           nodeType,
		Name:           name,
		Server:         server,
		Port:           port,
		UUID:           raw.UUID,
		Password:       raw.Password,
		Username:       firstNonEmpty(raw.Username, raw.User),
		Flow:           raw.Flow,
		PacketEncoding: raw.PacketEncoding,
	}

	switch nodeType {
	case "vmess":
		node.Cipher = "auto"
		node.Security = firstNonEmpty(raw.Security, "auto")
		node.AlterID = raw.AlterID
	case "ss":
		node.Cipher = normalizeSSMethod(raw.Method)
		if raw.Plugin != "" {
			node.Plugin = strings.ToLower(strings.TrimSpace(raw.Plugin))
			node.PluginOptions = raw.PluginOpts
		}
	case "ssr":
		node.Cipher = raw.Method
		node.Protocol = raw.Protocol
		node.ProtocolParam = raw.ProtocolParam
		node.ObfsParam = raw.ObfsParam
		if raw.Obfs != nil {
			node.Obfs = raw.Obfs.Type
		}
	case "socks5":
		node.SOCKSVersion = firstNonEmpty(raw.Version, "5")
	case "hysteria2":
		if len(raw.ServerPorts) > 0 {
			if normalized, ok := parseHysteria2Ports(strings.Join(raw.ServerPorts, ",")); ok {
				node.ServerPorts = normalized
			}
		}
		if raw.Obfs != nil && raw.Obfs.Type != "" {
			node.Obfs = raw.Obfs.Type
			node.ObfsPassword = raw.Obfs.Password
		}
	case "hysteria":
		node.AuthString = firstNonEmpty(raw.AuthStr, raw.Auth)
		if raw.Obfs != nil {
			node.Obfs = raw.Obfs.Type
		}
	case "tuic":
		node.CongestionControl = raw.CongestionControl
		node.UDPRelayMode = raw.UDPRelayMode
	case "ssh":
		if len(raw.PrivateKey) > 0 {
			node.SSHPrivateKey = raw.PrivateKey[0]
		}
		node.SSHPrivateKeyPassphrase = raw.PrivateKeyPassphrase
	case "wireguard":
		if len(raw.PrivateKey) > 0 {
			node.WGSecretKey = raw.PrivateKey[0]
		}
		node.WGPublicKey = raw.PeerPublicKey
		node.WGPreSharedKey = raw.PreSharedKey
		node.WGReserved = raw.Reserved
		if len(raw.Peers) > 0 {
			if node.WGPublicKey == "" {
				node.WGPublicKey = raw.Peers[0].PublicKey
			}
			if node.WGPreSharedKey == "" {
				node.WGPreSharedKey = raw.Peers[0].PreSharedKey
			}
			if len(node.WGReserved) == 0 {
				node.WGReserved = raw.Peers[0].Reserved
			}
		}
		if len(raw.LocalAddress) > 0 {
			node.WGLocalAddress = []string(raw.LocalAddress)
		}
		node.WGMTU = raw.MTU
	}

	if raw.TLS != nil {
		if raw.TLS.CertificatePath != "" || raw.TLS.ClientCertificatePath != "" ||
			raw.TLS.ClientKeyPath != "" || raw.TLS.KeyPath != "" ||
			(raw.TLS.ECH != nil && raw.TLS.ECH.ConfigPath != "") {
			return nil, errors.New("sing-box outbound references a local TLS file")
		}
		if raw.TLS.Enabled {
			tlsOpts := &TLSOptions{
				Enabled:    true,
				ServerName: firstNonEmpty(raw.TLS.ServerName, server),
				Insecure:   raw.TLS.Insecure,
			}
			if len(raw.TLS.ALPN) > 0 {
				tlsOpts.ALPN = []string(raw.TLS.ALPN)
			}
			if raw.TLS.UTLS != nil && raw.TLS.UTLS.Enabled {
				tlsOpts.Fingerprint = raw.TLS.UTLS.Fingerprint
			}
			if raw.TLS.Reality != nil && raw.TLS.Reality.Enabled {
				tlsOpts.Reality = &RealityOptions{
					PublicKey: raw.TLS.Reality.PublicKey,
					ShortID:   raw.TLS.Reality.ShortID,
				}
				if tlsOpts.Fingerprint == "" {
					tlsOpts.Fingerprint = "chrome"
				}
			}
			if raw.TLS.ECH != nil && raw.TLS.ECH.Enabled && raw.TLS.ECH.QueryServerName != "" {
				tlsOpts.ECH = &ECHOptions{PublicName: raw.TLS.ECH.QueryServerName}
			}
			node.TLS = tlsOpts
		}
	}

	if nodeType == "anytls" {
		if raw.Password == "" || node.TLS == nil || raw.TCPFastOpen {
			return nil, errors.New("invalid sing-box AnyTLS options")
		}
	}

	if raw.Transport != nil {
		trType := strings.ToLower(strings.TrimSpace(raw.Transport.Type))
		if trType != "" && !tcpAliases[trType] {
			tr := &TransportOptions{
				Type:                trType,
				Path:                raw.Transport.Path,
				ServiceName:         raw.Transport.ServiceName,
				Method:              raw.Transport.Method,
				Mode:                raw.Transport.Mode,
				MaxEarlyData:        raw.Transport.MaxEarlyData,
				EarlyDataHeaderName: raw.Transport.EarlyDataHeaderName,
			}
			if len(raw.Transport.Host) > 0 {
				tr.Host = raw.Transport.Host[0]
			}
			if len(raw.Transport.Headers) > 0 {
				tr.Headers = make(map[string][]string, len(raw.Transport.Headers))
				for k, v := range raw.Transport.Headers {
					cp := make([]string, len(v))
					copy(cp, v)
					tr.Headers[k] = cp
					if tr.Host == "" && strings.EqualFold(k, "Host") && len(v) > 0 {
						tr.Host = v[0]
					}
				}
			}
			node.Transport = tr
		}
	}

	applyCapability(node)

	delete(rawMap, "tag")
	canonicalBytes, err := json.Marshal(rawMap)
	if err != nil {
		return nil, errors.New("could not encode sing-box outbound options")
	}
	node.NativeOutbound = canonicalBytes
	node.RawURI = nativeOutboundPrefix + base64.RawURLEncoding.EncodeToString(node.NativeOutbound)
	if name != "" {
		node.RawURI += "#" + url.PathEscape(name)
	}
	return node, nil
}

func firstHopPort(port int, ranges []string) int {
	if port != 0 || len(ranges) == 0 {
		return port
	}
	start, _, _ := strings.Cut(ranges[0], ":")
	if strings.Contains(start, "-") {
		start, _, _ = strings.Cut(start, "-")
	}
	value, _ := strconv.ParseUint(strings.TrimSpace(start), 10, 16)
	return int(value)
}

func parseNativeOutboundURI(uri string) (*ParsedNode, error) {
	payload, fragment, _ := strings.Cut(strings.TrimPrefix(uri, nativeOutboundPrefix), "#")
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, errors.New("invalid sing-box outbound encoding")
	}
	node, err := ParseNativeOutbound(data)
	if err != nil {
		return nil, err
	}
	node.RawURI = uri
	if name, err := url.PathUnescape(fragment); err == nil && name != "" {
		node.Name = name
	}
	return node, nil
}
