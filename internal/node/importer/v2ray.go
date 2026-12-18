package importer

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"strconv"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

func v2rayNConfigType(v any) int {
	switch x := v.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "vmess":
			return 1
		case "shadowsocks", "ss":
			return 3
		case "socks", "socks5":
			return 4
		case "vless":
			return 5
		case "trojan":
			return 6
		case "hysteria2", "hy2":
			return 7
		case "tuic":
			return 8
		case "wireguard":
			return 9
		case "http":
			return 10
		case "anytls":
			return 11
		case "naive":
			return 12
		default:
			return intValue(x)
		}
	default:
		return intValue(v)
	}
}

func buildImportedProxyFromV2RayNProfile(obj map[string]any) map[string]any {
	cfgType := v2rayNConfigType(obj["ConfigType"])
	if cfgType == 0 {
		return nil
	}

	name := firstNonEmpty(ValueToString(obj["Remarks"]), ValueToString(obj["Name"]))
	server := strings.TrimSpace(ValueToString(obj["Address"]))
	port := intValue(obj["Port"])
	password := strings.TrimSpace(ValueToString(obj["Password"]))
	username := strings.TrimSpace(ValueToString(obj["Username"]))
	proto := nestedObject(obj, "ProtoExtraObj", "ProtoExtra")
	transportExtra := nestedObject(obj, "TransportExtraObj", "TransportExtra")

	switch cfgType {
	case 1:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":    name,
			"type":    "vmess",
			"server":  server,
			"port":    port,
			"uuid":    password,
			"cipher":  firstNonEmpty(ValueToString(proto["VmessSecurity"]), "auto"),
			"alterId": intValue(proto["AlterId"]),
			"udp":     true,
		}
		applyCommonImportedProxyFields(proxy, obj)
		applyImportedTLSFields(proxy, obj)
		applyTransportExtras(proxy, obj, transportExtra)
		return proxy
	case 3:
		method := strings.TrimSpace(ValueToString(proto["SsMethod"]))
		if server == "" || port == 0 || password == "" || method == "" {
			return nil
		}
		return map[string]any{
			"name":     name,
			"type":     "ss",
			"server":   server,
			"port":     port,
			"cipher":   method,
			"password": password,
			"udp":      true,
		}
	case 4:
		if server == "" || port == 0 {
			return nil
		}
		return map[string]any{
			"name":     name,
			"type":     "socks5",
			"server":   server,
			"port":     port,
			"username": username,
			"password": password,
			"udp":      true,
		}
	case 5:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":       name,
			"type":       "vless",
			"server":     server,
			"port":       port,
			"uuid":       password,
			"encryption": firstNonEmpty(ValueToString(proto["VlessEncryption"]), "none"),
			"udp":        true,
		}
		if flow := strings.TrimSpace(ValueToString(proto["Flow"])); flow != "" {
			proxy["flow"] = flow
		}
		applyCommonImportedProxyFields(proxy, obj)
		applyImportedTLSFields(proxy, obj)
		applyTransportExtras(proxy, obj, transportExtra)
		return proxy
	case 6:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "trojan",
			"server":   server,
			"port":     port,
			"password": password,
			"udp":      true,
		}
		applyCommonImportedProxyFields(proxy, obj)
		applyImportedTLSFields(proxy, obj)
		applyTransportExtras(proxy, obj, transportExtra)
		return proxy
	case 7:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "hysteria2",
			"server":   server,
			"port":     port,
			"password": password,
			"udp":      true,
		}
		if ports := strings.TrimSpace(firstNonEmpty(ValueToString(proto["Ports"]), ValueToString(obj["Ports"]))); ports != "" {
			proxy["ports"] = strings.ReplaceAll(ports, ":", "-")
		}
		if obfsPassword := strings.TrimSpace(ValueToString(proto["SalamanderPass"])); obfsPassword != "" {
			proxy["obfs"] = "salamander"
			proxy["obfs-password"] = obfsPassword
		}
		applyCommonImportedProxyFields(proxy, obj)
		return proxy
	case 8:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "tuic",
			"server":   server,
			"port":     port,
			"password": password,
			"udp":      true,
		}
		if username != "" {
			proxy["uuid"] = username
		} else {
			proxy["uuid"] = password
			proxy["token"] = password
		}
		if cc := strings.TrimSpace(ValueToString(proto["CongestionControl"])); cc != "" {
			proxy["congestion-controller"] = cc
		}
		applyCommonImportedProxyFields(proxy, obj)
		return proxy
	case 9:
		pubKey := strings.TrimSpace(firstNonEmpty(ValueToString(proto["WgPublicKey"]), ValueToString(obj["PublicKey"])))
		if server == "" || port == 0 || password == "" || pubKey == "" {
			return nil
		}
		proxy := map[string]any{
			"name":        name,
			"type":        "wireguard",
			"server":      server,
			"port":        port,
			"private-key": password,
			"public-key":  pubKey,
		}
		if addr := strings.TrimSpace(ValueToString(proto["WgInterfaceAddress"])); addr != "" {
			proxy["address"] = splitCSV(addr)
		}
		if reserved := strings.TrimSpace(ValueToString(proto["WgReserved"])); reserved != "" {
			proxy["reserved"] = reserved
		}
		if mtu := intValue(proto["WgMtu"]); mtu > 0 {
			proxy["mtu"] = mtu
		}
		return proxy
	case 10:
		if server == "" || port == 0 {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "http",
			"server":   server,
			"port":     port,
			"username": username,
			"password": password,
		}
		applyCommonImportedProxyFields(proxy, obj)
		applyImportedTLSFields(proxy, obj)
		return proxy
	case 11:
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "anytls",
			"server":   server,
			"port":     port,
			"password": password,
			"udp":      true,
		}
		applyCommonImportedProxyFields(proxy, obj)
		return proxy
	default:
		return nil
	}
}

func hasUnsafeXrayOutboundDeps(obj map[string]any, stream map[string]any) bool {
	if strings.TrimSpace(ValueToString(obj["sendThrough"])) != "" {
		return true
	}
	if len(mapValue(obj["proxySettings"])) > 0 {
		return true
	}
	sockopt := mapValue(stream["sockopt"])
	if strings.TrimSpace(ValueToString(sockopt["dialerProxy"])) != "" ||
		strings.TrimSpace(ValueToString(sockopt["interface"])) != "" ||
		intValue(sockopt["mark"]) != 0 {
		return true
	}
	tlsSettings := mapValue(stream["tlsSettings"])
	for _, certItem := range sliceValue(tlsSettings["certificates"]) {
		certMap := mapValue(certItem)
		if strings.TrimSpace(ValueToString(certMap["certificateFile"])) != "" ||
			strings.TrimSpace(ValueToString(certMap["keyFile"])) != "" {
			return true
		}
	}
	return false
}

func applyV2RayStreamSettings(proxy map[string]any, stream map[string]any) {
	if len(stream) == 0 {
		return
	}

	network := strings.ToLower(strings.TrimSpace(firstNonEmpty(ValueToString(stream["network"]), ValueToString(stream["method"]))))
	switch network {
	case "ws", "websocket":
		proxy["network"] = "ws"
		wsSettings := mapValue(stream["wsSettings"])
		wsOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(wsSettings["path"])); path != "" {
			wsOpts["path"] = path
		}
		headers := mapValue(wsSettings["headers"])
		if host := strings.TrimSpace(firstNonEmpty(ValueToString(wsSettings["host"]), ValueToString(headers["Host"]), ValueToString(headers["host"]))); host != "" {
			wsOpts["host"] = host
			wsOpts["headers"] = map[string]any{"Host": host}
		}
		if len(wsOpts) > 0 {
			proxy["ws-opts"] = wsOpts
		}
	case "grpc":
		proxy["network"] = "grpc"
		grpcSettings := mapValue(stream["grpcSettings"])
		grpcOpts := map[string]any{}
		if serviceName := strings.TrimSpace(firstNonEmpty(ValueToString(grpcSettings["serviceName"]), ValueToString(grpcSettings["grpc-service-name"]))); serviceName != "" {
			grpcOpts["grpc-service-name"] = serviceName
		}
		if authority := strings.TrimSpace(ValueToString(grpcSettings["authority"])); authority != "" {
			grpcOpts["authority"] = authority
		}
		if boolValue(grpcSettings["multiMode"]) {
			grpcOpts["multiMode"] = true
		}
		if len(grpcOpts) > 0 {
			proxy["grpc-opts"] = grpcOpts
		}
	case "http", "h2":
		proxy["network"] = "http"
		httpSettings := mapValue(stream["httpSettings"])
		httpOpts := map[string]any{"method": firstNonEmpty(ValueToString(httpSettings["method"]), "GET")}
		if path := strings.TrimSpace(ValueToString(httpSettings["path"])); path != "" {
			httpOpts["path"] = []string{path}
		}
		hostValue := httpSettings["host"]
		if hosts := sliceValue(hostValue); len(hosts) > 0 {
			host := strings.TrimSpace(ValueToString(hosts[0]))
			if host != "" {
				httpOpts["headers"] = map[string][]string{"Host": {host}}
			}
		} else if host := strings.TrimSpace(ValueToString(hostValue)); host != "" {
			httpOpts["headers"] = map[string][]string{"Host": {host}}
		}
		proxy["http-opts"] = httpOpts
	case "httpupgrade":
		proxy["network"] = "httpupgrade"
		huSettings := mapValue(stream["httpupgradeSettings"])
		huOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(huSettings["path"])); path != "" {
			huOpts["path"] = path
		}
		if host := strings.TrimSpace(ValueToString(huSettings["host"])); host != "" {
			huOpts["host"] = host
		}
		if len(huOpts) > 0 {
			proxy["httpupgrade-opts"] = huOpts
		}
	case "xhttp", "splithttp":
		proxy["network"] = network
		xSettings := mapValue(stream["xhttpSettings"])
		if len(xSettings) == 0 {
			xSettings = mapValue(stream["splithttpSettings"])
		}
		xOpts := map[string]any{}
		if path := strings.TrimSpace(ValueToString(xSettings["path"])); path != "" {
			xOpts["path"] = path
		}
		if host := strings.TrimSpace(ValueToString(xSettings["host"])); host != "" {
			xOpts["host"] = host
		}
		if mode := strings.TrimSpace(ValueToString(xSettings["mode"])); mode != "" {
			xOpts["mode"] = mode
		}
		if extra := mapValue(xSettings["extra"]); len(extra) > 0 {
			xOpts["extra"] = extra
		}
		if len(xOpts) > 0 {
			proxy["xhttp-opts"] = xOpts
		}
	case "kcp", "mkcp":
		proxy["network"] = "kcp"
		kcpSettings := mapValue(stream["kcpSettings"])
		kcpOpts := map[string]any{}
		if seed := strings.TrimSpace(ValueToString(kcpSettings["seed"])); seed != "" {
			kcpOpts["seed"] = seed
		}
		if hdrType := strings.TrimSpace(ValueToString(mapValue(kcpSettings["header"])["type"])); hdrType != "" {
			kcpOpts["headerType"] = hdrType
		}
		finalMask := mapValue(stream["finalmask"])
		for _, item := range sliceValue(finalMask["udp"]) {
			m := mapValue(item)
			if strings.EqualFold(ValueToString(m["type"]), "mkcp-legacy") {
				ms := mapValue(m["settings"])
				if seed := strings.TrimSpace(ValueToString(ms["value"])); seed != "" {
					kcpOpts["seed"] = seed
				}
				if hdr := strings.TrimSpace(ValueToString(ms["header"])); hdr != "" {
					kcpOpts["headerType"] = hdr
				}
			}
		}
		if len(kcpOpts) > 0 {
			proxy["kcp-opts"] = kcpOpts
		}
	}

	security := strings.ToLower(strings.TrimSpace(ValueToString(stream["security"])))
	switch security {
	case "tls":
		proxy["tls"] = true
		tlsSettings := mapValue(stream["tlsSettings"])
		if sni := strings.TrimSpace(firstNonEmpty(ValueToString(tlsSettings["serverName"]), ValueToString(tlsSettings["sni"]))); sni != "" {
			proxy["servername"] = sni
			proxy["sni"] = sni
		}
		if fp := strings.TrimSpace(firstNonEmpty(ValueToString(tlsSettings["fingerprint"]), ValueToString(tlsSettings["fp"]))); fp != "" {
			proxy["client-fingerprint"] = fp
			proxy["fingerprint"] = fp
		}
		if boolValue(tlsSettings["allowInsecure"]) {
			proxy["skip-cert-verify"] = true
		}
		if alpn := proxyStrList(tlsSettings["alpn"]); len(alpn) > 0 {
			proxy["alpn"] = alpn
		}
		if pcs := strings.TrimSpace(ValueToString(tlsSettings["pinnedPeerCertSha256"])); pcs != "" {
			proxy["pcs"] = pcs
		}
		if vcn := strings.TrimSpace(ValueToString(tlsSettings["verifyPeerCertByName"])); vcn != "" {
			proxy["vcn"] = vcn
		}
		if ech := strings.TrimSpace(ValueToString(tlsSettings["echConfigList"])); ech != "" {
			proxy["ech"] = ech
		}
	case "reality":
		proxy["tls"] = true
		realitySettings := mapValue(stream["realitySettings"])
		if sni := strings.TrimSpace(firstNonEmpty(ValueToString(realitySettings["serverName"]), ValueToString(realitySettings["sni"]))); sni != "" {
			proxy["servername"] = sni
			proxy["sni"] = sni
		}
		if fp := strings.TrimSpace(firstNonEmpty(ValueToString(realitySettings["fingerprint"]), ValueToString(realitySettings["fp"]))); fp != "" {
			proxy["client-fingerprint"] = fp
			proxy["fingerprint"] = fp
		}
		pubKey := strings.TrimSpace(firstNonEmpty(ValueToString(realitySettings["publicKey"]), ValueToString(realitySettings["password"])))
		proxy["reality-opts"] = map[string]any{
			"public-key": pubKey,
			"short-id":   strings.TrimSpace(firstNonEmpty(ValueToString(realitySettings["shortId"]), ValueToString(realitySettings["short-id"]))),
		}
	}
}

// buildImportedProxyFromV2RayOutbound 解析 Xray / V2Ray 出站 JSON（支持嵌套 vnext/servers 与扁平 settings 结构）。
func buildImportedProxyFromV2RayOutbound(obj map[string]any) map[string]any {
	protocol := strings.ToLower(strings.TrimSpace(ValueToString(obj["protocol"])))
	if protocol == "" {
		return nil
	}

	streamSettings := mapValue(obj["streamSettings"])
	if hasUnsafeXrayOutboundDeps(obj, streamSettings) {
		return nil
	}

	name := firstNonEmpty(ValueToString(obj["remarks"]), ValueToString(obj["tag"]), protocol)
	settings := mapValue(obj["settings"])

	switch protocol {
	case "vmess", "vless":
		vnext := firstMapValue(settings["vnext"])
		user := firstMapValue(vnext["users"])
		server := firstNonEmpty(ValueToString(vnext["address"]), ValueToString(settings["address"]))
		port := intValue(vnext["port"])
		if port == 0 {
			port = intValue(settings["port"])
		}
		id := firstNonEmpty(ValueToString(user["id"]), ValueToString(settings["id"]))
		if server == "" || port == 0 || id == "" {
			return nil
		}
		proxy := map[string]any{
			"name":   name,
			"type":   protocol,
			"server": server,
			"port":   port,
			"uuid":   id,
			"udp":    true,
		}
		if protocol == "vmess" {
			proxy["cipher"] = firstNonEmpty(ValueToString(user["security"]), ValueToString(settings["security"]), "auto")
			alterID := intValue(user["alterId"])
			if alterID == 0 {
				alterID = intValue(settings["alterId"])
			}
			proxy["alterId"] = alterID
		} else {
			proxy["encryption"] = firstNonEmpty(ValueToString(user["encryption"]), ValueToString(settings["encryption"]), "none")
			if flow := firstNonEmpty(ValueToString(user["flow"]), ValueToString(settings["flow"])); flow != "" {
				proxy["flow"] = flow
			}
		}
		applyV2RayStreamSettings(proxy, streamSettings)
		return proxy

	case "trojan":
		serverInfo := firstMapValue(settings["servers"])
		server := firstNonEmpty(ValueToString(serverInfo["address"]), ValueToString(settings["address"]))
		port := intValue(serverInfo["port"])
		if port == 0 {
			port = intValue(settings["port"])
		}
		password := firstNonEmpty(ValueToString(serverInfo["password"]), ValueToString(settings["password"]))
		if server == "" || port == 0 || password == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "trojan",
			"server":   server,
			"port":     port,
			"password": password,
			"udp":      true,
		}
		applyV2RayStreamSettings(proxy, streamSettings)
		return proxy

	case "shadowsocks":
		serverInfo := firstMapValue(settings["servers"])
		server := firstNonEmpty(ValueToString(serverInfo["address"]), ValueToString(settings["address"]))
		port := intValue(serverInfo["port"])
		if port == 0 {
			port = intValue(settings["port"])
		}
		password := firstNonEmpty(ValueToString(serverInfo["password"]), ValueToString(settings["password"]))
		method := firstNonEmpty(ValueToString(serverInfo["method"]), ValueToString(settings["method"]))
		if server == "" || port == 0 || password == "" || method == "" {
			return nil
		}
		return map[string]any{
			"name":     name,
			"type":     "ss",
			"server":   server,
			"port":     port,
			"cipher":   method,
			"password": password,
			"udp":      true,
		}

	case "hysteria":
		if ver := intValue(settings["version"]); ver != 0 && ver != 2 {
			return nil
		}
		server := strings.TrimSpace(ValueToString(settings["address"]))
		port := intValue(settings["port"])
		hySettings := mapValue(streamSettings["hysteriaSettings"])
		auth := firstNonEmpty(ValueToString(hySettings["auth"]), ValueToString(settings["auth"]))
		if server == "" || port == 0 || auth == "" {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "hysteria2",
			"server":   server,
			"port":     port,
			"password": auth,
			"udp":      true,
		}
		finalMask := mapValue(streamSettings["finalmask"])
		for _, item := range sliceValue(finalMask["udp"]) {
			m := mapValue(item)
			mType := strings.ToLower(strings.TrimSpace(ValueToString(m["type"])))
			ms := mapValue(m["settings"])
			switch mType {
			case "salamander":
				if pwd := strings.TrimSpace(ValueToString(ms["password"])); pwd != "" {
					proxy["obfs"] = "salamander"
					proxy["obfs-password"] = pwd
				}
			case "udphop":
				if ports := strings.TrimSpace(ValueToString(ms["remotePorts"])); ports != "" {
					proxy["ports"] = ports
				}
			}
		}
		applyV2RayStreamSettings(proxy, streamSettings)
		delete(proxy, "network")
		return proxy

	case "wireguard":
		secretKey := strings.TrimSpace(ValueToString(settings["secretKey"]))
		peer := firstMapValue(settings["peers"])
		pubKey := strings.TrimSpace(ValueToString(peer["publicKey"]))
		endpoint := strings.TrimSpace(ValueToString(peer["endpoint"]))
		if secretKey == "" || pubKey == "" || endpoint == "" {
			return nil
		}
		host, portStr, err := net.SplitHostPort(endpoint)
		if err != nil {
			return nil
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return nil
		}
		proxy := map[string]any{
			"name":           name,
			"type":           "wireguard",
			"server":         host,
			"port":           port,
			"private-key":    secretKey,
			"public-key":     pubKey,
			"pre-shared-key": strings.TrimSpace(ValueToString(peer["preSharedKey"])),
		}
		if addrs := proxyStrList(settings["address"]); len(addrs) > 0 {
			proxy["address"] = addrs
		}
		if mtu := intValue(settings["mtu"]); mtu > 0 {
			proxy["mtu"] = mtu
		}
		if ka := intValue(peer["keepAlive"]); ka > 0 {
			proxy["keepAlive"] = ka
		}
		if reserved := sliceValue(settings["reserved"]); len(reserved) == 3 {
			proxy["reserved"] = reserved
		}
		return proxy

	case "socks":
		serverInfo := firstMapValue(settings["servers"])
		userInfo := firstMapValue(serverInfo["users"])
		server := firstNonEmpty(ValueToString(serverInfo["address"]), ValueToString(settings["address"]))
		port := intValue(serverInfo["port"])
		if port == 0 {
			port = intValue(settings["port"])
		}
		if server == "" || port == 0 {
			return nil
		}
		return map[string]any{
			"name":     name,
			"type":     "socks5",
			"server":   server,
			"port":     port,
			"username": firstNonEmpty(ValueToString(userInfo["user"]), ValueToString(serverInfo["user"]), ValueToString(settings["user"])),
			"password": firstNonEmpty(ValueToString(userInfo["pass"]), ValueToString(serverInfo["pass"]), ValueToString(settings["pass"])),
			"udp":      true,
		}

	case "http":
		serverInfo := firstMapValue(settings["servers"])
		userInfo := firstMapValue(serverInfo["users"])
		server := firstNonEmpty(ValueToString(serverInfo["address"]), ValueToString(settings["address"]))
		port := intValue(serverInfo["port"])
		if port == 0 {
			port = intValue(settings["port"])
		}
		if server == "" || port == 0 {
			return nil
		}
		proxy := map[string]any{
			"name":     name,
			"type":     "http",
			"server":   server,
			"port":     port,
			"username": firstNonEmpty(ValueToString(userInfo["user"]), ValueToString(serverInfo["user"]), ValueToString(settings["user"])),
			"password": firstNonEmpty(ValueToString(userInfo["pass"]), ValueToString(serverInfo["pass"]), ValueToString(settings["pass"])),
		}
		applyV2RayStreamSettings(proxy, streamSettings)
		return proxy

	default:
		return nil
	}
}

func buildImportedProxyFromSIP008(obj map[string]any) map[string]any {
	server := strings.TrimSpace(ValueToString(obj["server"]))
	port := intValue(obj["server_port"])
	method := strings.TrimSpace(firstNonEmpty(ValueToString(obj["method"]), ValueToString(obj["cipher"])))
	password := strings.TrimSpace(ValueToString(obj["password"]))
	if server == "" || port == 0 || method == "" || password == "" {
		return nil
	}
	return map[string]any{
		"name":     firstNonEmpty(ValueToString(obj["remarks"]), ValueToString(obj["name"])),
		"type":     "ss",
		"server":   server,
		"port":     port,
		"cipher":   method,
		"password": password,
		"udp":      true,
	}
}

func ParseV2RayNNodeLine(line string) (exitpool.Node, bool) {
	raw := strings.TrimSpace(line)
	if !strings.HasPrefix(strings.ToLower(raw), "v2rayn://") {
		return exitpool.Node{}, false
	}

	body := raw[len("v2rayn://"):]
	slash := strings.IndexByte(body, '/')
	if slash <= 0 || slash+1 >= len(body) {
		return exitpool.Node{}, false
	}

	encoded := body[slash+1:]
	encoded = strings.ReplaceAll(strings.ReplaceAll(encoded, "-", "+"), "_", "/")
	if pad := len(encoded) % 4; pad != 0 {
		encoded += strings.Repeat("=", 4-pad)
	}

	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return exitpool.Node{}, false
	}

	var obj map[string]any
	if errUnm := json.Unmarshal(decoded, &obj); errUnm != nil {
		return exitpool.Node{}, false
	}

	normalized, _ := normalizeYAMLValue(obj).(map[string]any)
	if len(normalized) == 0 {
		return exitpool.Node{}, false
	}
	return buildImportedNodeFromMap(normalized)
}
