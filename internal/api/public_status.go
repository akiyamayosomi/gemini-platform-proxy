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
	"golang.org/x/sync/singleflight"
)

func isPublicStatusPath(value string) bool {
	return value == "/status" || value == "/status.js" || value == "/status/data" || value == "/status/personal" || value == "/status.css" || value == "/status-theme.js" || value == "/status/background" || value == "/status/background.jpg"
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
	at      time.Time
	key     string
	payload []byte
	counts  map[string]int
}

type cachedPublicFullSnapshot struct {
	at        time.Time
	key       string
	activeAt  time.Time
	activeKey string
	payload   []byte
}

type publicStatusCache struct {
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

	activeSnap atomic.Pointer[cachedPublicActiveSnapshot]
	fullSnap   atomic.Pointer[cachedPublicFullSnapshot]
	activeSF   singleflight.Group
	fullSF     singleflight.Group
}

func (c *publicStatusCache) invalidate() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.fullSnap.Store(nil)
	c.mu.Lock()
	c.fullAt = time.Time{}
	c.combinedPayload = nil
	c.mu.Unlock()
}

func (c *publicStatusCache) invalidateAll() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.fullSnap.Store(nil)
	c.mu.Lock()
	c.fullAt = time.Time{}
	c.historyAt = time.Time{}
	c.historyPages = nil
	c.summaryAt = time.Time{}
	c.personalCache = nil
	c.combinedPayload = nil
	c.mu.Unlock()
}

func (c *publicStatusCache) invalidateNicknames() {
	if c == nil {
		return
	}
	c.activeSnap.Store(nil)
	c.fullSnap.Store(nil)
	c.mu.Lock()
	c.nicknamesAt = time.Time{}
	c.fullAt = time.Time{}
	c.historyAt = time.Time{}
	c.summaryAt = time.Time{}
	c.combinedPayload = nil
	c.mu.Unlock()
}

func newPublicStatusCache() *publicStatusCache {
	p := &publicStatusCache{}
	if _, err := rand.Read(p.salt[:]); err != nil {
		panic("cannot initialize anonymous status IDs")
	}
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

var publicBattleTimeZone = time.FixedZone("UTC+8", 8*60*60)

func publicBattleDayStart(now time.Time) time.Time {
	local := now.In(publicBattleTimeZone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 8, 0, 0, 0, publicBattleTimeZone)
	if local.Before(start) {
		return start.AddDate(0, 0, -1)
	}
	return start
}

func (s *Server) publicStatusPageJSON(onlyActive bool, page, limit int) []byte {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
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
	if onlyActive {
		return activeSnap.payload
	}

	showLobbyNotice := config.PublicLobbyNoticeEnabled(cfg)
	pauseUnfocused := config.PublicPauseWhenUnfocused(cfg)
	selected := config.PublicFields(cfg, false)
	selectionKey := strings.Join(selected, ",") + "|" + nodeFilter
	dayStart := publicBattleDayStart(now).Unix()
	currentHour := (now.Unix() / 3600) * 3600
	var statsRev uint64
	if store := s.admin.deps.Stats; store != nil {
		statsRev = store.StatsRevision()
	}
	modelQueueTimeouts, queueTimeoutsKey := buildModelQueueTimeouts(cfg)
	fullKey := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%t|%t|%t|%t|%s|%s|%d|%d|%d",
		selectionKey, activeKey, page, limit, dayStart, currentHour, statsRev,
		showLobbyNotice, pauseUnfocused, ps.CredentialsPageEnabled, ps.PersonalStatsEnabled, queueTimeoutsKey, ps.Mode,
		cfg.BgZoom(), cfg.BgOffsetX(), cfg.BgOffsetY())

	if !hasDrainingPeer {
		if fSnap := cache.fullSnap.Load(); fSnap != nil &&
			fSnap.key == fullKey &&
			now.Sub(fSnap.at) < 5*time.Second &&
			fSnap.activeAt.Equal(activeSnap.at) &&
			fSnap.activeKey == activeSnap.key {
			return fSnap.payload
		}
	}

	sfFullKey := fullKey
	if hasDrainingPeer {
		sfFullKey += "|peer"
	}
	res, _, _ := cache.fullSF.Do(sfFullKey, func() (any, error) {
		return s.rebuildPublicFullSnapshot(activeSnap, page, limit, selected, selectionKey, fullKey, nodeFilter, showUser, showLobbyNotice, dayStart, currentHour, statsRev, ps, modelQueueTimeouts), nil
	})
	return res.([]byte)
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
	cache.mu.Unlock()

	activeColumns := config.SelectedPublicColumns(cfg, true)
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
	upstreams, first, retries, limits := 0, 0, 0, 0
	for _, item := range active {
		hash := hmac.New(sha256.New, salt[:])
		_, _ = hash.Write([]byte(item.ReqID))
		id := hex.EncodeToString(hash.Sum(nil)[:6])
		if len(activeColumns) > 0 {
			list = append(list, formatPublicActiveRow(item, id, activeColumns, nodeFilter, nicknames))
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
	activeData := map[string]any{"updated_at": now.UnixMilli(), "active": list, "active_columns": activeColumns, "winners": winners}
	activePayload, _ := json.Marshal(activeData)
	counts := map[string]int{
		"active_count": liveCount, "racing_count": liveCount - outputCount, "output_count": outputCount,
		"upstream_count": upstreams, "first_data_count": first, "active_retries": retries, "active_429": limits,
	}
	snap := &cachedPublicActiveSnapshot{
		at:      now,
		key:     activeKey,
		payload: activePayload,
		counts:  counts,
	}
	cache.mu.Lock()
	cache.activePayload = activePayload
	cache.combinedPayload = nil
	cache.mu.Unlock()
	cache.activeSnap.Store(snap)
	return snap
}

func (s *Server) rebuildPublicFullSnapshot(
	activeSnap *cachedPublicActiveSnapshot,
	page, limit int,
	selected []string,
	selectionKey, fullKey, nodeFilter string,
	showUser, showLobbyNotice bool,
	dayStart, currentHour int64,
	statsRev uint64,
	ps config.EffectivePublicService,
	modelQueueTimeouts []map[string]any,
) []byte {
	now := time.Now()
	cfg := s.mw.cfg
	cache := s.status
	cache.mu.Lock()
	defer cache.mu.Unlock()

	refreshNicknamesLocked(cache, s.admin.deps.Stats, now)
	if len(cache.payload) != 0 && now.Sub(cache.fullAt) < 5*time.Second && now.Sub(cache.historyAt) < 5*time.Second && now.Sub(cache.summaryAt) < 5*time.Second && fullKey == cache.fullKey {
		resp := publicStatusResponse(cache)
		cache.fullSnap.Store(&cachedPublicFullSnapshot{
			at:        cache.fullAt,
			key:       fullKey,
			activeAt:  activeSnap.at,
			activeKey: activeSnap.key,
			payload:   resp,
		})
		return resp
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
	if cache.historyPages == nil || now.Sub(cache.historyAt) >= 5*time.Second || selectionKey != cache.historyKey {
		cache.historyPages = make(map[[2]int]publicHistoryPage)
		cache.historyAt, cache.historyKey = now, selectionKey
	}
	pageKey := [2]int{page, limit}
	result, cached := cache.historyPages[pageKey]
	cache.historyOK = true
	if !cached {
		result.page = 1
		if store := s.admin.deps.Stats; store != nil && len(selected) > 0 {
			rows, total, err := store.PublicRecentPage(selected, since24h, page, limit)
			cache.historyOK = err == nil
			if err == nil {
				formatPublicHistoryRows(rows, nodeFilter, cache.nicknames, s.admin.deps.IR)
				result = publicHistoryPage{rows: rows, total: total, page: min(page, max(1, int((total+int64(limit)-1)/int64(limit))))}
			}
		}
		if cache.historyOK && len(cache.historyPages) < 8 {
			cache.historyPages[pageKey] = result
		}
	}
	cache.history, cache.historyTotal, cache.historyPage, cache.historyLimit = result.rows, result.total, result.page, limit
	yesterdayStart := dayStart - 86400
	summaryKey := fmt.Sprintf("%t|%s|%d|%d", showUser, nodeFilter, dayStart, statsRev)
	if len(cache.payload) == 0 || now.Sub(cache.summaryAt) >= 5*time.Second || summaryKey != cache.summaryKey {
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
	run := stats.PublicRunSnapshot()
	ex := config.PublicExpressSettings(cfg)
	lobbyNotice := ""
	if showLobbyNotice {
		lobbyNotice = config.PublicLobbyNotice(cfg)
	}
	data := map[string]any{
		"history_updated_at": cache.historyAt.UnixMilli(), "history_available": cache.historyOK,
		"outbound_mode":      ps.Mode,
		"run":                publicRun{AvgTPS: run.AvgTPS, TPSSamples: run.TPSSamples, Since: run.Since, StartedAt: run.StartedAt, Requests: run.Requests, Success: run.Success, Errors: run.Errors, Canceled: run.Canceled, Tokens: run.TotalTokens, AvgTotalMs: run.AvgTotalMs, AvgFirstMs: run.AvgUpstreamTTFBMs, AvgAttemptMs: run.AvgAttemptTTFBMs, PromptTokens: run.PromptTokens, OutputTokens: run.CandidatesTokens, CachedTokens: run.CachedTokens, CostUSD: run.CostUSD, CostCNY: run.CostCNY},
		"run_today":          cache.runToday,
		"run_yesterday":      cache.runYesterday,
		"hourly_success_72h": map[string]any{"timezone": "UTC+8", "hours": hourlySuccessHours, "buckets": cache.hourlySuccess},
		"leaderboard":        cache.leaderboard,
		"policy":             map[string]any{"version": s.peer.Version(), "outbound_mode": ps.Mode, "location": ex.Location, "locations": ex.LocationList(), "enabled": ex.Enabled, "retry_interval_seconds": ex.RetryIntervalSeconds, "switch_after_429": ex.SwitchAfter429, "attempt_wait_timeout_seconds": ex.AttemptWaitTimeoutSeconds, "model_queue_timeouts": modelQueueTimeouts, "stream_idle_timeout_seconds": ex.StreamIdleTimeoutSeconds, "response_idle_timeout_seconds": ex.ResponseIdleTimeoutSeconds, "winner_timeout_seconds": cfg.WinnerTimeoutSeconds(), "max_concurrent": cfg.MaxConcurrent(), "thinking_level": cfg.DefaultThinkingLevel(), "tool_name": publicToolLabel(cfg)},
		"features": map[string]any{
			"credentials_page": ps.CredentialsPageEnabled,
			"personal_stats":   ps.PersonalStatsEnabled,
		},
		"appearance":      publicAppearance(cfg),
		"lobby_notice":    lobbyNotice,
		"table_layout":    config.PublicTableLayout(cfg),
		"refresh":         map[string]any{"pause_when_unfocused": config.PublicPauseWhenUnfocused(cfg)},
		"available_nodes": cache.nodes,
		"history":         historyRows, "history_total": cache.historyTotal, "history_page": cache.historyPage, "history_limit": cache.historyLimit,
		"history_columns": historyColumns,
	}
	for key, value := range activeSnap.counts {
		data[key] = value
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return []byte(`{"error":{"message":"status unavailable"}}`)
	}
	cache.payload = payload
	cache.fullAt, cache.fullKey = now, fullKey
	cache.combinedPayload = nil
	resp := publicStatusResponse(cache)
	cache.fullSnap.Store(&cachedPublicFullSnapshot{
		at:        now,
		key:       fullKey,
		activeAt:  activeSnap.at,
		activeKey: activeSnap.key,
		payload:   resp,
	})
	return resp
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
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == "/status/data" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method == "GET" {
			q := r.URL.Query()
			onlyActive := q.Get("part") == "active"
			page, _ := strconv.Atoi(q.Get("page"))
			limit, _ := strconv.Atoi(q.Get("limit"))
			if page <= 0 {
				page = 1
			}
			if limit <= 0 {
				limit = 20
			}
			if viewer := r.Header.Get("X-Arena-Viewer"); viewer != "" && s.viewers != nil {
				s.viewers.count(viewer, time.Now())
			}
			_, _ = w.Write(s.publicStatusPageJSON(onlyActive, page, limit))
		}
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' https: data:; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == "GET" {
		_, _ = w.Write(renderPublicPageHTML(data, s.mw.cfg))
	}
}

func selectPublicFields(row map[string]any, columns []config.PublicField) map[string]any {
	out := make(map[string]any, len(columns))
	for _, column := range columns {
		out[column.ID] = row[column.ID]
	}
	return out
}

// 公开展示内容统一脱敏凭据信息，节点地址仅保留主机与端口。
var publicSecretPattern = regexp.MustCompile(`(?i)((?:vxe1|vx1|vpriv1)\.[A-Za-z0-9_-]{8,}|AQ\.[A-Za-z0-9_-]{16,}|AIza[A-Za-z0-9_-]{16,}|sk-[A-Za-z0-9_-]{16,}|Bearer\s+[^\s"<>]+|[a-z][a-z0-9+.-]*://[^\s/@]+@)`)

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
		finishReason = publicFinishReason(a.FinishReason, a.FinalStatus, a.ErrorReason, a.ReviewTruncated, a.Status == "取消出字")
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
	return map[string]any{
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
		if status, ok := value.(string); ok && (status == "成功" || status == "失败" || status == "已取消" || status == "取消出字") {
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
			}
			if json.Unmarshal([]byte(raw), &finish) == nil {
				return publicFinishReason(finish.Reason, finish.Status, finish.Error, finish.ReviewTruncated, finish.CanceledAfterOutput)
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
	trimmedReason := strings.TrimSpace(reason)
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
	trimmedDetail := strings.TrimSpace(detail)
	switch {
	case detail == downstreamWriteFailed:
		label = "客户端断连"
	case detail == errUpdateDrain.Error():
		label = "版本更新"
	case canceledAfterOutput:
		label = "出字取消"
		detail = strings.TrimPrefix(detail, upstreamCanceledDetailPrefix)
	case detail == errStoppedByAdmin.Error():
		label = "管理员取消"
	case strings.HasPrefix(detail, upstreamCanceledDetailPrefix):
		label = "上游取消"
		detail = strings.TrimPrefix(detail, upstreamCanceledDetailPrefix)
	case status == 499:
		label = "用户取消"
	case reviewTruncated:
		label = "审查截断"
	case label == "" && status == http.StatusOK:
		switch {
		case strings.Contains(trimmedDetail, "stream ended without finish reason"):
			label = "意外中断"
		case strings.HasPrefix(strings.ToLower(trimmedDetail), "safety block:"):
			label = "安全拦截"
		case trimmedReason != "" && trimmedReason != "FINISH_REASON_UNSPECIFIED":
			label = "其它原因结束"
		default:
			label = fmt.Sprintf("HTTP %d", status)
		}
	case label == "":
		label = fmt.Sprintf("HTTP %d", status)
	}
	return map[string]any{"label": label, "detail": sanitizePublicValue("error_reason", strings.TrimSpace(reason+" "+detail))}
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
		out := make([]map[string]any, 0, min(5, len(candidates)))
		for _, player := range candidates[:min(5, len(candidates))] {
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
	rateLimits := topN(func(p db.PublicPlayerStats) bool { return true }, func(p db.PublicPlayerStats) float64 { return float64(p.Total429) }, false, func(p db.PublicPlayerStats) map[string]any {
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
