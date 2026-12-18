package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// connectionIdentity 基于除名称与原始链接外的全部连接参数计算节点身份哈希。
func connectionIdentity(n *ParsedNode) (string, error) {
	connection := *n
	connection.RawURI = ""
	connection.Name = ""
	connection.Supported = false
	connection.UnsupportedReason = ""
	data, err := json.Marshal(connection)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return "connection-v2:" + hex.EncodeToString(digest[:]), nil
}

// OutboundOptionsIdentity 按编译后的 Xray-core 出站参数计算摘要，用于跨订阅格式的节点去重。
func OutboundOptionsIdentity(n *ParsedNode) (string, bool) {
	if n == nil || !n.Supported {
		return "", false
	}
	if n.Type == "anytls" {
		if n.Server == "" || n.Port <= 0 || n.Port > 65535 || n.Password == "" || n.TLS == nil || !n.TLS.Enabled {
			return "", false
		}
		anyOpts := struct {
			Protocol string   `json:"protocol"`
			Server   string   `json:"server"`
			Port     int      `json:"port"`
			Password string   `json:"password"`
			SNI      string   `json:"sni,omitempty"`
			Insecure bool     `json:"insecure,omitempty"`
			ALPN     []string `json:"alpn,omitempty"`
			FP       string   `json:"fp,omitempty"`
			PCS      string   `json:"pcs,omitempty"`
		}{
			Protocol: "anytls",
			Server:   n.Server,
			Port:     n.Port,
			Password: n.Password,
			SNI:      firstNonEmpty(n.TLS.ServerName, n.Server),
			Insecure: n.TLS.Insecure,
			ALPN:     n.TLS.ALPN,
			FP:       normalizeXrayFingerprint(n.TLS.Fingerprint),
			PCS:      n.TLS.PinnedPeerCertSha256,
		}
		data, err := json.Marshal(anyOpts)
		if err != nil {
			return "", false
		}
		digest := sha256.Sum256(data)
		return hex.EncodeToString(digest[:]), true
	}
	outbound, err := buildOutboundFromNode(n)
	if err != nil {
		return "", false
	}
	outbound.Tag = ""
	data, err := json.Marshal(outbound)
	if err != nil {
		return "", false
	}
	configURL := ""
	if n.TLS != nil && n.TLS.ECH != nil {
		configURL = n.TLS.ECH.ConfigURL
	}
	data = append(append(data, 0), outbound.SOCKSVersionHint...)
	data = append(append(data, 0), configURL...)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), true
}
