package importer

import (
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

// Service 是导入引擎的实例化门面：无内部状态，供 api ServerDeps 以窄接口注入消费。
type Service struct{}

// NewService 构造导入服务门面。
func NewService() *Service { return &Service{} }

// Parse 委托包级多格式纯解析入口（URI / Clash / V2Ray / JSON 等自动嗅探）。
func (*Service) Parse(text string) []exitpool.Node { return ParseImportedNodes(text) }

func ParseImportedNodes(text string) []exitpool.Node {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}

	normalized := maybeDecodeSubscriptionText(text)
	if imported := ParseJSONImportedNodes(normalized); len(imported) > 0 {
		return imported
	}
	if imported := ParseClashYAMLToNodes(normalized); len(imported) > 0 {
		return imported
	}

	var imported []exitpool.Node
	for _, line := range strings.Split(normalized, "\n") {
		if node, ok := ParseFlexibleImportedNodeLine(line); ok {
			imported = append(imported, node)
		}
	}
	return imported
}

func maybeDecodeSubscriptionText(text string) string {
	b, err := decodeSubBase64(text)
	if err != nil {
		return text
	}

	decoded := strings.TrimSpace(string(b))
	if decoded == "" {
		return text
	}
	if strings.HasPrefix(decoded, "{") || strings.HasPrefix(decoded, "[") ||
		strings.Contains(decoded, "proxies:") || hasImportableNodeLine(decoded) {
		return decoded
	}
	return text
}

func hasImportableNodeLine(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if _, ok := ParseFlexibleImportedNodeLine(line); ok {
			return true
		}
	}
	return false
}

func ParseImportedNodeLine(line string) (exitpool.Node, bool) {
	raw := strings.TrimSpace(line)
	if raw == "" {
		return exitpool.Node{}, false
	}

	pn, err := transport.ParseURI(raw)
	if err != nil || pn == nil {
		return exitpool.Node{}, false
	}
	return importedNode(pn)
}

func importedNode(pn *transport.ParsedNode) (exitpool.Node, bool) {
	nodeType := strings.TrimSpace(pn.Type)
	if nodeType == "" {
		return exitpool.Node{}, false
	}

	nodeName := strings.TrimSpace(pn.Name)
	if nodeName == "" {
		if len(pn.NativeOutbound) > 0 {
			nodeName = pn.Server
		} else {
			nodeName = pn.RawURI[:min(len(pn.RawURI), 40)]
		}
	}
	// 不受支持的节点默认标记为禁用，缓存预热与健康记录由调用方处理。
	disabled := !pn.Supported

	return exitpool.Node{Type: nodeType, Name: nodeName, RawURI: pn.RawURI, Disabled: disabled}, true
}

func ParseFlexibleImportedNodeLine(line string) (exitpool.Node, bool) {
	if node, ok := ParseImportedNodeLine(line); ok {
		return node, true
	}
	return ParseV2RayNNodeLine(line)
}
