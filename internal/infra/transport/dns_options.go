package transport

import (
	"net"
	"net/url"
	"strconv"
)

// defaultEntryDoHURL 是未显式指定 DoH 地址时使用的默认 DoH 端点。
const defaultEntryDoHURL = "https://doh.pub/dns-query"

// defaultBootstrapDNS 是解析 DoH 服务器域名使用的默认引导 DNS 地址。
const defaultBootstrapDNS = "114.114.114.114"

// xrayDoHOptions 描述校验后的节点级 DoH 解析配置。
type xrayDoHOptions struct {
	BootstrapServer string
	BootstrapPort   uint16
	Server          string
	ServerPort      uint16
	Path            string
	URL             string
}

// dnsOptionsForNode 为携带 TLS 的节点校验并构造规范化 DoH 配置：
//   - 节点为 nil / 无 TLS / TLS 未启用时返回 nil；
//   - ECH 节点携带非空 ConfigURL 时使用该地址，否则回退默认 doh.pub；
//   - DoH URL 必须为 https 协议、非空域名（拒绝纯 IP）且端口在 1..65535 范围内；
//   - DoH URL 的 path 与 query 原样透传。
func dnsOptionsForNode(n *ParsedNode) *xrayDoHOptions {
	if n == nil || n.TLS == nil || !n.TLS.Enabled {
		return nil
	}
	doh := defaultEntryDoHURL
	if n.TLS.ECH != nil && n.TLS.ECH.PublicName != "" && n.TLS.ECH.ConfigURL != "" {
		doh = n.TLS.ECH.ConfigURL
	}
	u, err := url.Parse(doh)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	portNum, convErr := strconv.Atoi(port)
	if convErr != nil || portNum < 1 || portNum > 65535 {
		return nil
	}
	path := u.Path
	if path == "" || path == "/" {
		path = "/dns-query"
	}
	rawPath := path
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}

	hostPort := u.Hostname()
	if portNum != 443 {
		hostPort = net.JoinHostPort(u.Hostname(), strconv.Itoa(portNum))
	}
	rebuilt := url.URL{
		Scheme:   "https",
		Host:     hostPort,
		Path:     rawPath,
		RawQuery: u.RawQuery,
	}
	return &xrayDoHOptions{
		BootstrapServer: defaultBootstrapDNS,
		BootstrapPort:   53,
		Server:          u.Hostname(),
		ServerPort:      uint16(portNum),
		Path:            path,
		URL:             rebuilt.String(),
	}
}

// echConfigListForNode 为 ECH 节点产出 Xray-core tlsSettings.echConfigList 字符串
// （形如 "cloudflare-ech.com+https://dns.alidns.com/dns-query"）。
func echConfigListForNode(n *ParsedNode) string {
	if n == nil || n.TLS == nil || !n.TLS.Enabled || n.TLS.ECH == nil || n.TLS.ECH.PublicName == "" {
		return ""
	}
	opts := dnsOptionsForNode(n)
	if opts == nil {
		return ""
	}
	return n.TLS.ECH.PublicName + "+" + opts.URL
}
