package transport

import (
	"log"
	"net"
	"net/netip"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// applyIPV6Policy 按配置对 Xray outbound 注入 IPv6 与宿主机绑定策略：
//   - force_node_ipv6：节点 server 为域名时，设置 sockopt.domainStrategy = "ForceIPv6"
//     （拨号前亦配合 LookupNetIP("ip6") 预解析为 IPv6 字面量并保留原域名 SNI）。
//     server 为 IP 字面量时域策略不适用，记录日志并跳过。
//   - 宿主机绑定：host_ipv6_address 优先（设 outbound.sendThrough），否则 host_ipv6_interface
//     （设 streamSettings.sockopt.interface）。地址非法时跳过并记录日志，避免 panic。
//
// 返回是否实际对 outbound 做出改动（便于调用方调试日志）。
func applyIPV6Policy(o *xrayOutboundConfig, n *ParsedNode, cfg config.ConfigProvider) bool {
	if o == nil || cfg == nil {
		return false
	}
	changed := false

	if cfg.ForceNodeIPv6() {
		if n != nil && net.ParseIP(n.Server) == nil {
			o.ensureSockopt().DomainStrategy = "ForceIPv6"
			changed = true
		} else if n != nil {
			log.Printf("[Transport] force_node_ipv6 对 IP 节点无效 (server=%q)，跳过", n.Server)
		}
	}

	if addr := cfg.HostIPv6Address(); addr != "" {
		parsed, err := netip.ParseAddr(addr)
		if err != nil {
			log.Printf("[Transport] host_ipv6_address 无效 (%q)，跳过绑定: %v", addr, err)
		} else {
			o.SendThrough = parsed.String()
			if o.StreamSettings != nil && o.StreamSettings.Sockopt != nil {
				o.StreamSettings.Sockopt.Interface = ""
			}
			changed = true
		}
	} else if iface := cfg.HostIPv6Interface(); iface != "" {
		o.ensureSockopt().Interface = iface
		o.SendThrough = ""
		changed = true
	}

	return changed
}
