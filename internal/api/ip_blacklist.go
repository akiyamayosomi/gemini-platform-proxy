package api

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const (
	ipBlacklistSyncTTL      = 5 * time.Second
	ipBlacklistHitFlushWait = 250 * time.Millisecond
)

// requestClientIP 安全提取请求的真实客户端 IP（经 netip.Addr.Unmap 规范化，无效时返回空串）。
// 与 adminClientIP 保持完全一致的安全口径：仅当 r.RemoteAddr 解析为回环地址（127.0.0.1 / ::1 等）时，
// 才信任并解析合法的 X-Real-IP 请求头，否则回退 r.RemoteAddr 主机部分，防止公网直连伪造转发头。
func requestClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, remoteIP := splitRemoteHost(r.RemoteAddr)
	if remoteIP != nil && remoteIP.IsLoopback() {
		if realIP := parseHeaderClientIP(r.Header.Get("X-Real-IP")); realIP != "" {
			if addr, ok := db.ParseClientIP(realIP); ok {
				return addr.String()
			}
		}
	}
	if addr, ok := db.ParseClientIP(host); ok {
		return addr.String()
	}
	return ""
}

type ipBlacklistRule struct {
	target    string
	prefix    netip.Prefix
	isCIDR    bool
	expiresAt int64
}

func (r ipBlacklistRule) activeAt(now int64) bool {
	return r.expiresAt <= 0 || now < r.expiresAt
}

// ipBlacklistManager 维护 IP 黑名单的内存热缓存与低开销异步命中统计刷盘。
type ipBlacklistManager struct {
	store   *db.UsageStore
	nowFn   func() time.Time
	syncTTL time.Duration

	mu       sync.RWMutex
	reloadMu sync.Mutex
	exact    map[netip.Addr]ipBlacklistRule
	cidrs    []ipBlacklistRule
	loaded   bool
	lastSync time.Time

	hitMu       sync.Mutex
	pendingHits map[string]db.IPBlacklistHitDelta
	flushTimer  *time.Timer
	flushing    bool
}

func newIPBlacklistManager(store *db.UsageStore) *ipBlacklistManager {
	return &ipBlacklistManager{
		store:   store,
		nowFn:   time.Now,
		syncTTL: ipBlacklistSyncTTL,
	}
}

func (m *ipBlacklistManager) nowTime() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *ipBlacklistManager) nowUnix() int64 {
	return m.nowTime().Unix()
}

// Reload 立刻从数据库重新加载全部黑名单规则到内存热缓存。
func (m *ipBlacklistManager) Reload(ctx context.Context) error {
	if m == nil || m.store == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	now := m.nowTime()
	entries, err := m.store.ListIPBlacklist(queryCtx, now.Unix())
	if err != nil {
		return err
	}

	exact := make(map[netip.Addr]ipBlacklistRule)
	cidrs := make([]ipBlacklistRule, 0)
	for _, entry := range entries {
		canonical, prefix, isCIDR, normErr := db.NormalizeIPBlacklistTarget(entry.Target)
		if normErr != nil {
			// 双重防线：跳过任何非法或包含回环/全网的异常历史记录。
			continue
		}
		rule := ipBlacklistRule{
			target:    canonical,
			prefix:    prefix,
			isCIDR:    isCIDR,
			expiresAt: entry.ExpiresAt,
		}
		if isCIDR {
			cidrs = append(cidrs, rule)
		} else {
			exact[prefix.Addr()] = rule
		}
	}

	m.mu.Lock()
	m.exact = exact
	m.cidrs = cidrs
	m.loaded = true
	m.lastSync = now
	m.mu.Unlock()
	return nil
}

func (m *ipBlacklistManager) ensureLoaded() {
	if m == nil || m.store == nil {
		return
	}
	now := m.nowTime()
	m.mu.RLock()
	needReload := !m.loaded || (m.syncTTL > 0 && now.Sub(m.lastSync) >= m.syncTTL)
	m.mu.RUnlock()
	if !needReload {
		return
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	now = m.nowTime()
	m.mu.RLock()
	stillNeed := !m.loaded || (m.syncTTL > 0 && now.Sub(m.lastSync) >= m.syncTTL)
	m.mu.RUnlock()
	if !stillNeed {
		return
	}
	_ = m.Reload(context.Background())
}

func (m *ipBlacklistManager) matchAddr(addr netip.Addr, now int64) (string, bool) {
	if !addr.IsValid() || addr.IsLoopback() {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if rule, ok := m.exact[addr]; ok && rule.activeAt(now) {
		return rule.target, true
	}
	for _, rule := range m.cidrs {
		if rule.activeAt(now) && rule.prefix.Contains(addr) {
			return rule.target, true
		}
	}
	return "", false
}

// IsBlocked 实时判断指定 IP 当前是否命中有效黑名单规则（只读检查，不累加命中计数）。
func (m *ipBlacklistManager) IsBlocked(rawIP string) bool {
	if m == nil || m.store == nil {
		return false
	}
	addr, ok := db.ParseClientIP(rawIP)
	if !ok || addr.IsLoopback() {
		return false
	}
	m.ensureLoaded()
	_, blocked := m.matchAddr(addr, m.nowUnix())
	return blocked
}

// CheckAndRecord 检查指定客户端 IP 是否被拉黑；命中时低开销异步累加命中计数与最近命中时间。
func (m *ipBlacklistManager) CheckAndRecord(rawIP string) (string, bool) {
	if m == nil || m.store == nil {
		return "", false
	}
	addr, ok := db.ParseClientIP(rawIP)
	if !ok || addr.IsLoopback() {
		return "", false
	}
	m.ensureLoaded()
	now := m.nowUnix()
	target, blocked := m.matchAddr(addr, now)
	if !blocked {
		return "", false
	}
	m.enqueueHit(target, now)
	return target, true
}

func (m *ipBlacklistManager) enqueueHit(target string, now int64) {
	if m == nil || m.store == nil || target == "" {
		return
	}
	m.hitMu.Lock()
	if m.pendingHits == nil {
		m.pendingHits = make(map[string]db.IPBlacklistHitDelta)
	}
	delta := m.pendingHits[target]
	delta.Count++
	if now > delta.LastHitAt {
		delta.LastHitAt = now
	}
	m.pendingHits[target] = delta
	if m.flushTimer == nil && !m.flushing {
		m.flushTimer = time.AfterFunc(ipBlacklistHitFlushWait, m.flushHitsBackground)
	}
	m.hitMu.Unlock()
}

func (m *ipBlacklistManager) flushHitsBackground() {
	_ = m.FlushHits(context.Background())
}

// FlushHits 将内存中待落库的黑名单命中统计增量同步批量写入数据库。
func (m *ipBlacklistManager) FlushHits(ctx context.Context) error {
	if m == nil || m.store == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.hitMu.Lock()
	if m.flushTimer != nil {
		m.flushTimer.Stop()
		m.flushTimer = nil
	}
	if len(m.pendingHits) == 0 {
		m.hitMu.Unlock()
		return nil
	}
	batch := m.pendingHits
	m.pendingHits = nil
	m.flushing = true
	m.hitMu.Unlock()

	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := m.store.RecordIPBlacklistHits(writeCtx, batch)
	cancel()

	m.hitMu.Lock()
	m.flushing = false
	if err != nil {
		// 写失败时把未落库增量合并回队列，避免统计丢失。
		if m.pendingHits == nil {
			m.pendingHits = make(map[string]db.IPBlacklistHitDelta, len(batch))
		}
		for k, v := range batch {
			cur := m.pendingHits[k]
			cur.Count += v.Count
			if v.LastHitAt > cur.LastHitAt {
				cur.LastHitAt = v.LastHitAt
			}
			m.pendingHits[k] = cur
		}
	}
	if len(m.pendingHits) > 0 && m.flushTimer == nil {
		m.flushTimer = time.AfterFunc(ipBlacklistHitFlushWait, m.flushHitsBackground)
	}
	m.hitMu.Unlock()
	return err
}

func isInternalPeerRoute(p string) bool {
	return strings.HasPrefix(p, "/api/internal/peer/") ||
		strings.HasPrefix(p, "/api/admin/internal/peer/")
}

// isIPBlacklistExemptPath 判定路径是否属于绝对豁免范围（防自锁硬防线）：
// /healthz、内部蓝绿对等路径、管理后台路径永不被 IP 黑名单拦截。
func (s *Server) isIPBlacklistExemptPath(p string) bool {
	if p == "/healthz" || isInternalPeerRoute(p) {
		return true
	}
	return s != nil && s.mw != nil && s.mw.isManagementPath(p)
}

func isIPBlacklistPagePath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	p := r.URL.Path
	switch {
	case p == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return true
	case p == "/status":
		return true
	case p == "/credentials" && r.Method != http.MethodPost:
		return true
	case strings.HasPrefix(p, "/auth/discord/"):
		return true
	default:
		return false
	}
}

const ipBlockedHTMLPage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>访问受限</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:#111827;color:#f3f4f6;padding:24px;box-sizing:border-box}.box{max-width:440px;width:100%;background:rgba(31,41,55,.92);border:1px solid rgba(255,255,255,.12);border-radius:16px;padding:28px;text-align:center}h1{margin:0 0 12px;font-size:20px;color:#fca5a5}p{margin:0;line-height:1.6;color:#d1d5db;font-size:14px}</style></head><body><div class="box"><h1>访问受限（403）</h1><p>您当前的 IP 地址已被管理员限制访问本服务。如有疑问请联系站点管理员处理。</p></div></body></html>`

func ipBlacklistBlockSummary(target string) string {
	if strings.TrimSpace(target) != "" {
		return "命中 IP 黑名单规则 " + strings.TrimSpace(target)
	}
	return "命中 IP 黑名单拦截"
}

// writeIPBlockedResponse 按请求路径协议返回对应的 403 拦截响应（OpenAI JSON / Gemini JSON / 中文提示页）。
// IP 黑名单始终返回标准 HTTP 403，不受 chat_reply 模式影响。
func writeIPBlockedResponse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	spec := proxyError{
		HTTPStatus:   http.StatusForbidden,
		ErrorCode:    "ip_blocked",
		OpenAIType:   transform.OpenAIErrTypePermission,
		GeminiStatus: vertex.StatusPermissionDenied,
		Translation:  "当前 IP 已被管理员限制访问本服务",
		Suggestion:   "如有疑问请联系站点管理员解除访问限制",
	}
	if isOpenAIPath(normalizePublicAPIPath(r.URL.Path)) {
		applyCommonErrorHeaders(w, spec, false)
		_ = writeJSON(w, http.StatusForbidden, spec.openAIPayload())
		return
	}
	if isIPBlacklistPagePath(r) {
		w.Header().Set(proxyErrorCodeHeader, spec.errorCode())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		w.WriteHeader(http.StatusForbidden)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(ipBlockedHTMLPage))
		}
		return
	}
	applyCommonErrorHeaders(w, spec, false)
	_ = writeJSON(w, http.StatusForbidden, spec.geminiPayload())
}
