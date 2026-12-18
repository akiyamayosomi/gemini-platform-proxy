package exitpool

import (
	"errors"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// MergeSubscriptionNodes 增量追加订阅中的新节点（按原始 URI 与连接身份去重），保留已有节点与健康记录。
func (m *Manager) MergeSubscriptionNodes(incoming []Node) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	if m.loadDirty {
		return 0, errors.New("节点池尚未成功加载，暂不导入订阅")
	}
	identity := func(uri string) string {
		if m.identity != nil {
			if key, ok := m.identity.Identity(uri); ok {
				return key
			}
		}
		return "uri:" + uri
	}
	knownConnections := m.subscriptionIdentities
	if knownConnections == nil {
		knownConnections = make(map[string]bool, len(m.nodeList)+len(incoming))
		for _, n := range m.nodeList {
			knownConnections[identity(n.RawURI)] = true
		}
	}
	known := make(map[string]bool, len(m.nodeList)+len(incoming))
	for _, n := range m.nodeList {
		known[n.RawURI] = true
	}
	incomingIdentities := make(map[string]bool, len(incoming))
	added := make([]Node, 0, len(incoming))
	rows := make([]nodestore.NodeRow, 0, len(incoming))
	for _, n := range incoming {
		key := identity(n.RawURI)
		if known[n.RawURI] || ((knownConnections[key] || incomingIdentities[key]) && !n.Locked) {
			continue
		}
		known[n.RawURI] = true
		incomingIdentities[key] = true
		if m.googleBlockedUnsafe(n.RawURI) {
			n.Disabled = true
		}

		added = append(added, n)
		rows = append(rows, nodestore.NodeRow{RawURI: n.RawURI, Type: n.Type, Name: n.Name, Disabled: n.Disabled, Locked: n.Locked})
	}
	if len(added) == 0 {
		m.subscriptionIdentities = knownConnections
		return 0, nil
	}
	if err := nodestore.AppendNodes(m.database, "nodes", rows); err != nil {
		return 0, err
	}
	m.nodeList = append(m.nodeList, added...)
	m.rebuildNodeNameMapUnsafe()
	for _, n := range added {
		knownConnections[identity(n.RawURI)] = true
	}
	m.subscriptionIdentities = knownConnections
	return len(added), nil
}
