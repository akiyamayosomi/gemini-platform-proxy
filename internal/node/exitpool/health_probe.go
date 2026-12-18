package exitpool

import "github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"

// NodeProbe 绑定节点在探测发起时的健康状态版本号，用于过滤并发编辑或重复探测后的过期结果。
type NodeProbe struct {
	uri      string
	health   *NodeHealth
	revision uint64
}

func (m *Manager) BeginNodeProbe(uri string) (NodeProbe, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	return m.beginNodeProbeLocked(uri)
}

func (m *Manager) beginNodeProbeLocked(uri string) (NodeProbe, bool) {
	if _, exists := m.nodeNameMap[uri]; !exists || m.googleBlockedUnsafe(uri) || m.expressCooldownUnsafe(uri) {
		return NodeProbe{}, false
	}
	h := m.healthMap[uri]
	if h == nil {
		h = &NodeHealth{}
		m.healthMap[uri] = h
	}
	h.probeRevision++
	return NodeProbe{uri: uri, health: h, revision: h.probeRevision}, true
}

// FinishNodeProbe 提交仍匹配的节点探测结果；manualDisable 为 true 时将失败节点标记为人工禁用。
func (m *Manager) FinishNodeProbe(probe NodeProbe, ok bool, ms float64, errStr string, manualDisable bool) (applied, recovered, disabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	h := m.healthMap[probe.uri]
	if h == nil || h != probe.health || h.probeRevision != probe.revision {
		return false, false, false
	}
	wasAutoDisabled := h.DisabledByHealth
	if !ok && nodestore.IsCanceledFailure(errStr) {
		return false, false, false
	}
	m.recordResultLocked(probe.uri, ok, ms, errStr, true, !manualDisable)
	if !ok && manualDisable && !m.expressQuarantinedUnsafe(probe.uri) {
		m.batchUpdateNodesDisabledLocked([]string{probe.uri}, true)
	}
	h.probeRevision++ // A claim is single-use even when it failed.
	return true, ok && wasAutoDisabled && !h.DisabledByHealth, h.DisabledByHealth || (!ok && manualDisable)
}
