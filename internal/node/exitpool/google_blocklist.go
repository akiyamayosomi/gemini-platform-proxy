package exitpool

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

const expressConnectionQuarantine = 24 * time.Hour

func (m *Manager) blockedIdentity(uri string) string {
	if m.identity != nil {
		if id, ok := m.identity.Identity(uri); ok {
			return id
		}
	}
	return exitURIHash(uri)
}

func exitURIHash(uri string) string {
	sum := sha256.Sum256([]byte(uri))
	return "uri:" + hex.EncodeToString(sum[:])
}

func (m *Manager) googleBlockedUnsafe(uri string) bool {
	return len(m.googleBlocked) != 0 && m.googleBlocked[m.blockedIdentity(uri)]
}

func (m *Manager) loadGoogleBlockedUnsafe() error {
	blocked, quarantined, err := m.readGoogleAndQuarantineFromDB(m.googleBlocked, m.expressQuarantined)
	if err != nil {
		return err
	}
	m.googleBlocked = blocked
	m.expressQuarantined = quarantined
	return nil
}

func (m *Manager) readGoogleAndQuarantineFromDB(baseBlocked map[string]bool, baseQuarantined map[string]int64) (map[string]bool, map[string]int64, error) {
	if _, err := m.database.Exec(`CREATE TABLE IF NOT EXISTS exit_google_blocklist (identity TEXT PRIMARY KEY);
		CREATE TABLE IF NOT EXISTS exit_express_quarantine (identity TEXT PRIMARY KEY, probe_after_ms INTEGER NOT NULL DEFAULT 0)`); err != nil {
		return baseBlocked, baseQuarantined, err
	}
	blocked, err := m.loadExitRestrictions("SELECT identity FROM exit_google_blocklist", baseBlocked)
	if err != nil {
		return baseBlocked, baseQuarantined, err
	}
	var hasDeadline int
	if err := m.database.QueryRow("SELECT count(*) FROM pragma_table_info('exit_express_quarantine') WHERE name = 'probe_after_ms'").Scan(&hasDeadline); err != nil {
		return blocked, baseQuarantined, err
	}
	if hasDeadline == 0 {
		if _, err := m.database.Exec("ALTER TABLE exit_express_quarantine ADD COLUMN probe_after_ms INTEGER NOT NULL DEFAULT 0"); err != nil {
			return blocked, baseQuarantined, err
		}
	}
	rows, err := m.database.Query("SELECT identity, probe_after_ms FROM exit_express_quarantine")
	if err != nil {
		return blocked, baseQuarantined, err
	}
	defer rows.Close()
	if baseQuarantined == nil {
		baseQuarantined = make(map[string]int64)
	}
	for rows.Next() {
		var identity string
		var deadline int64
		if err := rows.Scan(&identity, &deadline); err != nil {
			return blocked, baseQuarantined, err
		}
		baseQuarantined[identity] = max(baseQuarantined[identity], deadline)
	}
	return blocked, baseQuarantined, rows.Err()
}

func (m *Manager) loadExitRestrictions(query string, entries map[string]bool) (map[string]bool, error) {
	rows, err := m.database.Query(query)
	if err != nil {
		return entries, err
	}
	defer rows.Close()
	if entries == nil {
		entries = make(map[string]bool)
	}
	for rows.Next() {
		var identity string
		if err := rows.Scan(&identity); err != nil {
			return entries, err
		}
		entries[identity] = true
	}
	return entries, rows.Err()
}

// BlockGoogleExit 将触发地区封锁的出口节点身份永久记录到黑名单并禁用对应节点。
func (m *Manager) BlockGoogleExit(uri string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	delete(m.expressTLSFailures, uri)
	id := m.blockedIdentity(uri)
	if m.googleBlocked == nil {
		m.googleBlocked = make(map[string]bool)
	}
	if m.database != nil {
		if _, err := m.database.Exec("INSERT OR IGNORE INTO exit_google_blocklist(identity) VALUES (?)", id); err != nil {
			log.Printf("[Nodes] 无法保存 Google 出口黑名单: %v", err)
		}
	}
	m.googleBlocked[id] = true
	var blockedURIs []string
	for _, n := range m.nodeList {
		if m.googleBlockedUnsafe(n.RawURI) {
			blockedURIs = append(blockedURIs, n.RawURI)
		}
	}
	if m.database != nil && len(blockedURIs) > 0 {
		if err := nodestore.UpdateDisabledBatch(m.database, "nodes", blockedURIs, true, false); err != nil {
			log.Printf("[Nodes] 无法同步持久化 Google 黑名单节点的禁用标记: %v", err)
		}
	}
	m.rebuildNodeNameMapUnsafe()
}

func (m *Manager) expressQuarantinedUnsafe(uri string) bool {
	if len(m.expressQuarantined) == 0 {
		return false
	}
	_, restricted := m.expressQuarantined[exitURIHash(uri)]
	return restricted
}

func (m *Manager) expressCooldownUnsafe(uri string) bool {
	return len(m.expressQuarantined) != 0 && m.expressQuarantined[exitURIHash(uri)] > time.Now().UnixMilli()
}

func (m *Manager) QuarantineExpressExit(uri string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoaded()
	m.quarantineExpressExitUnsafe(uri, time.Now().Add(expressConnectionQuarantine).UnixMilli()+1)
}

func (m *Manager) RecordExpressTLSHandshake(uri string, success bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if success {
		delete(m.expressTLSFailures, uri)
		return
	}
	m.ensureLoaded()
	if pos, exists := m.nodePositionUnsafe(uri); !exists || m.nodeList[pos].Disabled {
		return
	}
	if m.expressTLSFailures == nil {
		m.expressTLSFailures = make(map[string]int)
	}
	m.expressTLSFailures[uri]++
	if count := m.expressTLSFailures[uri]; count >= 3 {
		name := m.nodeNameMap[uri]
		if name == "" {
			name = uri
		}
		log.Printf("[Nodes] 节点 %s Express 连续 %d 次代理/握手失败，已暂时健康禁用", name, count)
		m.quarantineExpressExitUnsafe(uri, 0)
	}
}

func (m *Manager) quarantineExpressExitUnsafe(uri string, probeAfterMS int64) {
	delete(m.expressTLSFailures, uri)
	if m.googleBlockedUnsafe(uri) {
		return
	}
	id := exitURIHash(uri)
	previous, restricted := m.expressQuarantined[id]
	if restricted && previous >= probeAfterMS {
		return
	}
	if m.database != nil {
		if _, err := m.database.Exec(`INSERT INTO exit_express_quarantine(identity, probe_after_ms) VALUES (?, ?)
			ON CONFLICT(identity) DO UPDATE SET probe_after_ms = max(probe_after_ms, excluded.probe_after_ms)`, id, probeAfterMS); err != nil {
			log.Printf("[Nodes] 无法保存 Express 节点暂时禁用: %v", err)
		}
	}
	if m.expressQuarantined == nil {
		m.expressQuarantined = make(map[string]int64)
	}
	m.expressQuarantined[id] = probeAfterMS
	if restricted {
		if h := m.healthMap[uri]; h != nil {
			h.probeRevision++
		}
		return
	}
	m.disableByHealthLocked([]string{uri})
	m.rebuildNodeNameMapUnsafe()
}

func (m *Manager) clearExpressQuarantineUnsafe(uri string) bool {
	if !m.expressQuarantinedUnsafe(uri) {
		return true
	}
	if m.expressCooldownUnsafe(uri) {
		return false
	}
	id := exitURIHash(uri)
	if m.database != nil {
		if _, err := m.database.Exec("DELETE FROM exit_express_quarantine WHERE identity = ?", id); err != nil {
			log.Printf("[Nodes] 无法解除 Express 节点暂时禁用: %v", err)
			return false
		}
	}
	delete(m.expressQuarantined, id)
	return true
}
