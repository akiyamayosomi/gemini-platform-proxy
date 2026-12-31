package api

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/admin"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"golang.org/x/sync/singleflight"
)

func isPublicStatusPath(value string) bool {
	return value == "/status" || value == "/status.js" || value == "/status/data" || value == "/status/personal" || value == "/status.css" || value == "/status-theme.js" || value == "/status/background" || value == "/status/background.jpg"
}

// sanitizeStatusPageReturnTo 仅放行白名单站内跳转路径（/status 或 /credentials），其余一律回退 /status。
func sanitizeStatusPageReturnTo(raw string) string {
	switch strings.TrimSpace(raw) {
	case "/credentials":
		return "/credentials"
	default:
		return "/status"
	}
}

func publicModel(value string) string {
	return publicSecretPattern.ReplaceAllString(value, "[已隐藏凭据]")
}
func publicChannel(value string) string {
	if value == "express" || value == "anonymous" {
		return value
	}
	return ""
}

type publicHistoryPage struct {
	rows  []map[string]any
	total int64
	page  int
}

type cachedPublicActiveSnapshot struct {
	at              time.Time
	key             string
	rev             uint64
	bootID          string
	updatedAt       int64
	payload         []byte
	counts          map[string]int
	rows            []map[string]any
	rowSnaps        []*activeRowSnap
	rowByKey        map[string]*activeRowSnap
	order           []string
	orderHash       [32]byte
	winners         []map[string]any
	winnersHash     [32]byte
	activeColumns        []config.PublicField
	columnsHash          [32]byte
	hasLiveTicking       bool
	hasFrozenElapsedSync bool
	contentHash          [32]byte
	fullEncoded     *encodedStatusPayload
	fallbackEncoded *encodedStatusPayload

	deltaCacheMu sync.Mutex
	deltaCache   map[uint64]*encodedStatusPayload
}

type publicStatusCache struct {
	bootID              string
	nicknames           map[string]string
	nicknamesAt         time.Time
	mu                  sync.Mutex
	salt                [32]byte
	historyAt, nodesAt  time.Time
	payload             []byte
	activePayload       []byte
	combinedPayload     []byte
	fullAt, summaryAt   time.Time
	fullKey, summaryKey string
	history             []map[string]any
	historyPages        map[[2]int]publicHistoryPage
	historyTotal        int64
	historyPage         int
	historyLimit        int
	runToday            publicRun
	runYesterday        publicRun
	hourlySuccess       []db.PublicHourlySuccessPoint
	hourlySuccessAt     time.Time
	hourlySuccessHour   int64
	hourlySuccessRev    uint64
	leaderboard         map[string]any
	players             []db.PublicPlayerStats
	playersDayStart     int64
	personalCache       map[string]personalDataCacheEntry
	historyKey          string
	historyOK           bool
	nodes               int

	activeRev     uint64
	activeWindow  [activeDeltaWindowSize]*activeWindowEntry
	activeLast    *activeWindowEntry
	summaryRevSeq uint64
	summarySlots  map[[2]int]*cachedPublicSummarySlot
	pageRevState  map[[2]int]summaryPageRev

	activeSnap atomic.Pointer[cachedPublicActiveSnapshot]
	activeSF   singleflight.Group
	fullSF     singleflight.Group
}

func (c *publicStatusCache) invalidate() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.mu.Lock()
	c.fullAt = time.Time{}
	c.combinedPayload = nil
	c.summarySlots = nil
	c.mu.Unlock()
}

func (c *publicStatusCache) invalidateAll() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.mu.Lock()
	c.fullAt = time.Time{}
	c.historyAt = time.Time{}
	c.historyPages = nil
	c.summaryAt = time.Time{}
	c.personalCache = nil
	c.combinedPayload = nil
	c.summarySlots = nil
	c.shrinkPageRevStateLocked(summarySlotsMax)
	c.mu.Unlock()
}

func (c *publicStatusCache) invalidateNicknames() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.mu.Lock()
	c.nicknamesAt = time.Time{}
	c.fullAt = time.Time{}
	c.historyAt = time.Time{}
	c.summaryAt = time.Time{}
	c.combinedPayload = nil
	c.summarySlots = nil
	c.mu.Unlock()
}

func newPublicStatusCache() *publicStatusCache {
	p := &publicStatusCache{}
	if _, err := rand.Read(p.salt[:]); err != nil {
		panic("cannot initialize anonymous status IDs")
	}
	var bootBytes [8]byte
	if _, err := rand.Read(bootBytes[:]); err != nil {
		panic("cannot initialize status boot id")
	}
	p.bootID = hex.EncodeToString(bootBytes[:])
	return p
}

type publicRun struct {
	AvgTPS     *float64 `json:"avg_tps"`
	TPSSamples int64    `json:"tps_samples"`

	Since        int64    `json:"since"`
	StartedAt    int64    `json:"started_at"`
	Requests     int64    `json:"requests"`
	Success      int64    `json:"success"`
	Errors       int64    `json:"errors"`
	Canceled     int64    `json:"canceled"`
	Intercepted  int64    `json:"intercepted"`
	Tokens       int64    `json:"tokens"`
	PromptTokens int64    `json:"prompt_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CachedTokens int64    `json:"cached_tokens"`
	CostUSD      *float64 `json:"cost_usd"`
	CostCNY      *float64 `json:"cost_cny"`
	AvgTotalMs   float64  `json:"avg_total_ms"`
	AvgFirstMs   float64  `json:"avg_first_ms"`
	AvgAttemptMs float64  `json:"avg_attempt_ms"`
}

func publicRunFromWindowSummary(w db.PublicWindowSummary, sinceMs int64) publicRun {
	return publicRun{
		AvgTPS:       w.AvgTPS,
		TPSSamples:   w.TPSSamples,
		Since:        sinceMs,
		Requests:     w.Requests,
		Success:      w.Success,
		Errors:       w.Errors,
		Canceled:     w.Canceled,
		Intercepted:  w.Intercepted,
		Tokens:       w.Tokens,
		PromptTokens: w.PromptTokens,
		OutputTokens: w.OutputTokens,
		CachedTokens: w.CachedTokens,
		CostUSD:      w.CostUSD,
		CostCNY:      w.CostCNY,
		AvgTotalMs:   w.AvgTotalMs,
		AvgFirstMs:   w.AvgFirstMs,
		AvgAttemptMs: w.AvgAttemptMs,
	}
}

func publicBattleDayStart(now time.Time) time.Time {
	loc := tz.Location()
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 8, 0, 0, 0, loc)
	if local.Before(start) {
		return start.AddDate(0, 0, -1)
	}
	return start
}

func publicBattleYesterdayStart(now time.Time) time.Time {
	return publicBattleDayStart(now).AddDate(0, 0, -1)
}

func (s *Server) publicStatusPageJSON(onlyActive bool, page, limit int) []byte {
	encoded := s.publicStatusResponseEncoded(publicStatusQuery{
		onlyActive: onlyActive,
		page:       page,
		limit:      limit,
	})
	if encoded == nil {
		return []byte(`{"error":{"message":"status unavailable"}}`)
	}
	return encoded.raw
}

func (s *Server) publicStatusResponseEncoded(q publicStatusQuery) *encodedStatusPayload {
	page, limit := q.page, q.limit
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	q.page, q.limit = page, limit

	hasDrainingPeer := s.peer != nil && s.peer.HasDrainingPeer()
	now := time.Now()
	cfg := s.mw.cfg
	ps := cfg.PublicService()
	cache := s.status
	nodeFilter := config.PublicNodeNameFilter(cfg)
	activeSelected := config.PublicFields(cfg, true)
	showUser := showPublicUser(cfg)
	activeKey := strings.Join(activeSelected, ",") + "|" + nodeFilter + "|" + strconv.FormatBool(showUser)

	ensureActive := func() *cachedPublicActiveSnapshot {
		if !hasDrainingPeer {
			if snap := cache.activeSnap.Load(); snap != nil && snap.key == activeKey && now.Sub(snap.at) < time.Second {
				return snap
			}
		}
		sfKey := activeKey
		if hasDrainingPeer {
			sfKey += "|peer"
		}
		res, _, _ := cache.activeSF.Do(sfKey, func() (any, error) {
			var peerSnap *peerStateSnapshot
			if hasDrainingPeer {
				peerSnap = s.peer.CachedPeerState()
			}
			tNow := time.Now()
			if !hasDrainingPeer {
				if snap := cache.activeSnap.Load(); snap != nil && snap.key == activeKey && tNow.Sub(snap.at) < time.Second {
					return snap, nil
				}
			}
			return s.rebuildPublicActiveSnapshot(tNow, activeKey, nodeFilter, showUser, peerSnap), nil
		})
		return res.(*cachedPublicActiveSnapshot)
	}

	activeSnap := ensureActive()
	if q.onlyActive {
		return cache.buildActivePartEncoded(activeSnap, q)
	}

	showLobbyNotice := config.PublicLobbyNoticeEnabled(cfg)
	lobbyNotice := ""
	if showLobbyNotice {
		lobbyNotice = config.PublicLobbyNotice(cfg)
	}
	pauseUnfocused := config.PublicPauseWhenUnfocused(cfg)
	selected := config.PublicFields(cfg, false)
	selectionKey := strings.Join(selected, ",") + "|" + nodeFilter
	tzName := tz.Name()
	tzLabel := tz.OffsetLabel(now)
	dayStartTime := publicBattleDayStart(now)
	dayStart := dayStartTime.Unix()
	yesterdayStart := dayStartTime.AddDate(0, 0, -1).Unix()
	currentHour := (now.Unix() / 3600) * 3600
	var statsRev uint64
	if store := s.admin.deps.Stats; store != nil {
		statsRev = store.StatsRevision()
	}
	ex := config.PublicExpressSettings(cfg)
	modelQueueTimeouts, queueTimeoutsKey := buildModelQueueTimeouts(cfg)
	peerVersion := ""
	if s.peer != nil {
		peerVersion = s.peer.Version()
	}

	cache.mu.Lock()
	refreshNicknamesLocked(cache, s.admin.deps.Stats, now)
	nickStamp := cache.nicknamesAt.UnixNano()
	pageKey := [2]int{page, limit}
	configFP := buildPublicConfigFingerprint(cfg, peerVersion, ps, ex, showLobbyNotice, lobbyNotice, pauseUnfocused, queueTimeoutsKey, nickStamp, tzName, tzLabel)
	fullKey := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%s|%s",
		selectionKey, activeKey, page, limit, dayStart, currentHour, statsRev, tzName, configFP)
	var cachedSlot *cachedPublicSummarySlot
	var nodes int
	if !hasDrainingPeer && cache.summarySlots != nil {
		if slot := cache.summarySlots[pageKey]; slot != nil &&
			slot.fullKey == fullKey &&
			now.Sub(slot.at) < 5*time.Second &&
			now.Sub(cache.nodesAt) < 5*time.Second {
			slot.touch(now)
			cachedSlot = slot
			nodes = cache.nodes
		}
	}
	cache.mu.Unlock()

	if cachedSlot == nil {
		sfFullKey := fullKey
		if hasDrainingPeer {
			sfFullKey += "|peer"
		}
		type summaryBuildResult struct {
			slot  *cachedPublicSummarySlot
			nodes int
		}
		res, _, _ := cache.fullSF.Do(sfFullKey, func() (any, error) {
			slot, availNodes := s.rebuildPublicSummarySlot(
				page, limit, selected, selectionKey, fullKey, nodeFilter, showUser,
				lobbyNotice, dayStart, yesterdayStart, currentHour, statsRev, ps, ex, peerVersion, modelQueueTimeouts, tzName, tzLabel,
			)
			return summaryBuildResult{slot: slot, nodes: availNodes}, nil
		})
		built := res.(summaryBuildResult)
		cachedSlot = built.slot
		nodes = built.nodes
	}

	run := stats.PublicRunSnapshot()
	pubRun := publicRun{
		AvgTPS: run.AvgTPS, TPSSamples: run.TPSSamples, Since: run.Since, StartedAt: run.StartedAt,
		Requests: run.Requests, Success: run.Success, Errors: run.Errors, Canceled: run.Canceled,
		Intercepted: run.Intercepted,
		Tokens:      run.TotalTokens, AvgTotalMs: run.AvgTotalMs, AvgFirstMs: run.AvgUpstreamTTFBMs,
		AvgAttemptMs: run.AvgAttemptTTFBMs, PromptTokens: run.PromptTokens, OutputTokens: run.CandidatesTokens,
		CachedTokens: run.CachedTokens, CostUSD: run.CostUSD, CostCNY: run.CostCNY,
	}
	return cache.buildFullCombinedEncoded(cachedSlot, activeSnap, pubRun, nodes, q)
}

func (s *Server) rebuildPublicActiveSnapshot(now time.Time, activeKey, nodeFilter string, showUser bool, peerSnap *peerStateSnapshot) *cachedPublicActiveSnapshot {
	cache := s.status
	cfg := s.mw.cfg
	cache.mu.Lock()
	refreshNicknamesLocked(cache, s.admin.deps.Stats, now)
	nicknames := make(map[string]string, len(cache.nicknames))
	for k, v := range cache.nicknames {
		nicknames[k] = v
	}
	salt := cache.salt
	bootID := cache.bootID
	cache.mu.Unlock()

	activeColumns := config.SelectedPublicColumns(cfg, true)
	hasStatusCol := false
	for _, col := range activeColumns {
		if col.ID == "state" || col.ID == "raw_status" {
			hasStatusCol = true
			break
		}
	}

	var active []stats.ActiveRequest
	var recentWinners []stats.RecentWinner
	if s.peer != nil {
		active, recentWinners = s.peer.MergePublicWithPeer(peerSnap)
	} else {
		active = stats.PublicRequests()
		recentWinners = stats.RecentWinners()
	}
	liveCount, outputCount := 0, 0
	for _, a := range active {
		if a.FinishedAt == 0 {
			liveCount++
			if publicStatusCountsAsOutputting(a) {
				outputCount++
			}
		}
	}
	list := make([]map[string]any, 0, len(active))
	rowSnaps := make([]*activeRowSnap, 0, len(active))
	rowByKey := make(map[string]*activeRowSnap, len(active))
	order := make([]string, 0, len(active))
	hasFrozenElapsedSync := false
	upstreams, first, retries, limits := 0, 0, 0, 0
	for _, item := range active {
		hash := hmac.New(sha256.New, salt[:])
		_, _ = hash.Write([]byte(item.ReqID))
		id := hex.EncodeToString(hash.Sum(nil)[:6])
		if len(activeColumns) > 0 {
			rowKey := id
			if _, dup := rowByKey[rowKey]; dup {
				for seq := 1; ; seq++ {
					cand := fmt.Sprintf("%s#%d", id, seq)
					if _, exists := rowByKey[cand]; !exists {
						rowKey = cand
						break
					}
				}
			}
			row := formatPublicActiveRow(item, id, activeColumns, nodeFilter, nicknames)
			if rowKey != id {
				row["_k"] = rowKey
			}
			needsFrozenSync := !hasStatusCol && item.FinishedAt != 0 && row["finished_at"] == nil && row["finish_reason"] == nil && row["elapsed_ms"] != nil
			if needsFrozenSync {
				hasFrozenElapsedSync = true
			}
			rs := &activeRowSnap{
				key:                    rowKey,
				row:                    row,
				bizHash:                computeActiveRowBizHash(item, row, hasStatusCol),
				needsFrozenElapsedSync: needsFrozenSync,
			}
			list = append(list, row)
			rowSnaps = append(rowSnaps, rs)
			rowByKey[rowKey] = rs
			order = append(order, rowKey)
		}
		upstreams += item.UpstreamProgress.Active
		first += item.UpstreamProgress.FirstData
		if item.ExpressAttempts > 1 {
			retries += item.ExpressAttempts - 1
		}
		limits += item.Express429
	}
	winners := []map[string]any{}
	for _, winner := range recentWinners {
		hash := hmac.New(sha256.New, salt[:])
		_, _ = hash.Write([]byte(winner.ReqID))
		expiresAt := int64(0)
		if winner.FinishedAt > 0 {
			expiresAt = winner.FinishedAt + 60000
		}
		var name any = "神秘选手"
		if showUser {
			name = publicDisplayValue("username", winner.Username, nodeFilter)
			if nickname := nicknames[winner.Username]; nickname != "" {
				name = nickname
			}
		}
		winners = append(winners, map[string]any{"id": hex.EncodeToString(hash.Sum(nil)[:6]), "username": name, "model": publicModel(winner.Model), "first_ms": winner.FirstMs, "won_at": winner.WonAt, "finished_at": winner.FinishedAt, "expires_at": expiresAt})
	}

	counts := map[string]int{
		"active_count": liveCount, "racing_count": liveCount - outputCount, "output_count": outputCount,
		"upstream_count": upstreams, "first_data_count": first, "active_retries": retries, "active_429": limits,
	}
	orderHash := hashOrderSlice(order)
	winnersHash, _ := hashJSONValue(winners)
	columnsHash, _ := hashJSONValue(activeColumns)
	contentHash := computeActiveSnapshotContentHash(rowSnaps, orderHash, winnersHash, columnsHash, counts, activeKey)
	updatedAt := now.UnixMilli()

	// 在 cache.mu 保护下分配/复用单调版本号并更新 16 槽环形窗口（窗口节点仅包含不可变业务字段，锁外执行 JSON 与 Gzip）。
	cache.mu.Lock()
	if cache.activeRev == 0 || cache.activeLast == nil || cache.activeLast.contentHash != contentHash {
		cache.activeRev++
		entry := &activeWindowEntry{
			rev:         cache.activeRev,
			rowByKey:    rowByKey,
			order:       order,
			orderHash:   orderHash,
			winnersHash: winnersHash,
			columnsHash: columnsHash,
			contentHash: contentHash,
		}
		cache.activeWindow[entry.rev%activeDeltaWindowSize] = entry
		cache.activeLast = entry
	}
	rev := cache.activeRev
	cache.mu.Unlock()

	snap := &cachedPublicActiveSnapshot{
		at:             now,
		key:            activeKey,
		rev:            rev,
		bootID:         bootID,
		updatedAt:      updatedAt,
		counts:         counts,
		rows:           list,
		rowSnaps:       rowSnaps,
		rowByKey:       rowByKey,
		order:          order,
		orderHash:      orderHash,
		winners:        winners,
		winnersHash:    winnersHash,
		activeColumns:        activeColumns,
		columnsHash:          columnsHash,
		hasLiveTicking:       liveCount > 0,
		hasFrozenElapsedSync: hasFrozenElapsedSync,
		contentHash:          contentHash,
	}

	activeData := map[string]any{
		"boot_id":          bootID,
		"active_rev":       rev,
		"updated_at":       updatedAt,
		"active":           list,
		"active_columns":   activeColumns,
		"winners":          winners,
		"active_count":     counts["active_count"],
		"racing_count":     counts["racing_count"],
		"output_count":     counts["output_count"],
		"upstream_count":   counts["upstream_count"],
		"first_data_count": counts["first_data_count"],
		"active_retries":   counts["active_retries"],
		"active_429":       counts["active_429"],
	}
	activePayload, _ := json.Marshal(activeData)
	snap.payload = activePayload
	snap.fullEncoded = newEncodedStatusPayload(activePayload, computeActiveETag("active-compat", bootID, snap, 0))

	activeData["full_active"] = true
	fallbackPayload, _ := json.Marshal(activeData)
	snap.fallbackEncoded = newEncodedStatusPayload(fallbackPayload, computeActiveETag("active-fb", bootID, snap, 0))

	cache.mu.Lock()
	cache.activePayload = activePayload
	cache.combinedPayload = nil
	cache.mu.Unlock()
	cache.activeSnap.Store(snap)
	return snap
}

func (s *Server) rebuildPublicSummarySlot(
	page, limit int,
	selected []string,
	selectionKey, fullKey, nodeFilter string,
	showUser bool,
	lobbyNotice string,
	dayStart, yesterdayStart, currentHour int64,
	statsRev uint64,
	ps config.EffectivePublicService,
	ex config.ExpressSettings,
	peerVersion string,
	modelQueueTimeouts []map[string]any,
	tzName, tzLabel string,
) (*cachedPublicSummarySlot, int) {
	now := time.Now()
	cfg := s.mw.cfg
	cache := s.status
	cache.mu.Lock()
	defer cache.mu.Unlock()

	refreshNicknamesLocked(cache, s.admin.deps.Stats, now)
	pageKey := [2]int{page, limit}
	if cache.summarySlots != nil {
		if slot := cache.summarySlots[pageKey]; slot != nil &&
			slot.fullKey == fullKey &&
			now.Sub(slot.at) < 5*time.Second &&
			now.Sub(cache.historyAt) < 5*time.Second &&
			now.Sub(cache.summaryAt) < 5*time.Second &&
			now.Sub(cache.nodesAt) < 5*time.Second {
			slot.touch(now)
			return slot, cache.nodes
		}
	}

	historyColumns := config.SelectedPublicColumns(cfg, false)
	if now.Sub(cache.nodesAt) >= 5*time.Second {
		cache.nodes = 0
		if s.public != nil {
			cache.nodes = s.public.AvailableCount()
		}
		cache.nodesAt = now
	}
	since24h := now.Unix() - 86400
	historyKey := fmt.Sprintf("%s|%d", selectionKey, statsRev)
	if cache.historyPages == nil || now.Sub(cache.historyAt) >= 5*time.Second || historyKey != cache.historyKey {
		cache.historyPages = make(map[[2]int]publicHistoryPage)
		cache.historyAt, cache.historyKey = now, historyKey
	}
	result, cached := cache.historyPages[pageKey]
	cache.historyOK = true
	if !cached {
		result.page = 1
		if store := s.admin.deps.Stats; store != nil && len(selected) > 0 {
			queryFields, keepInterceptField := withPublicInterceptQueryField(selected)
			rows, total, err := store.PublicRecentPage(queryFields, since24h, page, limit)
			cache.historyOK = err == nil
			if err == nil {
				formatPublicHistoryRowsWithIntercept(rows, nodeFilter, cache.nicknames, keepInterceptField, s.admin.deps.IR)
				result = publicHistoryPage{rows: rows, total: total, page: min(page, max(1, int((total+int64(limit)-1)/int64(limit))))}
			}
		}
		if cache.historyOK && len(cache.historyPages) < 8 {
			cache.historyPages[pageKey] = result
		}
	}
	cache.history, cache.historyTotal, cache.historyPage, cache.historyLimit = result.rows, result.total, result.page, limit
	summaryKey := fmt.Sprintf("%t|%s|%d|%d|%d", showUser, nodeFilter, dayStart, yesterdayStart, statsRev)
	if cache.summaryAt.IsZero() || now.Sub(cache.summaryAt) >= 5*time.Second || summaryKey != cache.summaryKey {
		cache.runToday = publicRun{Since: dayStart * 1000}
		cache.runYesterday = publicRun{Since: yesterdayStart * 1000}
		cache.leaderboard = emptyPublicLeaderboard()
		if store := s.admin.deps.Stats; store != nil {
			if daily, err := store.PublicSummarySince(dayStart); err == nil {
				cache.runToday = publicRunFromWindowSummary(daily, dayStart*1000)
			}
			if yesterday, err := store.PublicSummaryBetween(yesterdayStart, dayStart); err == nil {
				cache.runYesterday = publicRunFromWindowSummary(yesterday, yesterdayStart*1000)
			}
			if players, err := store.PublicPlayerStatsSince(dayStart); err == nil {
				cache.players = players
				cache.playersDayStart = dayStart
				cache.leaderboard = buildPublicLeaderboard(players, showUser, nodeFilter, cache.salt[:], cache.nicknames)
			}
		}
		cache.summaryAt, cache.summaryKey = now, summaryKey
	}
	const hourlySuccessHours = 72
	startHour := currentHour - int64(hourlySuccessHours-1)*3600
	if cache.hourlySuccess == nil || cache.hourlySuccessHour != currentHour || cache.hourlySuccessRev != statsRev || now.Sub(cache.hourlySuccessAt) >= 30*time.Second {
		if store := s.admin.deps.Stats; store != nil {
			if buckets, err := store.PublicHourlySuccessWindow(startHour, hourlySuccessHours); err == nil {
				cache.hourlySuccess = buckets
				cache.hourlySuccessAt = now
				cache.hourlySuccessHour = currentHour
				cache.hourlySuccessRev = statsRev
			} else if cache.hourlySuccess == nil {
				cache.hourlySuccess = emptyHourlySuccessWindow(startHour, hourlySuccessHours)
				cache.hourlySuccessHour = currentHour
			}
		} else {
			cache.hourlySuccess = emptyHourlySuccessWindow(startHour, hourlySuccessHours)
			cache.hourlySuccessAt = now
			cache.hourlySuccessHour = currentHour
			cache.hourlySuccessRev = statsRev
		}
	}
	historyRows := cache.history
	if historyRows == nil {
		historyRows = []map[string]any{}
	}

	slowData := map[string]any{
		"timezone":                      tzName,
		"timezone_label":                tzLabel,
		"history_available":             cache.historyOK,
		"outbound_mode":                 ps.Mode,
		"success_rate_include_canceled": ps.StatusSuccessRateIncludeCanceled,
		"run_today":                     cache.runToday,
		"run_yesterday":                 cache.runYesterday,
		"hourly_success_72h":            map[string]any{"timezone": tzName, "timezone_label": tzLabel, "hours": hourlySuccessHours, "buckets": cache.hourlySuccess},
		"leaderboard":        cache.leaderboard,
		"policy":             map[string]any{"version": peerVersion, "outbound_mode": ps.Mode, "location": ex.Location, "locations": ex.LocationList(), "enabled": ex.Enabled, "retry_interval_seconds": ex.RetryIntervalSeconds, "switch_after_429": ex.SwitchAfter429, "attempt_wait_timeout_seconds": ex.AttemptWaitTimeoutSeconds, "model_queue_timeouts": modelQueueTimeouts, "stream_idle_timeout_seconds": ex.StreamIdleTimeoutSeconds, "response_idle_timeout_seconds": ex.ResponseIdleTimeoutSeconds, "winner_timeout_seconds": cfg.WinnerTimeoutSeconds(), "max_concurrent": cfg.MaxConcurrent(), "thinking_level": cfg.DefaultThinkingLevel(), "tool_name": publicToolLabel(cfg)},
		"features": map[string]any{
			"credentials_page": ps.CredentialsPageEnabled,
			"personal_stats":   ps.PersonalStatsEnabled,
		},
		"appearance":      publicAppearance(cfg),
		"lobby_notice":    lobbyNotice,
		"table_layout":    config.PublicTableLayout(cfg),
		"refresh":         map[string]any{"pause_when_unfocused": config.PublicPauseWhenUnfocused(cfg)},
		"history":         historyRows,
		"history_total":   cache.historyTotal,
		"history_page":    cache.historyPage,
		"history_limit":   cache.historyLimit,
		"history_columns": historyColumns,
	}
	// 计算不含 history_updated_at 的慢变内容实质哈希，确保每 5 秒刷新时间戳不引起无意义的 summary_rev 跳动。
	slowHash, _ := hashJSONValue(slowData)

	if cache.pageRevState == nil {
		cache.pageRevState = make(map[[2]int]summaryPageRev, 4)
	}
	prevRev, hasPrev := cache.pageRevState[pageKey]
	var summaryRev uint64
	if hasPrev && prevRev.slowHash == slowHash && prevRev.summaryRev > 0 {
		summaryRev = prevRev.summaryRev
		prevRev.lastUsed = now.UnixNano()
		cache.pageRevState[pageKey] = prevRev
	} else {
		if !hasPrev {
			cache.evictPageRevStateLocked()
		}
		cache.summaryRevSeq++
		summaryRev = cache.summaryRevSeq
		cache.pageRevState[pageKey] = summaryPageRev{slowHash: slowHash, summaryRev: summaryRev, lastUsed: now.UnixNano()}
	}

	slowData["history_updated_at"] = cache.historyAt.UnixMilli()
	slowFullBytes, _ := json.Marshal(slowData)
	var slowNoBrace []byte
	if len(slowFullBytes) > 2 {
		slowNoBrace = slowFullBytes[1 : len(slowFullBytes)-1]
	}

	slot := &cachedPublicSummarySlot{
		pageKey:         pageKey,
		at:              now,
		fullKey:         fullKey,
		slowHash:        slowHash,
		summaryRev:      summaryRev,
		slowJSONNoBrace: slowNoBrace,
	}
	slot.touch(now)

	if cache.summarySlots == nil {
		cache.summarySlots = make(map[[2]int]*cachedPublicSummarySlot, 4)
	}
	if _, exists := cache.summarySlots[pageKey]; !exists {
		cache.evictSummarySlotsLocked()
	}
	cache.summarySlots[pageKey] = slot
	cache.payload = slowFullBytes
	cache.fullAt, cache.fullKey = now, fullKey
	cache.combinedPayload = nil
	return slot, cache.nodes
}

func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	isBackground := r.URL.Path == "/status/background" || r.URL.Path == "/status/background.jpg"
	if isBackground {
		if !ps.StatusPageEnabled && !ps.CredentialsPageEnabled {
			writeJSON(w, http.StatusNotFound, adminErr("not found"))
			return
		}
	} else if !ps.StatusPageEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "状态页仅允许 GET/HEAD")
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == "/status/data" {
		if ps.DiscordAuth.Enabled && ps.DiscordAuth.RequireOnStatusPage && s.discordAuth != nil {
			authState := s.discordAuth.resolveBrowserState(nil, r, ps, "/status", false, true, false)
			if !authState.Verified {
				writeDiscordStatusGateError(w, authState)
				return
			}
		}
		if viewer := r.Header.Get("X-Arena-Viewer"); viewer != "" && s.viewers != nil {
			s.viewers.count(viewer, time.Now())
		}
		q := parsePublicStatusQuery(r)
		encoded := s.publicStatusResponseEncoded(q)
		writeEncodedStatusResponse(w, r, encoded)
		return
	}
	if isBackground {
		serveBackgroundRequest(w, r, s.mw.cfg, r.URL.Path == "/status/background.jpg")
		return
	}
	if asset, ok := publicAssetsFor(s.mw.cfg)[r.URL.Path]; ok {
		servePublicAsset(w, r, asset)
		return
	}
	data, err := readPublicPageAsset(s.mw.cfg, "public-status.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data = renderPublicPageHTML(data, s.mw.cfg)
	effectiveReturnTo := sanitizeStatusPageReturnTo(r.URL.Query().Get("return_to"))
	var gate discordAuthPageState
	if s.discordAuth != nil {
		gate = s.discordAuth.resolveBrowserState(w, r, ps, effectiveReturnTo, false, true, true)
	} else {
		req := ps.DiscordAuth.Enabled && ps.DiscordAuth.RequireOnStatusPage
		loginURL := "/auth/discord/login?return_to=%2Fstatus"
		if effectiveReturnTo == "/credentials" {
			loginURL = "/auth/discord/login?return_to=%2Fcredentials"
		}
		gate = discordAuthPageState{
			Enabled:                       ps.DiscordAuth.Enabled,
			Required:                      &req,
			CustomNotice:                  ps.DiscordAuth.CustomNotice,
			LoginURL:                      loginURL,
			RequireOnNicknameBinding:      ps.DiscordAuth.RequireOnNicknameBinding,
			ShowHeaderWhenUnauthenticated: ps.DiscordAuth.ShowHeaderWhenUnauthenticated,
			Timezone:                      tz.Name(),
			TimezoneLabel:                 tz.OffsetLabel(tz.Now()),
		}
	}
	if gate.Timezone == "" {
		gate.Timezone = tz.Name()
	}
	if gate.TimezoneLabel == "" {
		gate.TimezoneLabel = tz.OffsetLabel(tz.Now())
	}
	gatePayload := struct {
		discordAuthPageState
		CredentialNotice string `json:"credential_notice,omitempty"`
	}{
		discordAuthPageState: gate,
		CredentialNotice:     config.PublicCredentialNotice(s.mw.cfg),
	}
	encodedGate, _ := json.Marshal(gatePayload)
	if !ps.CredentialsPageEnabled {
		data = bytes.Replace(data, []byte(`<a id="navCredentialsLink"`), []byte(`<a id="navCredentialsLink" hidden`), 1)
	}
	if effectiveReturnTo == "/credentials" {
		data = bytes.Replace(data, []byte(`href="/auth/discord/login?return_to=%2Fstatus"`), []byte(`href="/auth/discord/login?return_to=%2Fcredentials"`), 1)
	}
	if gate.Required != nil && *gate.Required && !gate.Verified {
		data = bytes.Replace(data, []byte(`<div id="statusContent">`), []byte(`<div id="statusContent" hidden>`), 1)
		data = bytes.Replace(data, []byte(`<span class="live-status" id="liveBadge">`), []byte(`<span class="live-status" id="liveBadge" hidden>`), 1)
		data = bytes.Replace(data, []byte(`<button class="btn btn-sm" id="refresh"`), []byte(`<button class="btn btn-sm" id="refresh" hidden`), 1)
		data = bytes.Replace(data, []byte(`<button class="btn ghost btn-sm" id="pause"`), []byte(`<button class="btn ghost btn-sm" id="pause" hidden`), 1)
		data = applyDiscordGateHeaderSSR(data, gate.ShowHeaderWhenUnauthenticated)
	}
	if bytes.Contains(data, []byte("{{PUBLIC_STATUS_GATE}}")) {
		data = bytes.ReplaceAll(data, []byte("{{PUBLIC_STATUS_GATE}}"), encodedGate)
	} else if bytes.Contains(data, []byte("</head>")) {
		tag := append([]byte(`<script id="publicStatusGate" type="application/json">`), encodedGate...)
		tag = append(tag, []byte("</script>\n</head>")...)
		data = bytes.Replace(data, []byte("</head>"), tag, 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' https: data:; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
}

func writeDiscordStatusGateError(w http.ResponseWriter, authState discordAuthPageState) {
	msg := authState.Reason
	if msg == "" {
		msg = discordReasonText("not_logged_in")
	}
	rc := authState.ReasonCode
	if rc == "" {
		rc = "not_logged_in"
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error": map[string]any{
			"message":     msg,
			"code":        "discord_auth_required",
			"reason_code": rc,
		},
	})
}

func (s *Server) handlePublicPersonalStatusGated(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.PersonalStatsEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	if ps.DiscordAuth.Enabled && ps.DiscordAuth.RequireOnStatusPage && s.discordAuth != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		authState := s.discordAuth.resolveBrowserState(nil, r, ps, "/status", false, true, false)
		if !authState.Verified {
			writeDiscordStatusGateError(w, authState)
			return
		}
	}
	s.handlePublicPersonalStatus(w, r)
}

func selectPublicFields(row map[string]any, columns []config.PublicField) map[string]any {
	out := make(map[string]any, len(columns))
	for _, column := range columns {
		out[column.ID] = row[column.ID]
	}
	return out
}

// 公开展示内容统一脱敏凭据信息，节点地址仅保留主机与端口。
var publicSecretPattern = regexp.MustCompile(`(?i)((?:vxe1|vx1|vpriv1)\.[A-Za-z0-9_-]{8,}|dp1\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|AQ\.[A-Za-z0-9_-]{16,}|AIza[A-Za-z0-9_-]{16,}|sk-[A-Za-z0-9_-]{16,}|Bearer\s+[^\s"<>]+|[a-z][a-z0-9+.-]*://[^\s/@]+@)`)

func sanitizePublicValue(field string, value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	if field == "model" {
		return publicModel(s)
	}
	if field == "channel" {
		return publicChannel(s)
	}
	if field == "node_address" {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		return u.Host
	}
	return publicSecretPattern.ReplaceAllString(s, "[已隐藏凭据]")
}

func formatQueueTimeoutLabel(sec int, set bool, streaming bool) string {
	if !streaming || !set || sec < 0 {
		return "-"
	}
	if sec == 0 {
		return "不限"
	}
	return fmt.Sprintf("%d 秒", sec)
}

func formatCacheHitRate(promptTokens, cachedTokens int64) string {
	if promptTokens > 0 {
		return fmt.Sprintf("%.1f%%", 100*float64(cachedTokens)/float64(promptTokens))
	}
	return "-"
}

func formatThoughtRatio(thoughtTokens, outputTokens int64) string {
	if thoughtTokens+outputTokens > 0 {
		return fmt.Sprintf("%.1f%%", 100*float64(thoughtTokens)/float64(thoughtTokens+outputTokens))
	}
	return "-"
}

func activeBrewingMs(a stats.ActiveRequest) any {
	if a.UpstreamTTFBMs <= 0 {
		return nil
	}
	if a.FinishedAt != 0 || a.OutputStarted {
		return max(int64(0), a.TTFBMs-a.UpstreamTTFBMs)
	}
	return max(int64(0), a.ElapsedMs-a.UpstreamTTFBMs)
}

func activeRetryWaitMs(a stats.ActiveRequest) any {
	if a.UpstreamTTFBMs > 0 && a.AttemptTTFBMs > 0 {
		return max(int64(0), a.UpstreamTTFBMs-a.AttemptTTFBMs)
	}
	return nil
}

func nonEmptyOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func publicActiveExtras(a stats.ActiveRequest) map[string]any {
	var recordID any
	if a.RecordID > 0 {
		recordID = a.RecordID
	}
	httpStatus := a.ExpressHTTPStatus
	var finishReason any
	if a.FinishedAt != 0 {
		if a.FinalStatus != 0 {
			httpStatus = a.FinalStatus
		}
		isGracefulTimeout := a.Status == "超时收尾" || strings.TrimSpace(a.FinishReason) == "TIMEOUT_STOP"
		isLocalIntercept := a.Status == "请求非法"
		finishReason = publicFinishReasonFull(a.FinishReason, httpStatus, a.ErrorReason, a.ReviewTruncated, a.Status == "取消出字", isGracefulTimeout, isLocalIntercept)
	}
	thinkingStrength := a.ThinkingStrength
	if a.Channel == "anonymous" || thinkingStrength == "不知道" {
		thinkingStrength = ""
	}
	var credCount any
	if a.CredentialCount > 0 {
		credCount = a.CredentialCount
	}
	var nodeProto any
	if safeProto := transport.SafeProtocolOf(a.NodeProtocol, nil); safeProto != "" {
		nodeProto = safeProto
	}
	return map[string]any{
		"thinking_strength":      thinkingStrength,
		"record_id":              recordID,
		"active_id":              a.ID,
		"raw_status":             publicPVPStatus(a),
		"request_id":             a.ReqID,
		"username":               a.UseID,
		"api_key_name":           a.APIKeyName,
		"node_name":              a.NodeName,
		"requested_model":        a.RawModel,
		"channel":                a.Channel,
		"attempt_first_ms":       a.AttemptTTFBMs,
		"client_first_ms":        a.TTFBMs,
		"tps":                    a.TPS,
		"started_at":             a.StartedAt,
		"express_project":        a.ExpressProject,
		"express_group":          a.ExpressProject,
		"node_rate_limits":       a.ExpressNode429,
		"http_status":            httpStatus,
		"finish_reason":          finishReason,
		"tracking":               a.UpstreamProgress.Tracking,
		"express_first_data":     a.UpstreamProgress.ExpressFirstData,
		"success":                a.Success,
		"finished_at":            a.FinishedAt,
		"tried_nodes":            a.UpstreamProgress.TriedNodes,
		"pvp_attempts":           a.UpstreamProgress.Attempts,
		"current_wait_ms":        a.UpstreamProgress.CurrentWaitMs,
		"request_adjusted":       a.RequestAdjusted,
		"cost":                   map[string]any{"usd": a.CostUSD, "cny": a.CostCNY},
		"response_mode":          a.ResponseMode,
		"cached_tokens":          a.CachedTokens,
		"thought_tokens":         a.ThoughtTokens,
		"tool_input_tokens":      a.ToolInputTokens,
		"usage_source":           a.UsageSource,
		"cost_usd":               a.CostUSD,
		"cost_cny":               a.CostCNY,
		"exchange_rate":          a.ExchangeRate,
		"usage_metadata":         a.UsageMetadata,
		"cost_details":           a.CostDetails,
		"continuation_triggered": a.ContinuationTriggered,
		"continuation_segments":  a.ContinuationSegments,
		"family":                 nonEmptyOrNil(a.Family),
		"api_protocol":           nonEmptyOrNil(a.APIProtocol),
		"priority_headers":       a.PriorityHeaders,
		"search_grounding":       a.SearchGrounding,
		"takeover_mode":          a.TakeoverMode,
		"thought_keepalive":      a.ThoughtKeepalive,
		"signature_fallback":     a.SignatureFallback,
		"queue_timeout_sec":      formatQueueTimeoutLabel(a.QueueTimeoutSec, a.QueueTimeoutSet, a.Streaming),
		"express_location":       nonEmptyOrNil(a.ExpressLocation),
		"credential_count":       credCount,
		"outbound_mode":          nonEmptyOrNil(a.OutboundMode),
		"node_protocol":          nodeProto,
		"brewing_ms":             activeBrewingMs(a),
		"retry_wait_ms":          activeRetryWaitMs(a),
		"cache_hit_rate":         formatCacheHitRate(int64(a.PromptTok), int64(a.CachedTokens)),
		"uncached_prompt_tokens": max(0, a.PromptTok-a.CachedTokens),
		"thought_ratio":          formatThoughtRatio(int64(a.ThoughtTokens), int64(a.CandTok)),
	}
}

var publicBackgroundURL = regexp.MustCompile(`^url\(['"]?([^'")]+)['"]?\)$`)

var publicBackgroundFilename = regexp.MustCompile(`^background[0-9]+\.(?:jpg|jpeg|png|gif|webp)$`)

var defaultPublicBackground = sync.OnceValue(func() publicAsset {
	data, err := fs.ReadFile(admin.Assets, "assets/background.jpg")
	if err != nil {
		panic(err)
	}
	return publicAsset{"background.jpg", data, assetVersion(data)}
})

func localPublicBackground(cfg config.ConfigProvider, src string) (path, version string) {
	if src == "background.jpg" {
		return "", defaultPublicBackground().version
	}
	name, ok := strings.CutPrefix(src, "/assets/")
	if !ok || !publicBackgroundFilename.MatchString(name) {
		return "", ""
	}
	path = filepath.Join(filepath.Dir(cfg.ConfigDir()), "assets", name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	return path, assetVersion([]byte(fmt.Sprintf("%s:%d:%d", name, info.Size(), info.ModTime().UnixNano())))
}

func backgroundCSSForPrefix(cfg config.ConfigProvider, prefix string) string {
	bg := cfg.BackgroundImage()
	match := publicBackgroundURL.FindStringSubmatch(bg)
	if len(match) != 2 {
		return bg
	}
	if _, version := localPublicBackground(cfg, match[1]); version != "" {
		return "url('" + prefix + "/background.jpg?v=" + version + "')"
	}
	return "url('" + prefix + "/background')"
}

func publicBackgroundCSS(cfg config.ConfigProvider) string {
	return backgroundCSSForPrefix(cfg, "/status")
}

func adminBackgroundCSS(cfg config.ConfigProvider, r *http.Request) string {
	prefix := adminBaseFrom(r)
	if prefix == "" {
		prefix = "/admin"
	}
	return backgroundCSSForPrefix(cfg, prefix)
}

func publicAppearance(cfg config.ConfigProvider) map[string]any {
	m := map[string]any{
		"background_image":  publicBackgroundCSS(cfg),
		"font_size":         cfg.FontSize(),
		"font_color_type":   cfg.FontColorType(),
		"font_color":        cfg.FontColor(),
		"veil_opacity":      cfg.VeilOpacity(),
		"card_opacity":      cfg.CardOpacity(),
		"glass_blur":        cfg.GlassBlur(),
		"bg_brightness":     cfg.BgBrightness(),
		"bg_saturate":       cfg.BgSaturate(),
		"bg_blur":           cfg.BgBlur(),
		"bg_zoom":           cfg.BgZoom(),
		"bg_offset_x":       cfg.BgOffsetX(),
		"bg_offset_y":       cfg.BgOffsetY(),
		"bg_size":           cfg.BgSize(),
		"bg_position_x":     cfg.BgPositionX(),
		"bg_position":       cfg.BgPosition(),
		"card_radius":       cfg.CardRadius(),
		"credential_notice": config.PublicCredentialNotice(cfg),
	}
	appendExtraBgAppearanceFields(m, cfg)
	return m
}

func buildModelQueueTimeouts(cfg config.ConfigProvider) ([]map[string]any, string) {
	var baseModels []string
	var aliasMap map[string]string
	if cfg != nil {
		baseModels = cfg.BaseModels()
		aliasMap = cfg.AliasMap()
	} else {
		baseModels = config.BaseModels()
		aliasMap = config.AliasMap()
	}
	preferred := config.PreferredAliasByTarget(aliasMap)
	out := make([]map[string]any, 0)
	var keyParts []string
	seen := make(map[string]bool, len(baseModels))
	for _, rawID := range baseModels {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if mapped := aliasMap[id]; mapped != "" {
			id = mapped
		}
		normKey := config.NormalizeModelSpecKey(id)
		if normKey == "" || seen[normKey] {
			continue
		}
		seen[normKey] = true
		spec, _ := config.ResolveModelSpec(id)
		if spec.ExpressAttemptWaitSec <= 0 {
			continue
		}
		displayName := preferred[id]
		if displayName == "" {
			displayName = id
		}
		out = append(out, map[string]any{
			"model":   displayName,
			"seconds": spec.ExpressAttemptWaitSec,
		})
		keyParts = append(keyParts, displayName+":"+strconv.Itoa(spec.ExpressAttemptWaitSec))
	}
	return out, strings.Join(keyParts, ",")
}

func serveBackgroundRequest(w http.ResponseWriter, r *http.Request, cfg config.ConfigProvider, versioned bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	match := publicBackgroundURL.FindStringSubmatch(cfg.BackgroundImage())
	if len(match) != 2 {
		http.NotFound(w, r)
		return
	}
	src := match[1]
	path, version := localPublicBackground(cfg, src)
	if versioned {
		if version == "" || r.URL.RawQuery != "v="+version {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", versionedPublicCache)
	}
	if src == "background.jpg" {
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeContent(w, r, "background.jpg", time.Time{}, bytes.NewReader(defaultPublicBackground().data))
		return
	}
	if path != "" {
		http.ServeFile(w, r, path)
		return
	}
	u, err := url.Parse(src)
	if err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil {
		http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
		return
	}
	http.NotFound(w, r)
}

func publicToolLabel(cfg config.ConfigProvider) string {
	tool := config.DefaultForcedToolSettings()
	if cfg != nil {
		tool = cfg.ForcedToolSettings()
	}
	if tool.RandomSuffix {
		return tool.Name + "后附16位随机字符"
	}
	return tool.Name
}
func publicDisplayValue(field string, value any, nodeFilter string) any {
	if field == "raw_status" {
		if status, ok := value.(string); ok && (status == "成功" || status == "失败" || status == "已取消" || status == "取消出字" || status == "请求非法" || status == "超时收尾") {
			return publicPVPStatus(stats.ActiveRequest{Status: status})
		}
	}
	if raw, ok := value.(string); ok {
		if extracted, handled := extractPublicAuditField(field, raw, parsePublicAuditJSON); handled {
			return extracted
		}
	}
	if field == "cost" {
		if raw, ok := value.(string); ok {
			var cost map[string]any
			if json.Unmarshal([]byte(raw), &cost) == nil {
				return cost
			}
		}
		return value
	}
	if field == "finish_reason" {
		if raw, ok := value.(string); ok {
			var finish struct {
				Reason              string `json:"reason"`
				Status              int    `json:"status"`
				Error               string `json:"error"`
				ReviewTruncated     bool   `json:"review_truncated"`
				CanceledAfterOutput bool   `json:"canceled_after_output"`
				GracefulTimeout     bool   `json:"graceful_timeout"`
				LocalIntercept      bool   `json:"local_intercept"`
			}
			if json.Unmarshal([]byte(raw), &finish) == nil {
				return publicFinishReasonFull(finish.Reason, finish.Status, finish.Error, finish.ReviewTruncated, finish.CanceledAfterOutput, finish.GracefulTimeout, finish.LocalIntercept)
			}
		}
	}
	value = sanitizePublicValue(field, value)
	if field == "node_name" {
		if name, ok := value.(string); ok {
			for _, part := range strings.Split(nodeFilter, "\n") {
				part = strings.TrimSpace(part)
				if part != "" {
					name = strings.ReplaceAll(name, part, "")
				}
			}
			return strings.TrimSpace(name)
		}
	}
	return value
}

func publicFinishReason(reason string, status int, detail string, reviewTruncated, canceledAfterOutput bool) any {
	return publicFinishReasonFull(reason, status, detail, reviewTruncated, canceledAfterOutput, false, false)
}

func publicFinishReasonFull(reason string, status int, detail string, reviewTruncated, canceledAfterOutput, gracefulTimeout, localIntercept bool) any {
	trimmedReason := strings.TrimSpace(reason)
	trimmedDetail := strings.TrimSpace(detail)

	// 1. 超时收尾：保持简短中文标签与说明。
	if gracefulTimeout || trimmedReason == "TIMEOUT_STOP" {
		desc := sanitizePublicStatusPlainText(trimmedDetail)
		if desc == "" {
			desc = "已达到服务端设定的最大处理时长，已主动结束输出"
		}
		return map[string]any{"label": "超时收尾", "detail": desc}
	}

	// 2. 请求非法：输出一行三段式错误原文。
	if localIntercept {
		return map[string]any{
			"label":  "请求非法",
			"detail": formatPublicStatusUnifiedError(status, trimmedReason, trimmedDetail, true),
		}
	}

	label := map[string]string{
		"STOP":                    "正常完成",
		"MAX_TOKENS":              "达到输出上限",
		"SAFETY":                  "安全拦截",
		"RECITATION":              "版权拦截",
		"BLOCKLIST":               "屏蔽词拦截",
		"PROHIBITED_CONTENT":      "禁止内容",
		"SPII":                    "敏感个人信息",
		"MALFORMED_FUNCTION_CALL": "工具调用错误",
		"MALFORMED_RESPONSE":      "响应格式错误",
		"UNEXPECTED_TOOL_CALL":    "意外工具调用",
		"IMAGE_SAFETY":            "图片安全拦截",
	}[trimmedReason]

	// 3. 客户端断连 / 版本更新 / 出字取消 / 管理员取消 / 上游取消 / 499 用户取消：
	// 保持既有判定优先级（尤其管理员取消常伴随 status=499，须在 status==499 前判定）。
	switch {
	case trimmedDetail == downstreamWriteFailed:
		return map[string]any{"label": "客户端断连", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
	case trimmedDetail == errUpdateDrain.Error():
		return map[string]any{
			"label":  "版本更新",
			"detail": formatPublicStatusUnifiedError(http.StatusServiceUnavailable, trimmedReason, trimmedDetail, false),
		}
	case canceledAfterOutput:
		clean := strings.TrimPrefix(trimmedDetail, upstreamCanceledDetailPrefix)
		return map[string]any{"label": "出字取消", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+clean))}
	case trimmedDetail == errStoppedByAdmin.Error():
		return map[string]any{
			"label":  "管理员取消",
			"detail": formatPublicStatusUnifiedError(http.StatusServiceUnavailable, trimmedReason, trimmedDetail, false),
		}
	case strings.HasPrefix(trimmedDetail, upstreamCanceledDetailPrefix):
		clean := strings.TrimPrefix(trimmedDetail, upstreamCanceledDetailPrefix)
		return map[string]any{"label": "上游取消", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+clean))}
	case status == 499:
		return map[string]any{"label": "用户取消", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
	}

	// 5. 正常完成、达到输出上限、审查截断、200 安全拦截等：保持简短中文标签与说明。
	if reviewTruncated {
		return map[string]any{"label": "审查截断", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
	}
	lowerDetail := strings.ToLower(trimmedDetail)
	isStreamIncomplete := strings.Contains(lowerDetail, "stream ended without finish reason") ||
		strings.Contains(lowerDetail, "stream incomplete") ||
		strings.Contains(trimmedDetail, "上游流式连接意外中断")
	if status == http.StatusOK {
		switch {
		case isStreamIncomplete:
			return map[string]any{
				"label":  "意外中断",
				"detail": formatPublicStatusUnifiedError(http.StatusBadGateway, trimmedReason, trimmedDetail, false),
			}
		case strings.HasPrefix(lowerDetail, "safety block:"):
			return map[string]any{"label": "安全拦截", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
		case label != "":
			return map[string]any{"label": label, "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
		case trimmedReason != "" && trimmedReason != "FINISH_REASON_UNSPECIFIED":
			return map[string]any{"label": "其它原因结束", "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
		default:
			return map[string]any{"label": fmt.Sprintf("HTTP %d", status), "detail": sanitizePublicValue("error_reason", strings.TrimSpace(trimmedReason+" "+trimmedDetail))}
		}
	}

	// 6. 其余所有 4xx / 5xx 上游或服务端失败、504 重试超时、流式意外中断：输出一行标准四段式/三段式报错。
	if label == "" {
		if isStreamIncomplete {
			label = "意外中断"
		} else {
			label = fmt.Sprintf("HTTP %d", status)
		}
	}
	return map[string]any{
		"label":  label,
		"detail": formatPublicStatusUnifiedError(status, trimmedReason, trimmedDetail, false),
	}
}

// 复用 5 秒汇总快照并拼接最新的 1 秒在途请求快照。
func publicStatusResponse(cache *publicStatusCache) []byte {
	if cache.combinedPayload == nil && len(cache.payload) > 1 && len(cache.activePayload) > 1 {
		out := make([]byte, 0, len(cache.payload)+len(cache.activePayload))
		out = append(out, cache.payload[:len(cache.payload)-1]...)
		out = append(out, ',')
		out = append(out, cache.activePayload[1:]...)
		cache.combinedPayload = out
	}
	return cache.combinedPayload
}

func request429Total(a stats.ActiveRequest) int {
	if a.UpstreamProgress.Tracking {
		return a.UpstreamProgress.RateLimits
	}
	return a.Express429
}

func emptyHourlySuccessWindow(startHour int64, hours int) []db.PublicHourlySuccessPoint {
	out := make([]db.PublicHourlySuccessPoint, hours)
	for i := 0; i < hours; i++ {
		out[i].Hour = startHour + int64(i)*3600
	}
	return out
}

func emptyPublicLeaderboard() map[string]any {
	return map[string]any{
		"winners":     []map[string]any{},
		"rate_limits": []map[string]any{},
		"fastest":     []map[string]any{},
		"hardest":     []map[string]any{},
		"spending":    []map[string]any{},
	}
}

func buildPublicLeaderboard(players []db.PublicPlayerStats, showUser bool, nodeFilter string, salt []byte, nicknames map[string]string) map[string]any {
	if len(players) == 0 {
		return emptyPublicLeaderboard()
	}
	displayName := func(raw string) string {
		if showUser && raw != "" && raw != "anonymous" {
			if nickname := nicknames[raw]; nickname != "" {
				return nickname
			}
			val := fmt.Sprint(publicDisplayValue("username", raw, nodeFilter))
			if strings.TrimSpace(val) != "" {
				return val
			}
		}
		h := hmac.New(sha256.New, salt)
		_, _ = h.Write([]byte("player:" + raw))
		return "选手 #" + hex.EncodeToString(h.Sum(nil)[:2])
	}

	topN := func(eligible func(db.PublicPlayerStats) bool, score func(db.PublicPlayerStats) float64, ascending bool, fields func(db.PublicPlayerStats) map[string]any) []map[string]any {
		candidates := make([]db.PublicPlayerStats, 0, len(players))
		for _, player := range players {
			if eligible(player) {
				candidates = append(candidates, player)
			}
		}
		slices.SortFunc(candidates, func(left, right db.PublicPlayerStats) int {
			a, b := score(left), score(right)
			if a == b {
				return cmp.Compare(left.RawUser, right.RawUser)
			}
			if ascending {
				return cmp.Compare(a, b)
			}
			return cmp.Compare(b, a)
		})
		out := make([]map[string]any, 0, min(10, len(candidates)))
		for _, player := range candidates[:min(10, len(candidates))] {
			row := fields(player)
			row["username"] = displayName(player.RawUser)
			out = append(out, row)
		}
		return out
	}
	successful := func(p db.PublicPlayerStats) bool { return p.Success > 0 }
	winners := topN(successful, func(p db.PublicPlayerStats) float64 { return float64(p.Success) }, false, func(p db.PublicPlayerStats) map[string]any {
		model := ""
		if p.MostUsedModel != "" {
			model = publicModel(p.MostUsedModel)
		}
		return map[string]any{"success": p.Success, "most_used_model": model}
	})
	rateLimits := topN(func(p db.PublicPlayerStats) bool { return p.Total429 > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.Total429) }, false, func(p db.PublicPlayerStats) map[string]any {
		return map[string]any{"total_429": p.Total429, "max_single_429": p.MaxSingle429, "requests": p.Requests, "max_wait_ms": p.MaxWaitMs, "total_wait_ms": p.TotalWaitMs}
	})
	fastest := topN(func(p db.PublicPlayerStats) bool { return p.MinFirstMs > 0 }, func(p db.PublicPlayerStats) float64 { return float64(p.MinFirstMs) }, true, func(p db.PublicPlayerStats) map[string]any {
		model := ""
		if p.FastestModel != "" {
			model = publicModel(p.FastestModel)
		}
		return map[string]any{"first_ms": p.MinFirstMs, "model": model}
	})
	hardest := topN(successful, func(p db.PublicPlayerStats) float64 { return float64(p.MaxSuccessMs) }, false, func(p db.PublicPlayerStats) map[string]any {
		return map[string]any{"max_total_ms": p.MaxSuccessMs, "total_ms_sum": p.TotalSuccessMs}
	})
	spending := topN(func(p db.PublicPlayerStats) bool { return p.HasCostUSD }, func(p db.PublicPlayerStats) float64 { return p.CostUSD }, false, func(p db.PublicPlayerStats) map[string]any {
		var cny, maxCNY any
		if p.HasCostCNY {
			cny = p.CostCNY
		}
		if p.HasMaxCostCNY {
			maxCNY = p.MaxCostCNY
		}
		return map[string]any{
			"cost_usd":     p.CostUSD,
			"cost_cny":     cny,
			"max_cost_usd": p.MaxCostUSD,
			"max_cost_cny": maxCNY,
		}
	})
	return map[string]any{"winners": winners, "rate_limits": rateLimits, "fastest": fastest, "hardest": hardest, "spending": spending}
}
