package entrypool

import (
	"log"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// ---- SQLite 持久化与前置节点 CRUD ----
//
// 全部 SQL 操作委托 internal/node/nodestore 通用内核（表名固定 "entry_nodes" /
// "entry_node_health"），本文件仅保留内存态编排与回调编排；数据库句柄经 EntryManager 注入。

func (m *EntryManager) ensureEntryLoaded() {
	if m.entryLoaded {
		// 首装失败后的延迟重试（与出口池 loadRetryInterval 同节奏）：恢复成功即
		// 解除脏标记，并把内存与库重新对齐（补齐 dirty 期间被拒绝的落库）。
		if m.entryDirty && time.Now().After(m.loadRetryAfter) {
			m.loadRetryAfter = time.Now().Add(loadRetryInterval)
			if err := m.loadEntriesFromDBUnsafe(); err != nil {
				log.Printf("[EntryNodes] 前置节点池加载重试仍失败: %v", err)
				return
			}
			m.entryDirty = false
			m.pruneEntryHealthUnsafe()
			m.saveEntryNodesUnsafe()
			log.Printf("[EntryNodes] 前置节点池加载失败已恢复，内存与库重新对齐")
		}
		return
	}
	m.entryLoaded = true

	if m.database == nil {
		return
	}

	if err := m.loadEntriesFromDBUnsafe(); err != nil {
		// 首装失败：置脏而不是装作"已加载的空池"。脏态期间全量覆盖保存被拒绝，
		// 否则后续 MergeNodes 的 DELETE+INSERT 会把库里的存量前置节点整表抹掉。
		m.entryDirty = true
		m.loadRetryAfter = time.Now().Add(loadRetryInterval)
		log.Printf("[EntryNodes] 前置节点池加载失败，已置为脏状态（全量保存暂停直至加载成功）: %v", err)
		return
	}
	m.pruneEntryHealthUnsafe()
}

// loadRetryInterval 是前置节点池加载失败后的重试间隔（与出口池同节奏）。
const loadRetryInterval = 30 * time.Second

// loadEntriesFromDBUnsafe 从库装载前置节点与健康度（调用方须持锁）。
//
// 节点采用合并式装载：以库行为准，dirty 重试时保留 dirty 期间加入内存、库中尚不
// 存在的节点；健康度只补缺不覆盖，dirty 期间内存新产生的状态较库中数据新鲜。
func (m *EntryManager) loadEntriesFromDBUnsafe() error {
	var loaded []Node
	healthFlags := make(map[string]bool)
	if err := nodestore.LoadNodesFull(m.database, "entry_nodes", func(rawURI, typ, name string, disabled, locked, disabledByHealth bool) {
		loaded = append(loaded, Node{RawURI: rawURI, Type: typ, Name: name, Disabled: disabled, Locked: locked}) //nolint:exhaustruct
		// 健康禁用标记只在库行确实处于禁用态时才有意义（历史残留的 enabled+flag 组合忽略）。
		if disabled && disabledByHealth {
			healthFlags[rawURI] = true
		}
	}); err != nil {
		return err
	}
	if m.entryDirty {
		inDB := make(map[string]bool, len(loaded))
		for _, n := range loaded {
			inDB[n.RawURI] = true
		}
		for _, n := range m.entryList {
			if !inDB[n.RawURI] {
				loaded = append(loaded, n)
			}
		}
	}
	m.entryList = loaded

	hs, err := nodestore.LoadHealth(m.database, "entry_node_health")
	if err != nil {
		// 健康表读取失败同样视为加载失败（与出口池口径一致）。
		return err
	}
	for i := range hs {
		h := hs[i]
		if _, exists := m.entryHealthMap[h.RawURI]; exists {
			continue // 只补缺：dirty 期间内存健康状态较新
		}
		m.entryHealthMap[h.RawURI] = &NodeHealth{ //nolint:exhaustruct
			SuccessCount:        h.SuccessCount,
			FailCount:           h.FailCount,
			ConsecutiveFailures: h.ConsecutiveFailures,
			LastTestMs:          h.LastTestMs,
			LastTestError:       h.LastTestError,
			LastSuccessAt:       h.LastSuccessAt,
			LastFailAt:          h.LastFailAt,
			CooldownUntil:       h.CooldownUntil,
			// 库行携带的健康禁用标记回填：Disabled 已持久化，标记不回填的话
			// 重启后"成功测速自动解除禁用"失效。
			DisabledByHealth: healthFlags[h.RawURI],
		}
	}
	for uri := range healthFlags {
		if _, exists := m.entryHealthMap[uri]; !exists {
			m.entryHealthMap[uri] = &NodeHealth{DisabledByHealth: true} //nolint:exhaustruct
		}
	}
	return nil
}

// ReloadFromDB 从 SQLite 全量重载前置节点与健康度；读取失败时保留当前内存态不变。
func (m *EntryManager) ReloadFromDB() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.database == nil {
		m.entryLoaded = true
		return nil
	}
	var loaded []Node
	healthFlags := make(map[string]bool)
	if err := nodestore.LoadNodesFull(m.database, "entry_nodes", func(rawURI, typ, name string, disabled, locked, disabledByHealth bool) {
		loaded = append(loaded, Node{RawURI: rawURI, Type: typ, Name: name, Disabled: disabled, Locked: locked}) //nolint:exhaustruct
		if disabled && disabledByHealth {
			healthFlags[rawURI] = true
		}
	}); err != nil {
		return err
	}
	hs, err := nodestore.LoadHealth(m.database, "entry_node_health")
	if err != nil {
		return err
	}
	nextHealth := make(map[string]*NodeHealth, len(hs)+len(healthFlags))
	for i := range hs {
		h := hs[i]
		nextHealth[h.RawURI] = &NodeHealth{ //nolint:exhaustruct
			SuccessCount:        h.SuccessCount,
			FailCount:           h.FailCount,
			ConsecutiveFailures: h.ConsecutiveFailures,
			LastTestMs:          h.LastTestMs,
			LastTestError:       h.LastTestError,
			LastSuccessAt:       h.LastSuccessAt,
			LastFailAt:          h.LastFailAt,
			CooldownUntil:       h.CooldownUntil,
			DisabledByHealth:    healthFlags[h.RawURI],
		}
	}
	for uri := range healthFlags {
		if _, exists := nextHealth[uri]; !exists {
			nextHealth[uri] = &NodeHealth{DisabledByHealth: true} //nolint:exhaustruct
		}
	}
	m.entryList = loaded
	m.entryHealthMap = nextHealth
	m.entryLoaded = true
	m.entryDirty = false
	m.pruneEntryHealthUnsafe()
	return nil
}

// LoadNodes 返回全量前置节点列表（含禁用）。
// 返回浅拷贝切片，切断与内部全局切片底层的引用共享（对齐 LoadHealth 安全设计）。
func (m *EntryManager) LoadNodes() []Node {
	m.mu.RLock()
	if m.entryLoaded {
		cp := make([]Node, len(m.entryList))
		copy(cp, m.entryList)
		m.mu.RUnlock()
		return cp
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	cp := make([]Node, len(m.entryList))
	copy(cp, m.entryList)
	return cp
}

// LoadHealth 返回前置节点健康度的按值拷贝快照。
func (m *EntryManager) LoadHealth() map[string]NodeHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	cp := make(map[string]NodeHealth, len(m.entryHealthMap))
	for k, v := range m.entryHealthMap {
		cp[k] = *v
	}
	return cp
}

func (m *EntryManager) saveEntryNodesUnsafe() {
	if m.entryDirty {
		// 加载失败意味着内存列表不完整（可能为空）：此时全量 DELETE+INSERT 会把
		// 库里的存量前置节点整表抹掉。拒绝覆盖写，直至加载恢复（延迟重试）。
		log.Printf("[EntryNodes] 前置节点池处于加载失败态，拒绝全量保存以避免抹掉存量节点")
		return
	}
	rows := make([]nodestore.NodeRow, 0, len(m.entryList))
	for _, n := range m.entryList {
		// entryHealthMap 可能没有该节点的条目，必须 nil 安全。
		byHealth := false
		if h, ok := m.entryHealthMap[n.RawURI]; ok {
			byHealth = h.DisabledByHealth
		}
		rows = append(rows, nodestore.NodeRow{
			RawURI:           n.RawURI,
			Type:             n.Type,
			Name:             n.Name,
			Disabled:         n.Disabled,
			Locked:           n.Locked,
			DisabledByHealth: byHealth,
		})
	}
	if err := nodestore.SaveNodes(m.database, "entry_nodes", rows); err != nil {
		log.Printf("[EntryNodes] 保存节点失败: %v", err)
	}
}

func (m *EntryManager) pruneEntryHealthUnsafe() {
	nodeKeys := make(map[string]bool, len(m.entryList))
	for _, n := range m.entryList {
		nodeKeys[n.RawURI] = true
	}
	nodestore.PruneHealthKeys(m.entryHealthMap, nodeKeys)
}

// MergeNodes 追加导入新前置节点（按 raw_uri 去重）。
func (m *EntryManager) MergeNodes(newNodes []Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	existing := make(map[string]bool, len(m.entryList))
	for _, n := range m.entryList {
		existing[n.RawURI] = true
	}
	var addedRows []nodestore.NodeRow
	for _, n := range newNodes {
		if !existing[n.RawURI] {
			m.entryList = append(m.entryList, n)
			existing[n.RawURI] = true
			byHealth := false
			if h, ok := m.entryHealthMap[n.RawURI]; ok {
				byHealth = h.DisabledByHealth
			}
			addedRows = append(addedRows, nodestore.NodeRow{
				RawURI:           n.RawURI,
				Type:             n.Type,
				Name:             n.Name,
				Disabled:         n.Disabled,
				Locked:           n.Locked,
				DisabledByHealth: byHealth,
			})
		}
	}
	m.pruneEntryHealthUnsafe()
	if len(addedRows) == 0 {
		return
	}
	if m.entryDirty {
		log.Printf("[EntryNodes] 前置节点池处于加载失败态，暂停增量落库直至加载恢复")
		return
	}
	if err := nodestore.AppendNodes(m.database, "entry_nodes", addedRows); err != nil {
		log.Printf("[EntryNodes] 追加保存前置节点失败: %v", err)
	}
}

// DedupNodes 按连接身份去重并返回移除数量：同组内优先保留未禁用且最近成功的节点，锁定节点始终保留。
func (m *EntryManager) DedupNodes() int {
	m.mu.Lock()
	m.ensureEntryLoaded()
	type groupInfo struct {
		repIdx int
	}
	groups := make(map[string]*groupInfo)
	lockedKept := make(map[int]bool)
	for i := range m.entryList {
		n := m.entryList[i]
		key := n.RawURI
		if m.identity != nil {
			if k, ok := m.identity.Identity(n.RawURI); ok {
				key = k
			}
		}
		// 防删锁：locked 节点永不作为重复项被移除；同时占据其身份组，
		// 组内后续未锁定节点仍视为重复移除（保持"locked 先到则后来者删"）。
		if n.Locked {
			lockedKept[i] = true
			if _, ok := groups[key]; !ok {
				groups[key] = &groupInfo{repIdx: i}
			}
			continue
		}
		if g, ok := groups[key]; ok {
			if m.dedupBetter(n, m.entryList[g.repIdx]) {
				g.repIdx = i
			}
		} else {
			groups[key] = &groupInfo{repIdx: i}
		}
	}
	keepIdx := make(map[int]bool)
	var removedURIs []string
	for _, g := range groups {
		keepIdx[g.repIdx] = true
	}
	for i := range m.entryList {
		if lockedKept[i] || keepIdx[i] {
			keepIdx[i] = true
			continue
		}
		removedURIs = append(removedURIs, m.entryList[i].RawURI)
	}
	kept := make([]Node, 0, len(m.entryList))
	for i := range m.entryList {
		if keepIdx[i] {
			kept = append(kept, m.entryList[i])
		}
	}
	removed := len(removedURIs)
	if removed == 0 {
		m.mu.Unlock()
		return 0
	}
	// 定向删除先行：事务成功后才应用内存状态，失败则内存保持原状。
	if m.database != nil && !m.entryDirty {
		if err := nodestore.DeleteNodesBatch(m.database, "entry_nodes", "entry_node_health", removedURIs); err != nil {
			log.Printf("[EntryNodes] DedupNodes 删除失败: %v", err)
			m.mu.Unlock()
			return 0
		}
	}
	for _, u := range removedURIs {
		delete(m.entryHealthMap, u)
	}
	m.entryList = kept
	hooks := m.hooks
	m.mu.Unlock()

	if hooks.InvalidateParsed != nil {
		for _, u := range removedURIs {
			hooks.InvalidateParsed(u)
		}
	}
	return removed
}

// dedupBetter 判定 candidate 是否比 incumbent 更值得作为同身份组的保留代表：
// 优先未禁用，其次最近成功更近。全部持平返回 false（保持原顺序）。
// 调用方须持 m.mu。
func (m *EntryManager) dedupBetter(candidate, incumbent Node) bool {
	if candidate.Disabled != incumbent.Disabled {
		return incumbent.Disabled
	}
	ch := m.entryHealthMap[candidate.RawURI]
	ih := m.entryHealthMap[incumbent.RawURI]
	cSucc, iSucc := int64(0), int64(0)
	if ch != nil {
		cSucc = ch.LastSuccessAt
	}
	if ih != nil {
		iSucc = ih.LastSuccessAt
	}
	return cSucc > iSucc
}

// DeleteDisabled 清空已禁用的前置节点，返回删除数量。
func (m *EntryManager) DeleteDisabled() int {
	m.mu.Lock()
	m.ensureEntryLoaded()
	var removedURIs []string
	if m.database == nil {
		var kept []Node
		for _, n := range m.entryList {
			if !n.Disabled || n.Locked {
				kept = append(kept, n)
			} else {
				removedURIs = append(removedURIs, n.RawURI)
				delete(m.entryHealthMap, n.RawURI)
			}
		}
		m.entryList = kept
	} else {
		removed, uris, err := nodestore.DeleteDisabledNodes(m.database, "entry_nodes", "entry_node_health")
		if err != nil {
			log.Printf("[EntryNodes] DeleteDisabled 删除失败: %v", err)
			m.mu.Unlock()
			return 0
		}
		if removed > 0 {
			targets := make(map[string]bool, len(uris))
			for _, u := range uris {
				targets[u] = true
				delete(m.entryHealthMap, u)
			}
			kept := make([]Node, 0, len(m.entryList))
			for _, n := range m.entryList {
				if !targets[n.RawURI] {
					kept = append(kept, n)
				}
			}
			m.entryList = kept
		}
		removedURIs = uris
	}
	hooks := m.hooks
	m.mu.Unlock()

	if hooks.InvalidateParsed != nil {
		for _, u := range removedURIs {
			hooks.InvalidateParsed(u)
		}
	}
	return len(removedURIs)
}

// BatchUpdateNodesDisabled 批量启用/禁用前置节点。
func (m *EntryManager) BatchUpdateNodesDisabled(uris []string, disabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	// 防删保护：禁用操作跳过 locked 节点（启用不受限）。
	targets := make(map[string]bool)
	for _, u := range uris {
		targets[u] = true
	}
	if disabled {
		for _, n := range m.entryList {
			if n.Locked {
				delete(targets, n.RawURI)
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	effURIs := make([]string, 0, len(targets))
	for u := range targets {
		effURIs = append(effURIs, u)
	}
	// 无数据库：直接按现状更新已加载的内存节点。
	if m.database == nil {
		m.applyEntryToggleUnsafe(targets, disabled)
		return
	}
	// 有数据库：事务提交成功后才应用内存状态（含冷却清零与持久化），
	// 失败则内存保持原状，避免伪成功状态。
	// disabledByHealth=false：本入口是人工禁用语义，落库时同步清除健康禁用标记。
	if err := nodestore.UpdateDisabledBatch(m.database, "entry_nodes", effURIs, disabled, false); err != nil {
		log.Printf("[EntryNodes] BatchUpdateEntryNodesDisabled 更新失败: %v", err)
		return
	}
	m.applyEntryToggleUnsafe(targets, disabled)
}

// BatchUpdateNodesLocked 批量设置/解除前置节点防删锁（locked）。
func (m *EntryManager) BatchUpdateNodesLocked(uris []string, locked bool) {
	if len(uris) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureEntryLoaded()
	targets := make(map[string]bool, len(uris))
	for _, u := range uris {
		targets[u] = true
	}
	if m.database == nil {
		for i, n := range m.entryList {
			if targets[n.RawURI] {
				m.entryList[i].Locked = locked
			}
		}
		return
	}
	if err := nodestore.UpdateLockedBatch(m.database, "entry_nodes", uris, locked); err != nil {
		log.Printf("[EntryNodes] BatchUpdateNodesLocked 更新失败: %v", err)
		return
	}
	for i, n := range m.entryList {
		if targets[n.RawURI] {
			m.entryList[i].Locked = locked
		}
	}
}

// applyEntryToggleUnsafe 在 DB 提交成功后应用内存状态：切换 disabled 标志，
// 启用时清零冷却并持久化健康度（DB 失败路径不得调用，保证内存与 DB 一致）。
func (m *EntryManager) applyEntryToggleUnsafe(targets map[string]bool, disabled bool) {
	var updatedHealth []nodestore.HealthRow
	for i, n := range m.entryList {
		if !targets[n.RawURI] {
			continue
		}
		m.entryList[i].Disabled = disabled
		if h := m.entryHealthMap[n.RawURI]; h != nil {
			h.DisabledByHealth = false
			if !disabled {
				h.CooldownUntil = 0
				h.ConsecutiveFailures = 0
				h.NetworkFailureStreak = 0
				h.LastTestError = ""
				updatedHealth = append(updatedHealth, nodestore.HealthRow{
					RawURI:              n.RawURI,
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
		}
	}
	if len(updatedHealth) > 0 {
		if err := nodestore.UpsertHealthBatch(m.database, "entry_node_health", "entry_nodes", updatedHealth); err != nil {
			log.Printf("[EntryNodes] 批量保存健康度失败: %v", err)
		}
	}
}

// BatchDeleteNodes 批量删除前置节点。
func (m *EntryManager) BatchDeleteNodes(uris []string) {
	m.mu.Lock()
	m.ensureEntryLoaded()
	// 防删保护：locked 节点永不参与删除。
	locked := make(map[string]bool, len(m.entryList))
	for _, n := range m.entryList {
		if n.Locked {
			locked[n.RawURI] = true
		}
	}
	targets := make(map[string]bool)
	effURIs := make([]string, 0, len(uris))
	for _, u := range uris {
		if locked[u] || targets[u] {
			continue
		}
		targets[u] = true
		effURIs = append(effURIs, u)
	}
	if len(effURIs) == 0 {
		m.mu.Unlock()
		return
	}
	if m.database != nil {
		if err := nodestore.DeleteNodesBatch(m.database, "entry_nodes", "entry_node_health", effURIs); err != nil {
			log.Printf("[EntryNodes] BatchDeleteNodes 删除失败: %v", err)
			m.mu.Unlock()
			return
		}
	}
	for _, u := range effURIs {
		delete(m.entryHealthMap, u)
	}
	var kept []Node
	for _, n := range m.entryList {
		if !targets[n.RawURI] {
			kept = append(kept, n)
		}
	}
	m.entryList = kept
	hooks := m.hooks
	m.mu.Unlock() // 先解锁再通知外部清理，避免卡死死锁

	if hooks.InvalidateParsed != nil {
		for _, u := range effURIs {
			hooks.InvalidateParsed(u)
		}
	}
}
