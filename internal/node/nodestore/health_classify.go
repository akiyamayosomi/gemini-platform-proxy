package nodestore

import "strings"

// DefaultHealthDisableThreshold 是未注入阈值函数时连续网络类失败触发自动禁用的默认次数。
const DefaultHealthDisableThreshold = 1

// IsNetworkClassFailure 判定错误文本是否属于网络连通性类失败（可据以摘出轮换）。
//
// 有意收窄匹配面：
//   - 不匹配裸 "connection"：会命中一切错误文本里恰好含该词的业务/协议错误；
//   - 不匹配 "deadline exceeded"：慢节点高频出现，应走亚健康降权而非禁用；
//   - 其余为强连通性信号（拨号失败 / 拒连 / 连接重置 / DNS 解析失败 / 网络不可达 / TLS 握手失败）。
func IsNetworkClassFailure(errStr string) bool {
	s := strings.ToLower(errStr)
	if IsCanceledFailure(s) {
		return false
	}
	for _, token := range []string{
		"dial tcp",
		"dial udp",
		"dial unix",
		"connection refused",
		"i/o timeout",
		"connection reset",
		"no such host",
		"network is unreachable",
		"no route to host",
		"host unreachable",
		"general socks server failure",
		"authentication required",
		"proxy authentication required",
		"username/password authentication failed",
		"no recent network activity",
		"tls handshake",
		"tls: handshake failure",
		"tls: bad record mac",
		"failed to process outbound traffic",
		"failed to find an available destination",
	} {
		if strings.Contains(s, token) {
			return true
		}
	}
	return false
}

// IsCanceledFailure 判断错误是否为上下文取消，此类事件不计入节点失败。
func IsCanceledFailure(errStr string) bool {
	s := strings.ToLower(errStr)
	return strings.Contains(s, "context canceled") || strings.Contains(s, "context cancelled")
}
