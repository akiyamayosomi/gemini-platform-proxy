package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

const (
	activeDeltaWindowSize    = 16
	summarySlotsMax          = 16
	pageRevStateMax          = 64
	hotRespCacheMax          = 16
	publicStatusGzipMinBytes = 256
	publicStatusCacheControl = "private, no-cache, must-revalidate"
)

// publicStatusQuery 描述单次 /status/data 请求的查询参数。
type publicStatusQuery struct {
	onlyActive bool
	page       int
	limit      int
	wantsDelta bool
	boot       string
	hasSrev    bool
	srev       uint64
	hasArev    bool
	arev       uint64
}

// encodedStatusPayload 保存单次预序列化的 JSON 载荷、可选单次预压缩的 Gzip 字节与 ETag。
type encodedStatusPayload struct {
	raw  []byte
	gzip []byte
	etag string
}

// activeRowSnap 保存单条在途记录的稳定内部键、展示行内容及去除纯计时跳动后的业务指纹。
type activeRowSnap struct {
	key                    string
	row                    map[string]any
	bizHash                [32]byte
	needsFrozenElapsedSync bool
}

// activeWindowEntry 是 16 槽环形窗口中的只读版本节点，所有字段创建后完全不可变。
type activeWindowEntry struct {
	rev         uint64
	rowByKey    map[string]*activeRowSnap
	order       []string
	orderHash   [32]byte
	winnersHash [32]byte
	columnsHash [32]byte
	contentHash [32]byte
}

// summaryPageRev 记录每个 (page, limit) 槽位最近一次慢变内容哈希及其对应的全局单调版本号。
type summaryPageRev struct {
	slowHash   [32]byte
	summaryRev uint64
	lastUsed   int64
}

// cachedPublicSummarySlot 按 (page, limit) 隔离保存 5 秒慢变汇总快照，避免多用户翻页互相覆盖或串页。
type cachedPublicSummarySlot struct {
	pageKey         [2]int
	at              time.Time
	lastUsed        atomic.Int64
	fullKey         string
	slowHash        [32]byte
	summaryRev      uint64
	slowJSONNoBrace []byte // 含 history_updated_at 的慢变 JSON 内部片段（去掉首尾花括号）

	hotMu       sync.Mutex
	hotActiveAt time.Time
	hotCache    map[string]*encodedStatusPayload
}

func (slot *cachedPublicSummarySlot) touch(now time.Time) {
	if slot != nil {
		slot.lastUsed.Store(now.UnixNano())
	}
}

func (slot *cachedPublicSummarySlot) getHot(activeAt time.Time, key string) *encodedStatusPayload {
	if slot == nil {
		return nil
	}
	slot.hotMu.Lock()
	defer slot.hotMu.Unlock()
	if !slot.hotActiveAt.Equal(activeAt) || slot.hotCache == nil {
		return nil
	}
	return slot.hotCache[key]
}

func (slot *cachedPublicSummarySlot) putHot(activeAt time.Time, key string, p *encodedStatusPayload) {
	if slot == nil || p == nil {
		return
	}
	slot.hotMu.Lock()
	defer slot.hotMu.Unlock()
	if !slot.hotActiveAt.Equal(activeAt) || slot.hotCache == nil || len(slot.hotCache) >= hotRespCacheMax {
		slot.hotActiveAt = activeAt
		slot.hotCache = make(map[string]*encodedStatusPayload, 4)
	}
	slot.hotCache[key] = p
}

func parsePublicStatusQuery(r *http.Request) publicStatusQuery {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	onlyActive := q.Get("part") == "active"
	boot := strings.TrimSpace(q.Get("boot"))
	srev, hasSrev := parseUint64Param(q.Get("srev"))
	arev, hasArev := parseUint64Param(q.Get("arev"))
	wantsDelta := q.Has("boot") || q.Has("srev") || q.Has("arev")
	return publicStatusQuery{
		onlyActive: onlyActive,
		page:       page,
		limit:      limit,
		wantsDelta: wantsDelta,
		boot:       boot,
		hasSrev:    hasSrev,
		srev:       srev,
		hasArev:    hasArev,
		arev:       arev,
	}
}

func parseUint64Param(raw string) (uint64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func precompressGzip(raw []byte) []byte {
	if len(raw) < publicStatusGzipMinBytes {
		return nil
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		return nil
	}
	if err := gw.Close(); err != nil {
		return nil
	}
	gz := buf.Bytes()
	if len(gz) >= len(raw) {
		return nil
	}
	out := make([]byte, len(gz))
	copy(out, gz)
	return out
}

func newEncodedStatusPayload(raw []byte, etag string) *encodedStatusPayload {
	return &encodedStatusPayload{
		raw:  raw,
		gzip: precompressGzip(raw),
		etag: etag,
	}
}

// acceptsGzip 按 RFC 9110 解析 Accept-Encoding，正确处理权重 q=0 的显式拒绝。
func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, header := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(header, ",") {
			token := strings.TrimSpace(part)
			if token == "" {
				continue
			}
			coding := token
			qVal := 1.0
			if semi := strings.IndexByte(token, ';'); semi >= 0 {
				coding = strings.TrimSpace(token[:semi])
				params := token[semi+1:]
				for _, p := range strings.Split(params, ";") {
					p = strings.TrimSpace(p)
					if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
						if parsed, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
							qVal = parsed
						}
					}
				}
			}
			if strings.EqualFold(coding, "gzip") {
				return qVal > 0
			}
		}
	}
	return false
}

// etagMatches 执行 RFC 9110 If-None-Match 弱比较。
func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	target := stripWeakETagPrefix(etag)
	if target == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if stripWeakETagPrefix(cand) == target {
			return true
		}
	}
	return false
}

func stripWeakETagPrefix(tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") {
		tag = strings.TrimSpace(tag[2:])
	}
	return tag
}

func formatWeakETag(sum [32]byte) string {
	return `W/"` + hex.EncodeToString(sum[:12]) + `"`
}

func writeEncodedStatusResponse(w http.ResponseWriter, r *http.Request, p *encodedStatusPayload) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", publicStatusCacheControl)
	w.Header().Set("Vary", "Accept-Encoding")
	if p == nil {
		w.WriteHeader(http.StatusInternalServerError)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"error":{"message":"status unavailable"}}`))
		}
		return
	}
	if p.etag != "" {
		w.Header().Set("ETag", p.etag)
		if etagMatches(r.Header.Get("If-None-Match"), p.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if len(p.gzip) > 0 && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(p.gzip)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(p.gzip)
		}
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(p.raw)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(p.raw)
	}
}

// computeActiveRowBizHash 计算去除纯时钟字段自然跳动后的行级业务指纹。
// 纯时钟字段存在性（nil vs 非 nil）变化、以及底层真实状态跃迁（结束/输出/酝酿/重试轮次切换）均会触发指纹变化。
func computeActiveRowBizHash(item stats.ActiveRequest, row map[string]any, hasStatusCol bool) [32]byte {
	biz := make(map[string]any, len(row)+6)
	pvpState := publicPVPStatus(item)
	finished := item.FinishedAt != 0
	outputStarted := item.OutputStarted || item.TTFBMs > 0
	for k, v := range row {
		switch k {
		case "elapsed_ms":
			biz["__has_elapsed"] = v != nil
		case "current_wait_ms":
			biz["__has_wait"] = v != nil
		case "brewing_ms":
			if !hasStatusCol && !finished && !outputStarted && item.UpstreamTTFBMs > 0 {
				biz[k] = v
			} else {
				biz["__has_brewing"] = v != nil
			}
		default:
			biz[k] = v
		}
	}
	biz["__st_fin"] = finished
	biz["__st_out"] = outputStarted
	biz["__st_pvp"] = pvpState
	biz["__st_att"] = item.UpstreamProgress.Attempts
	biz["__st_exp"] = item.ExpressAttempts
	raw, _ := json.Marshal(biz)
	return sha256.Sum256(raw)
}

func hashOrderSlice(order []string) [32]byte {
	h := sha256.New()
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(order)))
	_, _ = h.Write(lenBuf[:])
	for _, k := range order {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(k)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(k))
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func hashJSONValue(v any) ([32]byte, []byte) {
	b, _ := json.Marshal(v)
	return sha256.Sum256(b), b
}

func computeActiveSnapshotContentHash(rows []*activeRowSnap, orderHash, winnersHash, columnsHash [32]byte, counts map[string]int, activeKey string) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(activeKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(orderHash[:])
	_, _ = h.Write(winnersHash[:])
	_, _ = h.Write(columnsHash[:])
	for _, row := range rows {
		_, _ = h.Write([]byte(row.key))
		_, _ = h.Write(row.bizHash[:])
	}
	countsRaw, _ := json.Marshal(counts)
	_, _ = h.Write(countsRaw)
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func computeActiveETag(mode string, bootID string, cur *cachedPublicActiveSnapshot, baseRev uint64) string {
	h := sha256.New()
	_, _ = h.Write([]byte(mode))
	_, _ = h.Write([]byte{'|'})
	_, _ = h.Write([]byte(bootID))
	_, _ = h.Write([]byte{'|'})
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], cur.rev)
	_, _ = h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], baseRev)
	_, _ = h.Write(buf[:])
	_, _ = h.Write(cur.contentHash[:])
	if cur.hasLiveTicking {
		binary.LittleEndian.PutUint64(buf[:], uint64(cur.updatedAt))
		_, _ = h.Write(buf[:])
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return formatWeakETag(sum)
}

func computeFullETag(mode string, bootID string, slot *cachedPublicSummarySlot, cur *cachedPublicActiveSnapshot, baseRev uint64, runRaw []byte, nodes int) string {
	h := sha256.New()
	_, _ = h.Write([]byte(mode))
	_, _ = h.Write([]byte{'|'})
	_, _ = h.Write([]byte(bootID))
	_, _ = h.Write([]byte{'|'})
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(slot.pageKey[0]))
	_, _ = h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], uint64(slot.pageKey[1]))
	_, _ = h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], slot.summaryRev)
	_, _ = h.Write(buf[:])
	_, _ = h.Write(slot.slowHash[:])
	binary.LittleEndian.PutUint64(buf[:], cur.rev)
	_, _ = h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], baseRev)
	_, _ = h.Write(buf[:])
	_, _ = h.Write(cur.contentHash[:])
	binary.LittleEndian.PutUint64(buf[:], uint64(nodes))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(runRaw)
	if cur.hasLiveTicking {
		binary.LittleEndian.PutUint64(buf[:], uint64(cur.updatedAt))
		_, _ = h.Write(buf[:])
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return formatWeakETag(sum)
}

// lookupActiveWindowLocked 在持有 cache.mu 的前提下从 16 槽环形窗口查找基准版本节点。
func (c *publicStatusCache) lookupActiveWindowLocked(curRev, baseRev uint64) *activeWindowEntry {
	if baseRev == 0 || baseRev > curRev || curRev-baseRev >= activeDeltaWindowSize {
		return nil
	}
	cand := c.activeWindow[baseRev%activeDeltaWindowSize]
	if cand == nil || cand.rev != baseRev {
		return nil
	}
	return cand
}

// buildActiveDeltaFields 对比 base 与 cur 生成增量字段集合（upserts / removed / 可选 order / winners / active_columns）。
func buildActiveDeltaFields(base *activeWindowEntry, cur *cachedPublicActiveSnapshot) (upserts []map[string]any, removed []string, orderChanged bool, winnersChanged bool, columnsChanged bool) {
	upserts = make([]map[string]any, 0)
	removed = make([]string, 0)
	needFrozenSync := cur.hasLiveTicking && cur.hasFrozenElapsedSync
	if !needFrozenSync && base.rev == cur.rev && base.contentHash == cur.contentHash {
		return upserts, removed, false, false, false
	}
	for _, rowSnap := range cur.rowSnaps {
		prev, exists := base.rowByKey[rowSnap.key]
		if !exists || prev.bizHash != rowSnap.bizHash || (needFrozenSync && rowSnap.needsFrozenElapsedSync) {
			upserts = append(upserts, rowSnap.row)
		}
	}
	for _, k := range base.order {
		if _, exists := cur.rowByKey[k]; !exists {
			removed = append(removed, k)
		}
	}
	orderChanged = base.orderHash != cur.orderHash
	winnersChanged = base.winnersHash != cur.winnersHash
	columnsChanged = base.columnsHash != cur.columnsHash
	return upserts, removed, orderChanged, winnersChanged, columnsChanged
}

// buildActivePartEncoded 构建 part=active 的编码载荷（支持无增量兼容、delta 增量、回退 full_active，并按 baseRev 缓存单次预压缩结果）。
func (c *publicStatusCache) buildActivePartEncoded(cur *cachedPublicActiveSnapshot, q publicStatusQuery) *encodedStatusPayload {
	if !q.wantsDelta {
		return cur.fullEncoded
	}
	var base *activeWindowEntry
	if q.boot == c.bootID && q.hasArev && q.arev > 0 {
		c.mu.Lock()
		base = c.lookupActiveWindowLocked(cur.rev, q.arev)
		c.mu.Unlock()
	}
	if base == nil {
		return cur.fallbackEncoded
	}

	cur.deltaCacheMu.Lock()
	if cached := cur.deltaCache[base.rev]; cached != nil {
		cur.deltaCacheMu.Unlock()
		return cached
	}
	cur.deltaCacheMu.Unlock()

	upserts, removed, orderChanged, winnersChanged, columnsChanged := buildActiveDeltaFields(base, cur)
	body := map[string]any{
		"delta":            true,
		"boot_id":          c.bootID,
		"active_rev":       cur.rev,
		"updated_at":       cur.updatedAt,
		"upserts":          upserts,
		"removed":          removed,
		"active_count":     cur.counts["active_count"],
		"racing_count":     cur.counts["racing_count"],
		"output_count":     cur.counts["output_count"],
		"upstream_count":   cur.counts["upstream_count"],
		"first_data_count": cur.counts["first_data_count"],
		"active_retries":   cur.counts["active_retries"],
		"active_429":       cur.counts["active_429"],
	}
	if orderChanged {
		body["order"] = cur.order
	}
	if winnersChanged {
		body["winners"] = cur.winners
	}
	if columnsChanged {
		body["active_columns"] = cur.activeColumns
	}
	raw, _ := json.Marshal(body)
	etag := computeActiveETag("active-delta", c.bootID, cur, base.rev)
	encoded := newEncodedStatusPayload(raw, etag)

	cur.deltaCacheMu.Lock()
	if cur.deltaCache == nil || len(cur.deltaCache) >= hotRespCacheMax {
		cur.deltaCache = make(map[uint64]*encodedStatusPayload, 4)
	}
	cur.deltaCache[base.rev] = encoded
	cur.deltaCacheMu.Unlock()
	return encoded
}

// buildFullCombinedEncoded 将慢变汇总槽位与实时字段（run / available_nodes / active 增量或全量）组合为最终预压缩响应。
func (c *publicStatusCache) buildFullCombinedEncoded(
	slot *cachedPublicSummarySlot,
	cur *cachedPublicActiveSnapshot,
	run publicRun,
	nodes int,
	q publicStatusQuery,
) *encodedStatusPayload {
	var base *activeWindowEntry
	summaryUnchanged := false
	activeDelta := false
	if q.wantsDelta && q.boot == c.bootID {
		if q.hasSrev && q.srev > 0 && q.srev == slot.summaryRev {
			summaryUnchanged = true
		}
		if q.hasArev && q.arev > 0 {
			c.mu.Lock()
			base = c.lookupActiveWindowLocked(cur.rev, q.arev)
			c.mu.Unlock()
			activeDelta = base != nil
		}
	}

	runRaw, _ := json.Marshal(run)
	runSum := sha256.Sum256(runRaw)
	var baseRev uint64
	if base != nil {
		baseRev = base.rev
	}
	mode := "full-compat"
	if q.wantsDelta {
		switch {
		case summaryUnchanged && activeDelta:
			mode = "full-su-delta"
		case summaryUnchanged && !activeDelta:
			mode = "full-su-active"
		case !summaryUnchanged && activeDelta:
			mode = "full-delta"
		default:
			mode = "full-fb"
		}
	}
	hotKey := fmt.Sprintf("%s|%d|%d|%d|%x", mode, cur.rev, baseRev, nodes, runSum[:8])
	if cached := slot.getHot(cur.at, hotKey); cached != nil {
		return cached
	}

	dynamic := map[string]any{
		"boot_id":          c.bootID,
		"summary_rev":      slot.summaryRev,
		"active_rev":       cur.rev,
		"updated_at":       cur.updatedAt,
		"run":              run,
		"available_nodes":  nodes,
		"active_count":     cur.counts["active_count"],
		"racing_count":     cur.counts["racing_count"],
		"output_count":     cur.counts["output_count"],
		"upstream_count":   cur.counts["upstream_count"],
		"first_data_count": cur.counts["first_data_count"],
		"active_retries":   cur.counts["active_retries"],
		"active_429":       cur.counts["active_429"],
	}
	if summaryUnchanged {
		dynamic["summary_unchanged"] = true
	}
	if activeDelta {
		upserts, removed, orderChanged, winnersChanged, columnsChanged := buildActiveDeltaFields(base, cur)
		dynamic["delta"] = true
		dynamic["upserts"] = upserts
		dynamic["removed"] = removed
		if orderChanged {
			dynamic["order"] = cur.order
		}
		if winnersChanged {
			dynamic["winners"] = cur.winners
		}
		if columnsChanged {
			dynamic["active_columns"] = cur.activeColumns
		}
	} else {
		if q.wantsDelta {
			dynamic["full_active"] = true
		}
		dynamic["active"] = cur.rows
		dynamic["active_columns"] = cur.activeColumns
		dynamic["winners"] = cur.winners
	}

	dynRaw, err := json.Marshal(dynamic)
	if err != nil {
		return newEncodedStatusPayload([]byte(`{"error":{"message":"status unavailable"}}`), "")
	}

	var finalRaw []byte
	if summaryUnchanged || len(slot.slowJSONNoBrace) == 0 {
		finalRaw = dynRaw
	} else {
		finalRaw = make([]byte, 0, len(slot.slowJSONNoBrace)+len(dynRaw)+2)
		finalRaw = append(finalRaw, '{')
		finalRaw = append(finalRaw, slot.slowJSONNoBrace...)
		finalRaw = append(finalRaw, ',')
		finalRaw = append(finalRaw, dynRaw[1:]...)
	}

	etag := computeFullETag(mode, c.bootID, slot, cur, baseRev, runRaw, nodes)
	encoded := newEncodedStatusPayload(finalRaw, etag)
	slot.putHot(cur.at, hotKey, encoded)
	return encoded
}

// buildPublicConfigFingerprint 将所有影响 5 秒慢变块的后台配置编码为确定性指纹，确保后台修改配置后零延迟生效。
func buildPublicConfigFingerprint(
	cfg config.ConfigProvider,
	peerVersion string,
	ps config.EffectivePublicService,
	ex config.ExpressSettings,
	showLobbyNotice bool,
	lobbyNotice string,
	pauseUnfocused bool,
	queueTimeoutsKey string,
	nickStamp int64,
	tzName string,
	tzLabel string,
) string {
	snap := map[string]any{
		"ver":             peerVersion,
		"ps_mode":         ps.Mode,
		"ps_cred":         ps.CredentialsPageEnabled,
		"ps_pers":         ps.PersonalStatsEnabled,
		"ps_sr_cancel":    ps.StatusSuccessRateIncludeCanceled,
		"ex_loc":          ex.Location,
		"ex_locs":         ex.LocationList(),
		"ex_en":           ex.Enabled,
		"ex_retry":        ex.RetryIntervalSeconds,
		"ex_429":          ex.SwitchAfter429,
		"ex_wait":         ex.AttemptWaitTimeoutSeconds,
		"ex_sidle":        ex.StreamIdleTimeoutSeconds,
		"ex_ridle":        ex.ResponseIdleTimeoutSeconds,
		"win_to":          cfg.WinnerTimeoutSeconds(),
		"max_c":           cfg.MaxConcurrent(),
		"think":           cfg.DefaultThinkingLevel(),
		"tool":            publicToolLabel(cfg),
		"show_notice":     showLobbyNotice,
		"lobby_notice":    lobbyNotice,
		"pause_unfocused": pauseUnfocused,
		"q_to":            queueTimeoutsKey,
		"appearance":      publicAppearance(cfg),
		"layout":          config.PublicTableLayout(cfg),
		"nick_at":         nickStamp,
		"tz":              tzName,
		"tz_label":        tzLabel,
	}
	raw, _ := json.Marshal(snap)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func (c *publicStatusCache) evictSummarySlotsLocked() {
	if len(c.summarySlots) < summarySlotsMax {
		return
	}
	var oldestKey [2]int
	var oldestTime int64
	first := true
	for k, slot := range c.summarySlots {
		t := slot.lastUsed.Load()
		if first || t < oldestTime {
			first = false
			oldestTime = t
			oldestKey = k
		}
	}
	if !first {
		delete(c.summarySlots, oldestKey)
	}
}

func (c *publicStatusCache) evictPageRevStateLocked() {
	c.shrinkPageRevStateLocked(pageRevStateMax - 1)
}

func (c *publicStatusCache) shrinkPageRevStateLocked(maxLen int) {
	if maxLen < 0 {
		maxLen = 0
	}
	for len(c.pageRevState) > maxLen {
		var victim [2]int
		var oldestTime int64
		found := false
		// 优先淘汰不在活跃 summarySlots 中的最久未用页码状态
		for k, st := range c.pageRevState {
			if c.summarySlots != nil {
				if _, active := c.summarySlots[k]; active {
					continue
				}
			}
			if !found || st.lastUsed < oldestTime {
				found = true
				oldestTime = st.lastUsed
				victim = k
			}
		}
		if !found {
			for k, st := range c.pageRevState {
				if !found || st.lastUsed < oldestTime {
					found = true
					oldestTime = st.lastUsed
					victim = k
				}
			}
		}
		if !found {
			break
		}
		delete(c.pageRevState, victim)
	}
}
