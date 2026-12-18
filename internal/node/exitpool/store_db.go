package exitpool

import (
	"errors"
	"log"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// ---- SQLite 持久化与节点 CRUD ----
//
// 全部 SQL 操作委托 internal/node/nodestore 通用内核（表名固定 "nodes" / "node_health"），
// 本文件仅保留内存态编排与回调编排；数据库句柄经 Manager 注入。

func (m *Manager) ensureLoaded() {
	if m.loaded {
		// 首装失败后的延迟重试（见 loadRetryInterval）：恢复成功即解除脏标记，
		// 并把内存与库重新对齐（补齐 dirty 期间被拒绝的落库）。
		if m.loadDirty && time.Now().After(m.loadRetryAfter) {
			m.loadRetryAfter = time.Now().Add(loadRetryInterval)
			if err := m.loadFromDBUnsafe(); err != nil {
				log.Printf("[Nodes] 节点池加载重试仍失败: %v", err)
				return
			}
			m.loadDirty = false
			m.rebuildNodeNameMapUnsafe()
			m.pruneHealthUnsafe()
			m.saveNodesUnsafe()
			log.Printf("[Nodes] 节点池加载失败已恢复，内存与库重新对齐")
		}
		return
	}
	m.loaded = true

	if m.database == nil {
		return
	}

	if err := m.loadFromDBUnsafe(); err != nil {
		// 首装失败：置脏而不是装作"已加载的空池"。脏态期间全量覆盖保存被拒绝，
		// 否则后续 MergeNodes 的 DELETE+INSERT 会把库里的存量节点整表抹掉。
		m.loadDirty = true
		m.loadRetryAfter = time.Now().Add(loadRetryInterval)
		log.Printf("[Nodes] 节点池加载失败，已置为脏状态（全量保存暂停直至加载成功）: %v", err)
		return
	}
	m.rebuildNodeNameMapUnsafe()
	m.pruneHealthUnsafe()
}

// loadRetryInterval 是节点池加载失败后的重试间隔：DB 一次性故障（如启动时 busy）
// 在此之后自愈；DB 持续故障时把重试风暴压到该节奏。
const loadRetryInterval = 30 * time.Second

// loadFromDBUnsafe 从库装载节点与健康度（调用方须持锁）。
//
// 节点采用合并式装载：以库行为准，dirty 重试时保留 dirty 期间加入内存、库中尚不
// 存在的节点（它们当时被拒绝落库，不能因恢复加载而被挤掉）；健康度只补缺不覆盖，
// dirty 期间内存新产生的状态较库中数据新鲜。
func (m *Manager) loadFromDBUnsafe() error {
	if err := m.loadGoogleBlockedUnsafe(); err != nil {
		return err
	}
	var loaded []Node
	healthFlags := make(map[string]bool)
	if err := nodestore.LoadNodesFull(m.database, "nodes", func(rawURI, typ, name string, disabled, locked, disabledByHealth bool) {
		loaded = append(loaded, Node{RawURI: rawURI, Type: typ, Name: name, Disabled: disabled, Locked: locked}) //nolint:exhaustruct
		// 健康禁用标记只在库行确实处于禁用态时才有意义（历史残留的 enabled+flag 组合忽略）。
		if disabled && disabledByHealth {
			healthFlags[rawURI] = true
		}
	}); err != nil {
		return err
	}
	if m.loadDirty {
		inDB := make(map[string]bool, len(loaded))
		for _, n := range loaded {
			inDB[n.RawURI] = true
		}
		for _, n := range m.nodeList {
			if !inDB[n.RawURI] {
				loaded = append(loaded, n)
			}
		}
	}
	m.nodeList = loaded

	hs, err := nodestore.LoadHealth(m.database, "node_health")
	if err != nil {
		// 健康表读取失败同样视为加载失败：DB 能读节点却写不进健康行的状态不可信，
		// 后续保存仍应被脏标记拦截。
		return err
	}
	for i := range hs {
		h := hs[i]
		if _, exists := m.healthMap[h.RawURI]; exists {
			continue // 只补缺：dirty 期间内存健康状态较新
		}
		m.healthMap[h.RawURI] = &NodeHealth{ //nolint:exhaustruct
			SuccessCount:        h.SuccessCount,
			FailCount:           h.FailCount,
			ConsecutiveFailures: h.ConsecutiveFailures,
			LastTestMs:          h.LastTestMs,
			LastTestError:       h.LastTestError,
			LastSuccessAt:       h.LastSuccessAt,
			LastFailAt:          h.LastFailAt,
			CooldownUntil:       h.CooldownUntil,
			// 库行携带的健康禁用标记回填：Disabled 本身已持久化，标记不回填的话
			// 重启后"成功测速自动解除禁用"（RecordTest 的 DisabledByHealth 分支）失效。
			DisabledByHealth: healthFlags[h.RawURI],
		}
	}
	// 为尚无 node_health 记录但带有健康禁用标记的节点建立内存条目，确保成功测速后可自动恢复。
	for uri := range healthFlags {
		if _, exists := m.healthMap[uri]; !exists {
			m.healthMap[uri] = &NodeHealth{DisabledByHealth: true} //nolint:exhaustruct
		}
	}
	return nil
}

// EnsureLoaded 强制完成节点池装载（幂等），供启动预热与测试使用。
func (m *Manager) EnsureLoaded() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
}

// ReloadFromDB 从 SQLite 全量重载出口节点、健康度、Google 黑名单与 Express 暂时隔离表。
// 若数据库读取失败则保留当前内存态不变，保证并发安全与原子替换。
func (m *Manager) ReloadFromDB() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.database == nil {
		m.loaded = true
		return nil
	}
	nextBlocked, nextQuarantined, err := m.readGoogleAndQuarantineFromDB(make(map[string]bool), make(map[string]int64))
	if err != nil {
		return err
	}
	var loaded []Node
	healthFlags := make(map[string]bool)
	if err := nodestore.LoadNodesFull(m.database, "nodes", func(rawURI, typ, name string, disabled, locked, disabledByHealth bool) {
		loaded = append(loaded, Node{RawURI: rawURI, Type: typ, Name: name, Disabled: disabled, Locked: locked}) //nolint:exhaustruct
		if disabled && disabledByHealth {
			healthFlags[rawURI] = true
		}
	}); err != nil {
		return err
	}
	hs, err := nodestore.LoadHealth(m.database, "node_health")
	if err != nil {
		return err
	}
	nextHealth := make(map[string]*NodeHealth, len(hs)+len(healthFlags))
	for i := range hs {
		h := hs[i]
		entry := &NodeHealth{ //nolint:exhaustruct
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
		if prev := m.healthMap[h.RawURI]; prev != nil {
			entry.ProbeTotal = prev.ProbeTotal
			entry.ProbeFailures = prev.ProbeFailures
			entry.ProbeConsecutive = prev.ProbeConsecutive
			entry.probeRevision = prev.probeRevision + 1
		}
		nextHealth[h.RawURI] = entry
	}
	for uri := range healthFlags {
		if _, exists := nextHealth[uri]; !exists {
			entry := &NodeHealth{DisabledByHealth: true} //nolint:exhaustruct
			if prev := m.healthMap[uri]; prev != nil {
				entry.probeRevision = prev.probeRevision + 1
			}
			nextHealth[uri] = entry
		}
	}

	m.googleBlocked = nextBlocked
	m.expressQuarantined = nextQuarantined
	m.expressTLSFailures = make(map[string]int)
	m.nodeList = loaded
	m.healthMap = nextHealth
	m.healthDirty = make(map[string]healthEvent)
	m.loaded = true
	m.loadDirty = false
	m.rebuildNodeNameMapUnsafe()
	m.pruneHealthUnsafe()
	return nil
}

// Count 返回当前节点池中的节点总数。
func (m *Manager) Count() int {
	m.mu.RLock()
	if m.loaded {
		n := len(m.nodeList)
		m.mu.RUnlock()
		return n
	}
	m.mu.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	return len(m.nodeList)
}

// CountByState 持读锁无拷贝遍历统计节点池总数、未禁用数与已禁用数。
func (m *Manager) CountByState() (total, enabled, disabled int) {
	count := func() (int, int, int) {
		en, dis := 0, 0
		for i := range m.nodeList {
			if m.nodeList[i].Disabled {
				dis++
			} else {
				en++
			}
		}
		return len(m.nodeList), en, dis
	}
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		t, en, dis := count()
		m.mu.RUnlock()
		return t, en, dis
	}
	m.mu.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	return count()
}

func (m *Manager) LoadNodes() []Node {
	m.mu.RLock()
	if m.loaded {
		cp := make([]Node, len(m.nodeList))
		copy(cp, m.nodeList)
		m.mu.RUnlock()
		return cp
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	log.Printf("[Nodes] 获取所有节点 (数量: %d)", len(m.nodeList))
	cp := make([]Node, len(m.nodeList))
	copy(cp, m.nodeList)
	return cp
}

// LoadHealth 返回节点健康度的按值拷贝快照。
func (m *Manager) LoadHealth() map[string]NodeHealth {
	copyHealth := func() map[string]NodeHealth {
		cp := make(map[string]NodeHealth, len(m.healthMap))
		for k, v := range m.healthMap {
			cp[k] = *v
		}
		return cp
	}
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		cp := copyHealth()
		m.mu.RUnlock()
		return cp
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	return copyHealth()
}

func (m *Manager) saveNodesUnsafe() {
	m.nodePositions = nil
	if m.loadDirty {
		// 加载失败意味着内存列表不完整（可能为空）：此时全量 DELETE+INSERT 会把
		// 库里的存量节点整表抹掉。拒绝覆盖写，直至加载恢复（ensureLoaded 周期重试）。
		log.Printf("[Nodes] 节点池处于加载失败态，拒绝全量保存以避免抹掉存量节点")
		return
	}
	rows := make([]nodestore.NodeRow, 0, len(m.nodeList))
	for _, n := range m.nodeList {
		// healthMap 可能没有该节点的条目（MergeNodes 不强制建健康行），必须 nil 安全。
		byHealth := false
		if h, ok := m.healthMap[n.RawURI]; ok {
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
	if err := nodestore.SaveNodes(m.database, "nodes", rows); err != nil {
		log.Printf("[Nodes] 保存节点失败: %v", err)
	}
}

func (m *Manager) pruneHealthUnsafe() {
	nodeKeys := make(map[string]bool, len(m.nodeList))
	for _, n := range m.nodeList {
		nodeKeys[n.RawURI] = true
	}
	nodestore.PruneHealthKeys(m.healthMap, nodeKeys)
	nodestore.PruneHealthKeys(m.healthDirty, nodeKeys)
}

func (m *Manager) MergeNodes(newNodes []Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	existing := make(map[string]bool, len(m.nodeList))
	for _, n := range m.nodeList {
		existing[n.RawURI] = true
	}
	var addedRows []nodestore.NodeRow
	for _, n := range newNodes {
		if !existing[n.RawURI] {
			if m.googleBlockedUnsafe(n.RawURI) {
				n.Disabled = true
			}
			m.nodeList = append(m.nodeList, n)
			existing[n.RawURI] = true
			byHealth := false
			if h, ok := m.healthMap[n.RawURI]; ok {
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
	m.pruneHealthUnsafe()
	m.rebuildNodeNameMapUnsafe()
	if len(addedRows) == 0 {
		return
	}
	m.nodePositions = nil
	if m.loadDirty {
		log.Printf("[Nodes] 节点池处于加载失败态，暂停增量落库直至加载恢复")
		return
	}
	if err := nodestore.AppendNodes(m.database, "nodes", addedRows); err != nil {
		log.Printf("[Nodes] 追加保存节点失败: %v", err)
	}
}

// DeleteNode 删除指定 URI 的出口节点（委托 BatchDeleteNodes 统一编排）。
func (m *Manager) DeleteNode(uri string) {
	m.BatchDeleteNodes([]string{uri})
}

// filterNodesUnsafe 按 keep 谓词过滤节点池并清理被移除节点的健康度，返回被移除 URI 列表。
func (m *Manager) filterNodesUnsafe(keep func(Node) bool) []string {
	var kept []Node
	var removed []string
	for _, n := range m.nodeList {
		if keep(n) {
			kept = append(kept, n)
		} else {
			removed = append(removed, n.RawURI)
			delete(m.healthMap, n.RawURI)
			delete(m.healthDirty, n.RawURI)
		}
	}
	m.nodeList = kept
	m.rebuildNodeNameMapUnsafe()
	return removed
}

func (m *Manager) DedupNodes() int {
	removed, err := m.DedupNodesChecked()
	if err != nil {
		log.Printf("[Nodes] DedupNodes 失败: %v", err)
	}
	return removed
}

// DedupNodesChecked 按连接身份去重并返回移除数量与可能的数据库错误。
func (m *Manager) DedupNodesChecked() (int, error) {
	m.mu.Lock()
	m.ensureLoaded()
	if m.loadDirty {
		m.mu.Unlock()
		return 0, errors.New("节点池尚未成功加载，暂不去重")
	}
	// 同连接身份组内优先保留未禁用、连败更少、最近成功更近的代表节点。
	type groupInfo struct {
		repIdx int // 代表节点在 nodeList 中的下标
	}
	groups := make(map[string]*groupInfo)
	lockedKept := make(map[int]bool) // locked 节点永不作为重复项移除
	for i := range m.nodeList {
		n := m.nodeList[i]
		key := n.RawURI
		if m.identity != nil {
			if k, ok := m.identity.Identity(n.RawURI); ok {
				key = k
			}
		}
		if n.Locked {
			// 防删锁节点始终保留，并参与所在身份组的代表占位。
			lockedKept[i] = true
			if _, ok := groups[key]; !ok {
				groups[key] = &groupInfo{repIdx: i}
			}
			continue
		}
		g, ok := groups[key]
		if !ok {
			groups[key] = &groupInfo{repIdx: i}
			continue
		}
		if m.dedupBetter(n, m.nodeList[g.repIdx]) {
			g.repIdx = i
		}
	}
	keepIdx := make(map[int]bool)
	var removedURIs []string
	for _, g := range groups {
		keepIdx[g.repIdx] = true
	}
	for i := range m.nodeList {
		if lockedKept[i] || keepIdx[i] {
			keepIdx[i] = true
			continue
		}
		removedURIs = append(removedURIs, m.nodeList[i].RawURI)
	}
	kept := make([]Node, 0, len(m.nodeList)-len(removedURIs))
	for i := range m.nodeList {
		if keepIdx[i] {
			kept = append(kept, m.nodeList[i])
		}
	}
	removed := len(removedURIs)
	if removed == 0 {
		m.mu.Unlock()
		return 0, nil
	}
	// 有数据库：定向删除先行，事务成功后才应用内存结果（失败则内存保持原状）。
	if m.database != nil {
		if err := nodestore.DeleteNodesBatch(m.database, "nodes", "node_health", removedURIs); err != nil {
			m.mu.Unlock()
			return 0, err
		}
	}
	// 事务成功后统一清理健康度与节点列表，保证失败路径内存零变更。
	for _, u := range removedURIs {
		delete(m.healthMap, u)
		delete(m.healthDirty, u)
	}
	m.nodeList = kept
	m.rebuildNodeNameMapUnsafe()
	hooks := m.hooks
	m.mu.Unlock() // 先解锁再通知销毁连接池

	if hooks.InvalidateParsed != nil {
		hooks.InvalidateParsed(removedURIs)
	}
	return removed, nil
}

// dedupBetter 判定 candidate 是否比 incumbent 更值得作为同身份组的保留代表：
// 优先未禁用（可立即恢复服务），其次连败少（更健康），再次最近成功更近（更鲜活）。
// 全部持平返回 false（保持原顺序，结果稳定可预测）。调用方须持 m.mu。
func (m *Manager) dedupBetter(candidate, incumbent Node) bool {
	ch := m.healthMap[candidate.RawURI]
	ih := m.healthMap[incumbent.RawURI]
	cDis, iDis := candidate.Disabled, incumbent.Disabled
	if cDis != iDis {
		return iDis // 未禁用者优先
	}
	cFail, iFail := 0, 0
	if ch != nil {
		cFail = ch.ConsecutiveFailures
	}
	if ih != nil {
		iFail = ih.ConsecutiveFailures
	}
	if cFail != iFail {
		return cFail < iFail
	}
	cSucc, iSucc := int64(0), int64(0)
	if ch != nil {
		cSucc = ch.LastSuccessAt
	}
	if ih != nil {
		iSucc = ih.LastSuccessAt
	}
	return cSucc > iSucc
}

func (m *Manager) DeleteDisabled() int {
	m.mu.Lock()
	m.ensureLoaded()
	var removedURIs []string
	if m.database == nil {
		// 无库模式：纯内存过滤（保持现状语义）；locked 节点永不删除。
		removedURIs = m.filterNodesUnsafe(func(n Node) bool { return !n.Disabled || n.Locked })
	} else {
		// 有数据库：定向删除先行，事务成功后才同步内存（失败则内存保持原状）。
		removed, uris, err := nodestore.DeleteDisabledNodes(m.database, "nodes", "node_health")
		if err != nil {
			log.Printf("[Nodes] DeleteDisabled 删除失败: %v", err)
			m.mu.Unlock()
			return 0
		}
		if removed > 0 {
			targets := make(map[string]bool, len(uris))
			for _, u := range uris {
				targets[u] = true
			}
			m.filterNodesUnsafe(func(n Node) bool { return !targets[n.RawURI] })
		}
		removedURIs = uris
	}
	hooks := m.hooks
	m.mu.Unlock()

	if hooks.InvalidateParsed != nil {
		hooks.InvalidateParsed(removedURIs)
	}
	return len(removedURIs)
}

func (m *Manager) BatchUpdateNodesDisabled(uris []string, disabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	m.batchUpdateNodesDisabledLocked(uris, disabled)
}

func (m *Manager) batchUpdateNodesDisabledLocked(uris []string, disabled bool) {
	// 防删保护：禁用操作跳过 locked 节点（启用不受限，便于手动恢复）。
	targets := make(map[string]bool)
	for _, u := range uris {
		targets[u] = true
	}
	for uri := range targets {
		i, exists := m.nodePositionUnsafe(uri)
		if !exists || (disabled && m.nodeList[i].Locked) || (!disabled && (m.googleBlockedUnsafe(uri) || m.expressQuarantinedUnsafe(uri))) {
			delete(targets, uri)
		}
	}
	if len(targets) == 0 {
		return
	}
	effURIs := make([]string, 0, len(targets))
	for u := range targets {
		effURIs = append(effURIs, u)
	}
	// Commit before touching in-memory state, including recovery provenance.
	if m.database != nil {
		if err := nodestore.UpdateDisabledBatch(m.database, "nodes", effURIs, disabled, false); err != nil {
			log.Printf("[Nodes] BatchUpdateNodesDisabled 更新失败: %v", err)
			return
		}
	}
	for uri := range targets {
		i, _ := m.nodePositionUnsafe(uri)
		n := m.nodeList[i]
		m.nodeList[i].Disabled = disabled
		if h := m.healthMap[n.RawURI]; h != nil {
			h.probeRevision++
			h.DisabledByHealth = false
			if !disabled {
				h.ConsecutiveFailures = 0
				h.NetworkFailureStreak = 0
				h.CooldownUntil = 0
				h.LastTestError = ""
				m.pushHealthEvent(n.RawURI, h)
			}
		}
	}
}

// BatchUpdateNodesLocked 批量设置或解除节点的防删锁状态（防删锁限制删除、去重与批量手动禁用，不影响健康自动禁用）。
func (m *Manager) BatchUpdateNodesLocked(uris []string, locked bool) {
	if len(uris) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	targets := make(map[string]bool, len(uris))
	for _, u := range uris {
		targets[u] = true
	}
	if m.database == nil {
		for i, n := range m.nodeList {
			if targets[n.RawURI] {
				m.nodeList[i].Locked = locked
			}
		}
		return
	}
	if err := nodestore.UpdateLockedBatch(m.database, "nodes", uris, locked); err != nil {
		log.Printf("[Nodes] BatchUpdateNodesLocked 更新失败: %v", err)
		return
	}
	for i, n := range m.nodeList {
		if targets[n.RawURI] {
			m.nodeList[i].Locked = locked
		}
	}
}

func (m *Manager) BatchDeleteNodes(uris []string) []string { return m.deleteNodesWithClaims(uris, nil) }
func (m *Manager) DeleteFailedProbes(probes []NodeProbe) []string {
	uris := make([]string, 0, len(probes))
	claims := map[string]NodeProbe{}
	for _, probe := range probes {
		uris = append(uris, probe.uri)
		claims[probe.uri] = probe
	}
	return m.deleteNodesWithClaims(uris, claims)
}
func (m *Manager) deleteNodesWithClaims(uris []string, claims map[string]NodeProbe) []string {
	if len(uris) == 0 {
		return nil
	}
	m.mu.Lock()
	m.ensureLoaded()
	// 防删保护：locked 节点永不参与删除，先从目标集合剔除。
	locked := make(map[string]bool, len(m.nodeList))
	for _, n := range m.nodeList {
		if n.Locked {
			locked[n.RawURI] = true
		}
	}
	targets := make(map[string]bool, len(uris))
	for _, u := range uris {
		if claims != nil {
			claim, ok := claims[u]
			h := m.healthMap[u]
			pos, exists := m.nodePositionUnsafe(u)
			if !ok || !exists || h == nil || h != claim.health || h.probeRevision != claim.revision+1 || !m.nodeList[pos].Disabled {
				continue
			}
		}
		if locked[u] {
			continue
		}
		targets[u] = true
	}
	if len(targets) == 0 {
		m.mu.Unlock()
		return nil
	}
	delURIs := make([]string, 0, len(targets))
	for u := range targets {
		delURIs = append(delURIs, u)
	}
	var removedURIs []string
	if m.database == nil {
		// 无库模式：纯内存过滤（保持现状语义）
		removedURIs = m.filterNodesUnsafe(func(n Node) bool { return !targets[n.RawURI] })
	} else {
		// 有数据库：定向删除先行，事务成功后才同步内存（失败则内存保持原状）。
		if err := nodestore.DeleteNodesBatch(m.database, "nodes", "node_health", delURIs); err != nil {
			log.Printf("[Nodes] BatchDeleteNodes 删除失败: %v", err)
			m.mu.Unlock()
			return nil
		}
		removedURIs = m.filterNodesUnsafe(func(n Node) bool { return !targets[n.RawURI] })
	}
	hooks := m.hooks
	m.mu.Unlock() // 防止在批量删除时引发卡死死锁

	if hooks.InvalidateParsed != nil {
		hooks.InvalidateParsed(removedURIs)
	}

	return removedURIs
}
