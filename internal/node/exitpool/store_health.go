package exitpool

import (
	"cmp"
	"log"
	"math"
	"slices"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

type healthEvent struct {
	owner *NodeHealth
	rh    nodestore.HealthRow
}

func (m *Manager) StartHealthWorker() {
	if !m.workerStarted.CompareAndSwap(false, true) {
		return
	}
	m.healthWG.Add(1)
	go func() {
		defer m.healthWG.Done()
		delay := 100 * time.Millisecond
		for {
			select {
			case <-m.healthStop:
				m.flushHealthDirty(true)
				return
			case <-m.healthWake:
			}
			timer := time.NewTimer(delay)
			select {
			case <-m.healthStop:
				if !timer.Stop() {
					<-timer.C
				}
				m.flushHealthDirty(true)
				return
			case <-timer.C:
			}
			if m.flushHealthDirty(false) {
				delay = 100 * time.Millisecond
			} else {
				delay = time.Second
			}
		}
	}()
}

func (m *Manager) flushHealthDirty(stopping bool) bool {
	for {
		m.mu.Lock()
		batch := make([]nodestore.HealthRow, 0, 64)
		for uri, ev := range m.healthDirty {
			_, exists := m.nodeNameMap[uri]
			if !exists || m.healthMap[uri] != ev.owner {
				delete(m.healthDirty, uri)
				continue
			}
			row := ev.rh
			row.RawURI = uri
			batch = append(batch, row)
			if len(batch) == cap(batch) {
				break
			}
		}
		if len(batch) == 0 {
			m.mu.Unlock()
			return true
		}
		err := nodestore.UpsertHealthBatch(m.database, "node_health", "nodes", batch)
		if err == nil {
			m.healthWriteBatches++
			for _, row := range batch {
				delete(m.healthDirty, row.RawURI)
			}
		}
		m.mu.Unlock()
		if err != nil {
			log.Printf("[Health] 合并保存失败，保留最新状态待重试 (关闭中=%t): %v", stopping, err)
			if !stopping {
				select {
				case m.healthWake <- struct{}{}:
				default:
				}
			}
			return false
		}
	}
}

func (m *Manager) StopHealthWorker() {
	m.workerStopOnce.Do(func() { close(m.healthStop) })
	m.healthWG.Wait()
}

func (m *Manager) pushHealthEvent(uri string, h *NodeHealth) {
	if h == nil || m.database == nil {
		return
	}
	m.healthDirty[uri] = healthEvent{owner: h, rh: healthRowOf(h)}
	select {
	case m.healthWake <- struct{}{}:
	default:
	}
}

func healthRowOf(h *NodeHealth) nodestore.HealthRow {
	return nodestore.HealthRow{
		SuccessCount:        h.SuccessCount,
		FailCount:           h.FailCount,
		ConsecutiveFailures: h.ConsecutiveFailures,
		LastTestMs:          h.LastTestMs,
		LastTestError:       h.LastTestError,
		LastSuccessAt:       h.LastSuccessAt,
		LastFailAt:          h.LastFailAt,
		CooldownUntil:       h.CooldownUntil,
	}
}

func (m *Manager) updateSingleNodeDisabledUnsafe(uri string, disabled bool) {
	byHealth := false
	if h, ok := m.healthMap[uri]; ok {
		byHealth = h.DisabledByHealth
	}
	_ = nodestore.UpsertDisabled(m.database, "nodes", uri, disabled, byHealth)
}

func (m *Manager) EnableNode(uri string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	i, exists := m.nodePositionUnsafe(uri)
	if !exists || m.googleBlockedUnsafe(uri) || m.expressQuarantinedUnsafe(uri) {
		return false
	}
	if err := nodestore.UpsertDisabled(m.database, "nodes", uri, false, false); err != nil {
		log.Printf("[Nodes] EnableNode 更新失败: %v", err)
		return false
	}
	m.nodeList[i].Disabled = false
	if h := m.healthMap[uri]; h != nil {
		h.probeRevision++
		h.DisabledByHealth = false
		h.ConsecutiveFailures = 0
		h.NetworkFailureStreak = 0
		h.LastTestError = ""
		h.CooldownUntil = 0
		m.pushHealthEvent(uri, h)
	}
	return true
}

func (m *Manager) RecordTest(uri string, ok bool, ms float64, errStr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	m.recordResultLocked(uri, ok, ms, errStr, true, true)
}

func (m *Manager) recordResultLocked(uri string, ok bool, ms float64, errStr string, probe, automaticDisable bool) {
	if !ok && nodestore.IsCanceledFailure(errStr) {
		return
	}
	h, exists := m.healthMap[uri]
	if !exists {
		h = &NodeHealth{}
		m.healthMap[uri] = h
	}
	h.LastTestMs = ms
	h.LastTestError = errStr
	if ok {
		h.SuccessCount++
		h.ConsecutiveFailures = 0
		h.NetworkFailureStreak = 0
		h.LastSuccessAt = time.Now().Unix()
		h.CooldownUntil = 0
		if probe && !m.googleBlockedUnsafe(uri) && m.clearExpressQuarantineUnsafe(uri) && h.DisabledByHealth {
			h.probeRevision++
			h.DisabledByHealth = false
			if i, exists := m.nodePositionUnsafe(uri); exists {
				m.nodeList[i].Disabled = false
			}
			m.updateSingleNodeDisabledUnsafe(uri, false)
		}
	} else {
		h.FailCount++
		h.ConsecutiveFailures++
		if nodestore.IsNetworkClassFailure(errStr) {
			h.NetworkFailureStreak++
		} else {
			h.NetworkFailureStreak = 0
		}
		h.LastFailAt = time.Now().Unix()

		if automaticDisable && nodestore.IsNetworkClassFailure(errStr) && h.NetworkFailureStreak >= m.threshold() {
			if m.disableByHealthLocked([]string{uri}) {
				log.Printf("[Health] 节点 %s 连续 %d 次网络类失败，健康禁用", m.nodeNameMap[uri], h.NetworkFailureStreak)
			}
		}
	}
	m.pushHealthEvent(uri, h)
}

func (m *Manager) disableByHealthLocked(uris []string) bool {
	changed := false
	for _, uri := range uris {
		i, exists := m.nodePositionUnsafe(uri)
		if !exists || m.nodeList[i].Disabled {
			continue
		}
		m.nodeList[i].Disabled = true
		h := m.healthMap[uri]
		if h == nil {
			h = &NodeHealth{}
			m.healthMap[uri] = h
		}
		h.probeRevision++
		h.DisabledByHealth = true
		m.updateSingleNodeDisabledUnsafe(uri, true)
		changed = true
	}
	return changed
}

func (m *Manager) DisableByHealth(uris []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	m.disableByHealthLocked(uris)
}

func (m *Manager) HealthAutoDisabledURIs() map[string]bool {
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		out := make(map[string]bool)
		for _, n := range m.nodeList {
			if h := m.healthMap[n.RawURI]; n.Disabled && h != nil && h.DisabledByHealth {
				out[n.RawURI] = true
			}
		}
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	out := make(map[string]bool)
	for _, n := range m.nodeList {
		if h := m.healthMap[n.RawURI]; n.Disabled && h != nil && h.DisabledByHealth {
			out[n.RawURI] = true
		}
	}
	return out
}

func latencyScore(h *NodeHealth) float64 {
	if h == nil {
		return math.MaxFloat64
	}
	if h.ConsecutiveFailures > 0 {
		return 1e6 + float64(h.ConsecutiveFailures)*1000
	}
	if h.LastTestMs > 0 {
		return h.LastTestMs
	}
	return math.MaxFloat64
}

func (m *Manager) sortNodesByLatency(desc bool) {
	m.mu.Lock()
	m.ensureLoaded()
	slices.SortFunc(m.nodeList, func(n1, n2 Node) int {
		if n1.Disabled != n2.Disabled {
			if !n1.Disabled {
				return -1
			}
			return 1
		}
		val1 := latencyScore(m.healthMap[n1.RawURI])
		val2 := latencyScore(m.healthMap[n2.RawURI])
		if val1 == val2 {
			return cmp.Compare(n1.Name, n2.Name)
		}
		if desc {
			return cmp.Compare(val2, val1)
		}
		return cmp.Compare(val1, val2)
	})
	m.saveNodesUnsafe()
	m.mu.Unlock()
}

func (m *Manager) SortNodesByLatency() {
	m.sortNodesByLatency(false)
}

func (m *Manager) SortNodesByLatencyDesc() {
	m.sortNodesByLatency(true)
}

func (m *Manager) HasEnabledNode(uri string) bool {
	m.mu.RLock()
	if m.loaded && !m.loadDirty && m.nodePositions != nil {
		i, exists := m.nodePositions[uri]
		enabled := exists && !m.nodeList[i].Disabled
		m.mu.RUnlock()
		return enabled
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	i, exists := m.nodePositionUnsafe(uri)
	return exists && !m.nodeList[i].Disabled
}

func (m *Manager) IsDisabled(uri string) bool {
	m.mu.RLock()
	if m.loaded && !m.loadDirty && m.nodePositions != nil {
		i, exists := m.nodePositions[uri]
		dis := exists && m.nodeList[i].Disabled
		m.mu.RUnlock()
		return dis
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	i, exists := m.nodePositionUnsafe(uri)
	return exists && m.nodeList[i].Disabled
}
