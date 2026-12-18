package importer

import (
	"encoding/json"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

func applyCommonImportedProxyFields(proxy map[string]any, obj map[string]any) {
	if sni := strings.TrimSpace(ValueToString(obj["Sni"])); sni != "" {
		proxy["sni"] = sni
		proxy["servername"] = sni
	}
	if fp := strings.TrimSpace(ValueToString(obj["Fingerprint"])); fp != "" {
		proxy["client-fingerprint"] = fp
		proxy["fingerprint"] = fp
	}
	if boolValue(obj["AllowInsecure"]) {
		proxy["skip-cert-verify"] = true
	}
	if alpn := splitCSV(ValueToString(obj["Alpn"])); len(alpn) > 0 {
		proxy["alpn"] = alpn
	}
	if pcs := strings.TrimSpace(ValueToString(obj["CertSha"])); pcs != "" {
		proxy["pcs"] = pcs
	}
	if cert := strings.TrimSpace(ValueToString(obj["Cert"])); cert != "" {
		proxy["certificate"] = cert
	}
	if privateKey := strings.TrimSpace(ValueToString(obj["PrivateKey"])); privateKey != "" {
		proxy["private-key"] = privateKey
	}
}

func applyTransportExtras(proxy map[string]any, obj map[string]any, transport map[string]any) {
	network := normalizeImportedNetwork(ValueToString(obj["Network"]))
	if network == "" {
		return
	}

	switch network {
	case "ws":
		proxy["network"] = "ws"
		wsOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(transport["Path"])); path != "" {
			wsOpts["path"] = path
		}
		if host := strings.TrimSpace(ValueToString(transport["Host"])); host != "" {
			wsOpts["headers"] = map[string]any{"Host": host}
		}
		if ed := strings.TrimSpace(firstNonEmpty(ValueToString(transport["MaxEarlyData"]), ValueToString(transport["max-early-data"]), ValueToString(transport["max_early_data"]), ValueToString(transport["ed"]))); ed != "" {
			wsOpts["max-early-data"] = ed
		}
		if edHeader := strings.TrimSpace(firstNonEmpty(ValueToString(transport["EarlyDataHeaderName"]), ValueToString(transport["early-data-header-name"]), ValueToString(transport["early_data_header_name"]))); edHeader != "" {
			wsOpts["early-data-header-name"] = edHeader
		}
		if len(wsOpts) > 0 {
			proxy["ws-opts"] = wsOpts
		}
	case "grpc":
		proxy["network"] = "grpc"
		grpcOpts := map[string]any{}
		if serviceName := strings.TrimSpace(ValueToString(transport["GrpcServiceName"])); serviceName != "" {
			grpcOpts["grpc-service-name"] = serviceName
		}
		if authority := strings.TrimSpace(ValueToString(transport["GrpcAuthority"])); authority != "" {
			grpcOpts["authority"] = authority
		}
		if strings.EqualFold(strings.TrimSpace(ValueToString(transport["GrpcMultiMode"])), "multi") || boolValue(transport["GrpcMultiMode"]) {
			grpcOpts["multiMode"] = true
		}
		if len(grpcOpts) > 0 {
			proxy["grpc-opts"] = grpcOpts
		}
	case "http", "h2":
		proxy["network"] = "http"
		httpOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(transport["Path"])); path != "" {
			httpOpts["path"] = []string{path}
		}
		if host := strings.TrimSpace(ValueToString(transport["Host"])); host != "" {
			httpOpts["headers"] = map[string][]string{"Host": {host}}
		}
		if len(httpOpts) > 0 {
			httpOpts["method"] = "GET"
			proxy["http-opts"] = httpOpts
		}
	case "httpupgrade":
		proxy["network"] = "httpupgrade"
		huOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(transport["Path"])); path != "" {
			huOpts["path"] = path
		}
		if host := strings.TrimSpace(ValueToString(transport["Host"])); host != "" {
			huOpts["host"] = host
		}
		if len(huOpts) > 0 {
			proxy["httpupgrade-opts"] = huOpts
		}
	case "xhttp", "splithttp":
		proxy["network"] = network
		xhttpOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(transport["Path"])); path != "" {
			xhttpOpts["path"] = path
		}
		if host := strings.TrimSpace(ValueToString(transport["Host"])); host != "" {
			xhttpOpts["host"] = host
		}
		if mode := strings.TrimSpace(firstNonEmpty(ValueToString(transport["XhttpMode"]), ValueToString(transport["Mode"]))); mode != "" {
			xhttpOpts["mode"] = mode
		}
		if headers := parseJSONMapString(firstNonEmpty(ValueToString(transport["XhttpExtra"]), ValueToString(transport["Extra"]))); len(headers) > 0 {
			xhttpOpts["extra"] = headers
		}
		if len(xhttpOpts) > 0 {
			proxy["xhttp-opts"] = xhttpOpts
		}
	case "kcp", "mkcp":
		proxy["network"] = "kcp"
		kcpOpts := map[string]any{}
		if seed := strings.TrimSpace(firstNonEmpty(ValueToString(transport["KcpSeed"]), ValueToString(transport["Path"]))); seed != "" {
			kcpOpts["seed"] = seed
		}
		if hdr := strings.TrimSpace(ValueToString(transport["HeaderType"])); hdr != "" {
			kcpOpts["headerType"] = hdr
		}
		if len(kcpOpts) > 0 {
			proxy["kcp-opts"] = kcpOpts
		}
	default:
		proxy["network"] = network
	}
}

func applyImportedTLSFields(proxy map[string]any, obj map[string]any) {
	streamSecurity := strings.ToLower(strings.TrimSpace(ValueToString(obj["StreamSecurity"])))
	switch streamSecurity {
	case "tls":
		proxy["tls"] = true
	case "reality":
		proxy["tls"] = true
		proxy["reality-opts"] = map[string]any{
			"public-key": strings.TrimSpace(ValueToString(obj["PublicKey"])),
			"short-id":   strings.TrimSpace(ValueToString(obj["ShortId"])),
		}
	}
}

func buildImportedNodeFromProxyMap(proxy map[string]any) (exitpool.Node, bool) {
	if len(proxy) == 0 {
		return exitpool.Node{}, false
	}
	raw := proxyMapToURI(proxy)
	if raw == "" {
		return exitpool.Node{}, false
	}
	return ParseImportedNodeLine(raw)
}

func isSingBoxNativeOutboundMap(obj map[string]any) bool {
	typ, hasType := obj["type"]
	if !hasType {
		return false
	}
	if obj["server_port"] != nil || obj["server_ports"] != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(ValueToString(typ)), "wireguard") &&
		(obj["peer_public_key"] != nil || obj["peers"] != nil)
}

func buildImportedNodeFromMap(obj map[string]any) (exitpool.Node, bool) {
	if isSingBoxNativeOutboundMap(obj) {
		data, err := json.Marshal(obj)
		if err != nil {
			return exitpool.Node{}, false
		}
		node, err := transport.ParseNativeOutbound(data)
		if err != nil {
			return exitpool.Node{}, false
		}
		return importedNode(node)
	}
	if proxy := buildImportedProxyFromV2RayNProfile(obj); len(proxy) > 0 {
		return buildImportedNodeFromProxyMap(proxy)
	}
	if proxy := buildImportedProxyFromV2RayOutbound(obj); len(proxy) > 0 {
		return buildImportedNodeFromProxyMap(proxy)
	}
	if proxy := buildImportedProxyFromSIP008(obj); len(proxy) > 0 {
		return buildImportedNodeFromProxyMap(proxy)
	}
	if looksLikeClashProxyMap(obj) {
		return buildClashNode(obj)
	}
	return exitpool.Node{}, false
}

func buildImportedNodesFromSlice(items []any) []exitpool.Node {
	imported := make([]exitpool.Node, 0, len(items))
	for _, item := range items {
		obj := mapValue(item)
		if len(obj) == 0 {
			continue
		}
		if node, ok2 := buildImportedNodeFromMap(obj); ok2 {
			imported = append(imported, node)
		}
	}
	return imported
}

// ParseJSONImportedNodes 解析多形态 JSON 代理订阅与配置：
//   - Xray / V2Ray 出站配置（"outbounds" 数组或单个出站对象）；
//   - 独立出站 JSON 配置（含 server_port / server_ports 或 WireGuard peer 字段的对象）；
//   - Clash JSON、SIP008 与 v2rayN 配置数组或单对象。
func ParseJSONImportedNodes(text string) []exitpool.Node {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}

	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil
	}

	normalized := normalizeYAMLValue(raw)
	if obj, ok := normalized.(map[string]any); ok {
		var nodes []exitpool.Node
		for _, key := range []string{"proxies", "outbounds", "servers"} {
			nodes = append(nodes, buildImportedNodesFromSlice(sliceValue(obj[key]))...)
		}
		if len(nodes) > 0 {
			return nodes
		}
		if node, ok2 := buildImportedNodeFromMap(obj); ok2 {
			return []exitpool.Node{node}
		}
		return nil
	}
	if items, ok := normalized.([]any); ok {
		return buildImportedNodesFromSlice(items)
	}
	return nil
}
