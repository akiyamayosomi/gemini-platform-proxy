package exitpool

import "github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"

type NodeProbeResult struct {
	Probe           NodeProbe
	OK              bool
	ElapsedMS       float64
	DownloadMBps    float64
	EnableOnSuccess bool
	Error           string
}

type NodeProbeOutcome struct {
	Applied   bool
	Recovered bool
	Disabled  bool
}

// FinishBatchNodeProbes 校验探测版本号并在单事务内批量更新节点禁用状态，健康计数经合并写队列异步落库。
func (m *Manager) FinishBatchNodeProbes(results []NodeProbeResult) ([]NodeProbeOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	out := make([]NodeProbeOutcome, len(results))
	valid := make([]bool, len(results))
	seen := make(map[string]bool, len(results))
	states := make([]nodestore.ProbeNodeState, 0, len(results))
	for i, result := range results {
		probe := result.Probe
		h := m.healthMap[probe.uri]
		pos, exists := m.nodePositionUnsafe(probe.uri)
		if !exists || seen[probe.uri] || h == nil || h != probe.health || h.probeRevision != probe.revision || (!result.OK && nodestore.IsCanceledFailure(result.Error)) {
			continue
		}
		seen[probe.uri], valid[i] = true, true
		if m.googleBlockedUnsafe(probe.uri) {
			valid[i] = false
			continue
		}
		if m.expressQuarantinedUnsafe(probe.uri) {
			continue // Recovery uses the shared health path below.
		}
		if (result.OK && (h.DisabledByHealth || result.EnableOnSuccess && m.nodeList[pos].Disabled)) || (!result.OK && !m.nodeList[pos].Locked) {
			states = append(states, nodestore.ProbeNodeState{URI: probe.uri, Disabled: !result.OK})
		}
	}
	if err := nodestore.UpdateProbeNodeStates(m.database, states); err != nil {
		return out, err
	}
	for i, result := range results {
		if !valid[i] {
			continue
		}
		probe := result.Probe
		h := m.healthMap[probe.uri]
		pos, _ := m.nodePositionUnsafe(probe.uri)
		wasAutoDisabled := h.DisabledByHealth
		if m.expressQuarantinedUnsafe(probe.uri) {
			// Keep the health-disable marker on failed probes.
		} else if result.OK && (wasAutoDisabled || result.EnableOnSuccess) {
			// Already committed above; prevent recordResultLocked from writing
			// the same recovery again as a separate transaction.
			h.DisabledByHealth = false
			m.nodeList[pos].Disabled = false
		} else if !result.OK && !m.nodeList[pos].Locked {
			h.DisabledByHealth = false
			m.nodeList[pos].Disabled = true
		}
		m.recordResultLocked(probe.uri, result.OK, result.ElapsedMS, result.Error, true, false)
		h.probeRevision++
		out[i] = NodeProbeOutcome{Applied: true, Recovered: result.OK && wasAutoDisabled && !m.nodeList[pos].Disabled, Disabled: m.nodeList[pos].Disabled}
	}
	return out, nil
}
