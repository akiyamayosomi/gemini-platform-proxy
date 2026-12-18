package entrypool

import (
	"log"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// ---- 前置节点健康度记录与可选筛选 ----

// entryFailCooldownSec 是前置节点测速失败后的冷却秒数。
// 冷却期内 SelectableNodes 会跳过该节点，实现透明降级。
const entryFailCooldownSec = 60

func (m *EntryManager) updateSingleEntryDisabledUnsafe(uri string, disabled bool) {
	// 同行写 disabled_by_health：调用方在修改 entryHealthMap 标记之后才走到这里，
	// 按当前内存态落库，保证"健康禁用可自动恢复 / 人工禁用不自动恢复"重启后仍成立。
	byHealth := false
	if h, ok := m.entryHealthMap[uri]; ok {
		byHealth = h.DisabledByHealth
	}
	_ = nodestore.UpsertDisabled(m.database, "entry_nodes", uri, disabled, byHealth)
}

func (m *EntryManager) saveSingleEntryHealthUnsafe(uri string, h *NodeHealth) {
	if h == nil {
		return
	}
	_ = nodestore.UpsertHealth(m.database, "entry_node_health", nodestore.HealthRow{
		RawURI:              uri,
		SuccessCount:        h.SuccessCount,
		FailCount:           h.FailCount,
		ConsecutiveFailures: h.ConsecutiveFailures,
		LastTestMs:          h.LastTestMs,
		LastTestError:       h.LastTestError,
		LastSuccessAt:       h.LastSuccessAt,
		LastFailAt:          h.LastFailAt,
		CooldownUntil:       h.CooldownUntil,
	})
}

// RecordTest 记录一次前置代理 204 连通性测试结果并落库。
// 失败时进入短暂冷却；连续多次网络类错误（门槛可配置 health_disable_threshold，默认 1）
// 才自动禁用，未达门槛按冷却降级；成功后自动解除健康触发的禁用（人工禁用不受影响）。
func (m *EntryManager) RecordTest(uri string, ok bool, ms float64, errStr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	if !ok && nodestore.IsCanceledFailure(errStr) {
		return
	}
	h, exists := m.entryHealthMap[uri]
	if !exists {
		h = &NodeHealth{} //nolint:exhaustruct
		m.entryHealthMap[uri] = h
	}
	h.LastTestMs = ms
	h.LastTestError = errStr
	if ok {
		h.SuccessCount++
		h.ConsecutiveFailures = 0
		h.NetworkFailureStreak = 0
		h.LastSuccessAt = time.Now().Unix()
		h.CooldownUntil = 0
		// 自动恢复仅限"健康判定触发"的禁用；人工禁用（DisabledByHealth 已被清）不受影响。
		if h.DisabledByHealth {
			h.DisabledByHealth = false
			for i := range m.entryList {
				if m.entryList[i].RawURI == uri {
					m.entryList[i].Disabled = false
					break
				}
			}
			m.updateSingleEntryDisabledUnsafe(uri, false)
			log.Printf("[Health] 前置节点 %s 测速成功，自动解除健康触发的禁用", uri)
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
		h.CooldownUntil = time.Now().Unix() + entryFailCooldownSec

		// 连续网络类失败达到阈值时自动禁用节点（防删锁仅限制删除与批量手动禁用，不影响健康自动禁用）。
		if nodestore.IsNetworkClassFailure(errStr) && h.NetworkFailureStreak >= m.threshold() {
			found, locked, flipped := false, false, false
			for i := range m.entryList {
				if m.entryList[i].RawURI == uri {
					found = true
					if !m.entryList[i].Disabled {
						m.entryList[i].Disabled = true
						flipped = true
					}
					locked = m.entryList[i].Locked
					break
				}
			}
			if found && flipped {
				if locked {
					log.Printf("[Health] 前置节点 %s 已防删锁定，但健康判定失败仍按规则禁用", uri)
				}
				// 仅标记本次"由健康判定触发"的禁用：节点早已被人工禁用时不设标记，
				// 避免后续成功测速把管理员有意禁用的节点自动放开。
				if flipped {
					h.DisabledByHealth = true
				}
				m.updateSingleEntryDisabledUnsafe(uri, true)
				log.Printf("[Health] 前置节点 %s 连续 %d 次网络类失败，禁用（成功测速后自动恢复）", uri, h.NetworkFailureStreak)
			}
		}
	}
	m.saveSingleEntryHealthUnsafe(uri, h)
}

// SelectableNodes 返回可选前置节点：未禁用且不在冷却期。
func (m *EntryManager) SelectableNodes() []Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	now := time.Now().Unix()
	var out []Node
	for _, n := range m.entryList {
		if n.Disabled {
			continue
		}
		if h, exists := m.entryHealthMap[n.RawURI]; exists && h.CooldownUntil > now {
			continue
		}
		if m.identity != nil && !m.identity.Supported(n.RawURI) {
			continue
		}
		out = append(out, n)
	}
	return out
}
