package api

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func clearActiveRequestsForDeltaTest() {
	for _, item := range stats.ActiveRequests() {
		stats.StopReq(item.ReqID)
	}
}

func doStatusReq(t *testing.T, handler http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func decodeStatusBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	raw := w.Body.Bytes()
	if w.Header().Get("Content-Encoding") == "gzip" {
		gr, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		defer gr.Close()
		raw, err = io.ReadAll(gr)
		if err != nil {
			t.Fatalf("gzip read: %v", err)
		}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("invalid JSON (status=%d): %v body=%s", w.Code, err, string(raw))
	}
	return out
}

func TestPublicStatusDeltaActiveWindowAndFallback(t *testing.T) {
	stats.Close()
	clearActiveRequestsForDeltaTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		// 故意不勾选 "id" 列，验证每行仍固定附带匿名内部键 "_k"
		active := []string{"model", "state", "elapsed_ms", "current_wait_ms", "output_tokens"}
		history := []string{"time", "result"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clearActiveRequestsForDeltaTest()
		stats.Close()
	}()

	stats.StartReq("delta-req-1", "gemini-4-argon", "user-1", "auth", true)
	stats.StartReq("delta-req-2", "gemini-3.8-flash", "user-2", "auth", true)
	stats.UpdateReq("delta-req-1", func(a *stats.ActiveRequest) {
		a.StartedAt -= 10
		a.OutputStarted = true
		a.TTFBMs = 300
		a.CandTok = 50
	})
	att2 := stats.BeginUpstreamAttempt("delta-req-2", stats.UpstreamExpress, "node-a")
	defer att2.Close()

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	h := app.Handler()

	// 1. 无增量参数兼容模式：返回完整 active，每行含 12 位 _k 且不含未选中的 "id"
	w0 := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", nil)
	if w0.Code != http.StatusOK {
		t.Fatalf("status=%d", w0.Code)
	}
	doc0 := decodeStatusBody(t, w0)
	bootID, _ := doc0["boot_id"].(string)
	if len(bootID) != 16 {
		t.Fatalf("expected 16-char hex boot_id, got %q", bootID)
	}
	if _, hasDelta := doc0["delta"]; hasDelta {
		t.Fatalf("compat mode must omit delta flag: %+v", doc0)
	}
	arev0 := uint64(doc0["active_rev"].(float64))
	if arev0 == 0 {
		t.Fatalf("expected positive active_rev, got %v", doc0["active_rev"])
	}
	activeRows := doc0["active"].([]any)
	if len(activeRows) != 2 {
		t.Fatalf("expected 2 active rows, got %d", len(activeRows))
	}
	keyByModel := map[string]string{}
	for _, rawRow := range activeRows {
		row := rawRow.(map[string]any)
		if _, hasID := row["id"]; hasID {
			t.Fatalf("unselected 'id' column leaked: %+v", row)
		}
		k, _ := row["_k"].(string)
		if len(k) != 12 {
			t.Fatalf("missing 12-char _k: %+v", row)
		}
		keyByModel[row["model"].(string)] = k
	}

	// 2. 仅纯时钟推进（业务字段未变化）：active_rev 不变，delta 返回空 upserts/removed 且省略 order/winners/active_columns
	stats.UpdateReq("delta-req-1", func(a *stats.ActiveRequest) {
		a.StartedAt -= 1 // 仅让 ElapsedMs 推进 1 秒
	})
	app.status.invalidate()
	w1 := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev0), nil)
	doc1 := decodeStatusBody(t, w1)
	if doc1["delta"] != true || uint64(doc1["active_rev"].(float64)) != arev0 {
		t.Fatalf("clock-only tick should keep active_rev=%d and return delta=true, got %+v", arev0, doc1)
	}
	if len(doc1["upserts"].([]any)) != 0 || len(doc1["removed"].([]any)) != 0 {
		t.Fatalf("clock-only tick must have empty upserts/removed: %+v", doc1)
	}
	for _, omitted := range []string{"order", "winners", "active_columns", "active"} {
		if _, exists := doc1[omitted]; exists {
			t.Fatalf("unchanged field %q should be omitted in delta: %+v", omitted, doc1)
		}
	}

	// 3. 仅 delta-req-1 的 output_tokens 变化：upserts 仅包含 delta-req-1，不含未变的 delta-req-2，省略 order/winners/active_columns
	stats.UpdateReq("delta-req-1", func(a *stats.ActiveRequest) {
		a.CandTok = 128
	})
	app.status.invalidate()
	w2 := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev0), nil)
	doc2 := decodeStatusBody(t, w2)
	arev2 := uint64(doc2["active_rev"].(float64))
	if doc2["delta"] != true || arev2 != arev0+1 {
		t.Fatalf("expected active_rev=%d, got %+v", arev0+1, doc2)
	}
	upserts2 := doc2["upserts"].([]any)
	if len(upserts2) != 1 || upserts2[0].(map[string]any)["_k"] != keyByModel["gemini-4-argon"] || upserts2[0].(map[string]any)["output_tokens"] != float64(128) {
		t.Fatalf("expected only changed row in upserts, got %+v", upserts2)
	}
	if _, hasOrder := doc2["order"]; hasOrder {
		t.Fatalf("unchanged order should be omitted: %+v", doc2)
	}

	// 4. 新增一条更晚发起的请求 delta-req-3（排到最前面）+ 移除 delta-req-2：upserts 含 delta-req-3，removed 含 delta-req-2，且附带新 order
	stats.StartReq("delta-req-3", "gemini-4-carbon", "user-3", "auth", true)
	stats.UpdateReq("delta-req-3", func(a *stats.ActiveRequest) {
		a.StartedAt += 10
	})
	att2.Close()
	stats.StopReq("delta-req-2")
	// 清理留存让 delta-req-2 彻底消失（再发同用户新请求可替换，或用非公开记录；这里直接再发一条同用户请求替换留存，或检查状态变化）
	stats.StartReq("delta-req-2-new", "gemini-4-carbon", "user-2", "auth", true)
	app.status.invalidate()
	w3 := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev2), nil)
	doc3 := decodeStatusBody(t, w3)
	arev3 := uint64(doc3["active_rev"].(float64))
	if doc3["delta"] != true || arev3 <= arev2 {
		t.Fatalf("expected incremented active_rev > %d, got %+v", arev2, doc3)
	}
	removed3 := doc3["removed"].([]any)
	if len(removed3) != 1 || removed3[0] != keyByModel["gemini-3.8-flash"] {
		t.Fatalf("expected removed=%q, got %+v", keyByModel["gemini-3.8-flash"], removed3)
	}
	if _, hasOrder := doc3["order"]; !hasOrder {
		t.Fatalf("expected order when rows changed: %+v", doc3)
	}

	// 5. winners 变化时附带 winners，active_columns 变化时附带 active_columns
	stats.UpdateReq("delta-req-3", func(a *stats.ActiveRequest) {
		a.OutputStarted = true
		a.UpstreamTTFBMs = 456
	})
	app.status.invalidate()
	w4 := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev3), nil)
	doc4 := decodeStatusBody(t, w4)
	arev4 := uint64(doc4["active_rev"].(float64))
	if _, hasWinners := doc4["winners"]; !hasWinners {
		t.Fatalf("expected winners when new winner appeared: %+v", doc4)
	}
	if _, hasCols := doc4["active_columns"]; hasCols {
		t.Fatalf("active_columns unchanged should be omitted: %+v", doc4)
	}

	if err := config.WriteSettings(map[string]any{
		"public_active_fields": []string{"model", "state", "elapsed_ms", "output_tokens", "brewing_ms"},
	}); err != nil {
		t.Fatal(err)
	}
	app.status.invalidate()
	w5 := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev4), nil)
	doc5 := decodeStatusBody(t, w5)
	arev5 := uint64(doc5["active_rev"].(float64))
	if _, hasCols := doc5["active_columns"]; !hasCols {
		t.Fatalf("expected active_columns when column selection changed: %+v", doc5)
	}

	// 6. boot_id 不匹配（蓝绿切槽/重启）：立即自动回退 full_active=true
	wBootMiss := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=0000000000000000&arev=%d", arev5), nil)
	docBootMiss := decodeStatusBody(t, wBootMiss)
	if docBootMiss["full_active"] != true || docBootMiss["boot_id"] != bootID || docBootMiss["active"] == nil {
		t.Fatalf("boot mismatch must fallback to full_active: %+v", docBootMiss)
	}
	if _, hasDelta := docBootMiss["delta"]; hasDelta {
		t.Fatalf("fallback response must not set delta: %+v", docBootMiss)
	}

	// 7. 连续 17 次业务变化把 arev5 挤出 16 槽环形窗口：请求过期 arev5 自动回退 full_active=true
	for i := 1; i <= 17; i++ {
		tok := 200 + i
		stats.UpdateReq("delta-req-1", func(a *stats.ActiveRequest) {
			a.CandTok = tok
		})
		app.status.invalidate()
		_ = app.publicStatusPageJSON(true, 1, 20)
	}
	wExpired := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev5), nil)
	docExpired := decodeStatusBody(t, wExpired)
	if docExpired["full_active"] != true || docExpired["active"] == nil || docExpired["active_columns"] == nil {
		t.Fatalf("expired arev outside 16-slot window must fallback to full_active: %+v", docExpired)
	}
}

func TestPublicStatusDeltaSummaryPagingIsolationAndInvalidation(t *testing.T) {
	stats.Close()
	clearActiveRequestsForDeltaTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		active := []string{"model", "state"}
		history := []string{"request_id", "model", "result"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().Unix()
	for i := 1; i <= 3; i++ {
		if err := store.Insert(db.UsageRecord{
			TS: now - int64(10-i), ReqID: fmt.Sprintf("hist-%d", i), Model: "gemini-4-argon", Success: true, StatusCode: 200,
		}); err != nil {
			t.Fatal(err)
		}
	}
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	h := app.Handler()

	// 第 1 页 (page=1, limit=1) 首次全量获取 boot_id / srev1 / arev1
	wP1 := doStatusReq(t, h, http.MethodGet, "/status/data?page=1&limit=1", nil)
	docP1 := decodeStatusBody(t, wP1)
	bootID := docP1["boot_id"].(string)
	srev1 := uint64(docP1["summary_rev"].(float64))
	arev1 := uint64(docP1["active_rev"].(float64))
	if srev1 == 0 || docP1["history_page"] != float64(1) {
		t.Fatalf("unexpected page 1 payload: srev=%d page=%v", srev1, docP1["history_page"])
	}
	histP1 := docP1["history"].([]any)
	if len(histP1) != 1 || histP1[0].(map[string]any)["request_id"] != "hist-3" {
		t.Fatalf("expected newest hist-3 on page 1, got %+v", histP1)
	}

	// 第 2 页 (page=2, limit=1) 必须拿到独立版本号 srev2 != srev1
	wP2 := doStatusReq(t, h, http.MethodGet, "/status/data?page=2&limit=1", nil)
	docP2 := decodeStatusBody(t, wP2)
	srev2 := uint64(docP2["summary_rev"].(float64))
	if srev2 == srev1 || srev2 == 0 {
		t.Fatalf("page 2 must have distinct summary_rev from page 1: srev1=%d srev2=%d", srev1, srev2)
	}
	histP2 := docP2["history"].([]any)
	if len(histP2) != 1 || histP2[0].(map[string]any)["request_id"] != "hist-2" {
		t.Fatalf("expected hist-2 on page 2, got %+v", histP2)
	}

	// 交叉串页防护：用第 1 页的 srev1 请求第 2 页 -> 绝对不能命中 summary_unchanged，必须返回第 2 页完整数据！
	wCross := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=2&limit=1&boot=%s&srev=%d&arev=%d", bootID, srev1, arev1), nil)
	docCross := decodeStatusBody(t, wCross)
	if docCross["summary_unchanged"] == true {
		t.Fatalf("page 2 falsely matched page 1 srev=%d: %+v", srev1, docCross)
	}
	if docCross["history"] == nil || docCross["history"].([]any)[0].(map[string]any)["request_id"] != "hist-2" {
		t.Fatalf("cross-page mismatch must return full page 2 history: %+v", docCross)
	}

	// 改每页条数 (limit=2) 带 srev1 -> 也绝对不能命中 summary_unchanged！
	wLimit := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=2&boot=%s&srev=%d&arev=%d", bootID, srev1, arev1), nil)
	docLimit := decodeStatusBody(t, wLimit)
	if docLimit["summary_unchanged"] == true || len(docLimit["history"].([]any)) != 2 {
		t.Fatalf("limit change must not hit summary_unchanged: %+v", docLimit)
	}

	// 正确携带第 1 页 srev1 请求第 1 页（即便中间被第 2 页与 limit=2 穿插过）：必须命中 summary_unchanged=true 并省略全部慢变块！
	wHit := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=%s&srev=%d&arev=%d", bootID, srev1, arev1), nil)
	docHit := decodeStatusBody(t, wHit)
	if docHit["summary_unchanged"] != true || docHit["delta"] != true {
		t.Fatalf("expected summary_unchanged=true & delta=true for page 1, got %+v", docHit)
	}

	// 跨 5 秒刷新窗口但 DB 与配置完全未变（仅 historyAt 刷新）：summary_rev 必须保持稳定不变并继续命中 summary_unchanged=true！
	app.status.mu.Lock()
	staleAt := time.Now().Add(-6 * time.Second)
	app.status.historyAt = staleAt
	app.status.summaryAt = staleAt
	for _, slot := range app.status.summarySlots {
		slot.at = staleAt
	}
	app.status.mu.Unlock()
	wHitAfter5s := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=%s&srev=%d&arev=%d", bootID, srev1, arev1), nil)
	docHitAfter5s := decodeStatusBody(t, wHitAfter5s)
	if docHitAfter5s["summary_unchanged"] != true || uint64(docHitAfter5s["summary_rev"].(float64)) != srev1 {
		t.Fatalf("unchanged content after 5s refresh must keep summary_rev=%d and return summary_unchanged=true: %+v", srev1, docHitAfter5s)
	}
	for _, slowField := range []string{
		"history", "hourly_success_72h", "leaderboard", "policy", "appearance",
		"table_layout", "history_columns", "run_today", "run_yesterday",
		"lobby_notice", "features", "refresh",
	} {
		if _, exists := docHit[slowField]; exists {
			t.Fatalf("summary_unchanged response must omit slow field %q: %+v", slowField, docHit)
		}
	}
	for _, liveField := range []string{"run", "available_nodes", "active_count", "output_count", "updated_at", "boot_id", "summary_rev", "active_rev"} {
		if _, exists := docHit[liveField]; !exists {
			t.Fatalf("summary_unchanged response missing live field %q: %+v", liveField, docHit)
		}
	}

	// 新请求落库 + 进入下一个 5 秒刷新窗口：第 1 页 srev1 失效并返回完整慢变块与新 summary_rev
	if err := store.Insert(db.UsageRecord{
		TS: now, ReqID: "hist-4", Model: "gemini-4-carbon", Success: true, StatusCode: 200,
	}); err != nil {
		t.Fatal(err)
	}
	app.status.mu.Lock()
	expiredAt := time.Now().Add(-6 * time.Second)
	app.status.historyAt = expiredAt
	app.status.summaryAt = expiredAt
	for _, slot := range app.status.summarySlots {
		slot.at = expiredAt
	}
	app.status.mu.Unlock()
	wNewRec := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=%s&srev=%d&arev=%d", bootID, srev1, arev1), nil)
	docNewRec := decodeStatusBody(t, wNewRec)
	if docNewRec["summary_unchanged"] == true {
		t.Fatalf("new DB record must invalidate summary_unchanged: %+v", docNewRec)
	}
	srev1After := uint64(docNewRec["summary_rev"].(float64))
	if srev1After <= srev1 || docNewRec["history"].([]any)[0].(map[string]any)["request_id"] != "hist-4" {
		t.Fatalf("expected updated page 1 with hist-4 and new srev > %d, got srev=%d hist=%+v", srev1, srev1After, docNewRec["history"])
	}

	// 即使在 5 秒缓存窗口内，ResetAll 递增 statsRev 也会立即穿透并使 srev 失效
	if _, err := store.ResetAll(); err != nil {
		t.Fatal(err)
	}
	wReset := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=%s&srev=%d&arev=%d", bootID, srev1After, arev1), nil)
	docReset := decodeStatusBody(t, wReset)
	if docReset["summary_unchanged"] == true || len(docReset["history"].([]any)) != 0 {
		t.Fatalf("ResetAll must immediately invalidate summary_unchanged and history: %+v", docReset)
	}
	srevAfterReset := uint64(docReset["summary_rev"].(float64))
	if srevAfterReset <= srev1After {
		t.Fatalf("expected incremented srev after ResetAll: prev=%d now=%d", srev1After, srevAfterReset)
	}

	// 修改公告配置（后台设置变化）：立即失效并返回新公告
	if err := config.WriteSettings(map[string]any{"public_lobby_notice": "新广播测试"}); err != nil {
		t.Fatal(err)
	}
	wNotice := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=%s&srev=%d&arev=%d", bootID, srevAfterReset, arev1), nil)
	docNotice := decodeStatusBody(t, wNotice)
	if docNotice["summary_unchanged"] == true || docNotice["lobby_notice"] != "新广播测试" {
		t.Fatalf("lobby_notice update must invalidate summary_unchanged immediately: %+v", docNotice)
	}

	// boot_id 不匹配（切槽）：立即返回完整慢变块与 full_active=true
	wBoot := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=1&limit=1&boot=badboot000000000&srev=%d&arev=%d", uint64(docNotice["summary_rev"].(float64)), arev1), nil)
	docBoot := decodeStatusBody(t, wBoot)
	if docBoot["summary_unchanged"] == true || docBoot["full_active"] != true || docBoot["history"] == nil || docBoot["active"] == nil {
		t.Fatalf("boot mismatch on full poll must return complete snapshot: %+v", docBoot)
	}
}

func TestPublicStatusETag304GzipHeadAndViewerHeartbeat(t *testing.T) {
	stats.Close()
	clearActiveRequestsForDeltaTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clearActiveRequestsForDeltaTest()
		stats.Close()
	}()

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	h := app.Handler()

	// 1. 完整全量请求（>= 256 字节）+ Accept-Encoding: gzip -> 返回单次预压缩 gzip
	wGzip := doStatusReq(t, h, http.MethodGet, "/status/data", map[string]string{
		"Accept-Encoding": "br, gzip;q=1.0",
	})
	if wGzip.Code != http.StatusOK || wGzip.Header().Get("Content-Encoding") != "gzip" || wGzip.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("expected gzip full response, code=%d headers=%v", wGzip.Code, wGzip.Header())
	}
	if wGzip.Header().Get("Cache-Control") != publicStatusCacheControl {
		t.Fatalf("unexpected Cache-Control: %q", wGzip.Header().Get("Cache-Control"))
	}
	if gotCL, _ := strconv.Atoi(wGzip.Header().Get("Content-Length")); gotCL != wGzip.Body.Len() {
		t.Fatalf("Content-Length=%d mismatch gzip body len=%d", gotCL, wGzip.Body.Len())
	}
	fullETag := wGzip.Header().Get("ETag")
	if fullETag == "" {
		t.Fatal("missing ETag header")
	}
	fullDoc := decodeStatusBody(t, wGzip)
	bootID := fullDoc["boot_id"].(string)
	arev := uint64(fullDoc["active_rev"].(float64))

	// 2. Accept-Encoding: gzip;q=0 显式拒绝 gzip -> 返回明文 JSON
	wPlain := doStatusReq(t, h, http.MethodGet, "/status/data", map[string]string{
		"Accept-Encoding": "gzip;q=0, identity",
	})
	if wPlain.Code != http.StatusOK || wPlain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("gzip;q=0 must return uncompressed body, headers=%v", wPlain.Header())
	}
	if wPlain.Body.Len() <= wGzip.Body.Len() {
		t.Fatalf("expected gzipped payload (%d) smaller than plain (%d)", wGzip.Body.Len(), wPlain.Body.Len())
	}

	// 3. HEAD /status/data -> 200 OK 且 0 字节 Body，仍保留 ETag / Content-Encoding / Content-Length
	wHead := doStatusReq(t, h, http.MethodHead, "/status/data", map[string]string{
		"Accept-Encoding": "gzip",
	})
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get("ETag") != fullETag || wHead.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("HEAD response mismatch: code=%d len=%d headers=%v", wHead.Code, wHead.Body.Len(), wHead.Header())
	}

	// 4. 空闲期 0 在途：即使失效重建快照跨秒，ETag 仍稳定匹配并返回 304 Not Modified（0 字节 Body 且记录 X-Arena-Viewer 心跳！）
	app.status.invalidate()
	const viewerHex = "0123456789abcdef0123456789abcdef"
	w304 := doStatusReq(t, h, http.MethodGet, "/status/data", map[string]string{
		"If-None-Match":   fullETag,
		"Accept-Encoding": "gzip",
		"X-Arena-Viewer":  viewerHex,
	})
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Fatalf("expected idle 304 with empty body, code=%d len=%d headers=%v", w304.Code, w304.Body.Len(), w304.Header())
	}
	if gotViewers := app.viewers.count("", time.Now()); gotViewers != 1 {
		t.Fatalf("304 response failed to record X-Arena-Viewer heartbeat: count=%d", gotViewers)
	}

	// 5. 空闲期 1s 增量 delta：极小载荷 (< 256 字节) 不压缩，且跨秒 ETag 稳定返回 304
	deltaURL := fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev)
	wDelta1 := doStatusReq(t, h, http.MethodGet, deltaURL, map[string]string{"Accept-Encoding": "gzip"})
	if wDelta1.Code != http.StatusOK {
		t.Fatalf("delta status=%d", wDelta1.Code)
	}
	if wDelta1.Body.Len() < publicStatusGzipMinBytes && wDelta1.Header().Get("Content-Encoding") != "" {
		t.Fatalf("small payload (%dB) should skip gzip compression", wDelta1.Body.Len())
	}
	deltaETag := wDelta1.Header().Get("ETag")
	app.status.invalidate()
	wDelta304 := doStatusReq(t, h, http.MethodGet, deltaURL, map[string]string{"If-None-Match": deltaETag})
	if wDelta304.Code != http.StatusNotModified || wDelta304.Body.Len() != 0 {
		t.Fatalf("expected idle delta 304, got code=%d len=%d", wDelta304.Code, wDelta304.Body.Len())
	}

	// 6. 有活跃在途请求时：同一秒快照命中 304，跨秒刷新后 ETag 变化返回 200（确保前端持续拿到最新 updated_at 推进计时）
	stats.StartReq("live-tick-req", "gemini-4-argon", "u-live", "auth", true)
	app.status.invalidate()
	wLive1 := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", nil)
	liveETag1 := wLive1.Header().Get("ETag")
	// 同一秒缓存快照内：返回 304
	wLiveSameSec := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", map[string]string{"If-None-Match": liveETag1})
	if wLiveSameSec.Code != http.StatusNotModified {
		t.Fatalf("same-second active snapshot should return 304, got %d", wLiveSameSec.Code)
	}
	// 模拟下一毫秒/下一秒重建快照：liveCount > 0 时 ETag 必须变化并返回 200
	time.Sleep(5 * time.Millisecond)
	app.status.invalidate()
	wLiveNext := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", map[string]string{"If-None-Match": liveETag1})
	if wLiveNext.Code != http.StatusOK || wLiveNext.Header().Get("ETag") == liveETag1 {
		t.Fatalf("ticking active snapshot after rebuild must return 200 with fresh ETag, code=%d etag=%q", wLiveNext.Code, wLiveNext.Header().Get("ETag"))
	}
}

func TestPublicStatusDeltaConcurrentSafety(t *testing.T) {
	stats.Close()
	clearActiveRequestsForDeltaTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clearActiveRequestsForDeltaTest()
		stats.Close()
	}()

	now := time.Now().Unix()
	for i := 0; i < 6; i++ {
		_ = store.Insert(db.UsageRecord{TS: now - int64(i), ReqID: fmt.Sprintf("c-%d", i), Model: "gemini-4-argon", Success: true, StatusCode: 200})
	}
	stats.StartReq("conc-active-1", "gemini-4-argon", "u1", "auth", true)

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	h := app.Handler()

	initW := doStatusReq(t, h, http.MethodGet, "/status/data", nil)
	initDoc := decodeStatusBody(t, initW)
	bootID := initDoc["boot_id"].(string)
	srev := uint64(initDoc["summary_rev"].(float64))
	arev := uint64(initDoc["active_rev"].(float64))

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if id%5 == 0 && i%3 == 0 {
					stats.UpdateReq("conc-active-1", func(a *stats.ActiveRequest) {
						a.CandTok = id*100 + i
					})
					app.status.invalidate()
				}
				var target string
				switch (id + i) % 4 {
				case 0:
					target = fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev)
				case 1:
					target = fmt.Sprintf("/status/data?page=%d&limit=2&boot=%s&srev=%d&arev=%d", (id%3)+1, bootID, srev, arev)
				case 2:
					target = "/status/data"
				default:
					target = "/status/data?part=active"
				}
				hdrs := map[string]string{}
				if (id+i)%2 == 0 {
					hdrs["Accept-Encoding"] = "gzip"
				}
				w := doStatusReq(t, h, http.MethodGet, target, hdrs)
				if w.Code != http.StatusOK && w.Code != http.StatusNotModified {
					t.Errorf("unexpected status=%d target=%s", w.Code, target)
					return
				}
				if w.Code == http.StatusOK {
					_ = decodeStatusBody(t, w)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestPublicStatusDeltaNoStatusColFrozenElapsedAndBoundedPageRevState(t *testing.T) {
	stats.Close()
	clearActiveRequestsForDeltaTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		// 仅勾选 model + elapsed_ms（不勾选 state / raw_status / finish_reason）
		active := []string{"model", "elapsed_ms"}
		history := []string{"request_id", "result"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clearActiveRequestsForDeltaTest()
		stats.Close()
	}()

	// 1. 一条已完成留存行（elapsed_ms 冻结为 5000ms）+ 一条仍在途活跃行
	stats.StartReq("frozen-done-req", "model-frozen-done", "user-done", "auth", true)
	stats.Record(db.UsageRecord{
		ReqID: "frozen-done-req", TS: time.Now().Unix(), Model: "model-frozen-done", Success: true, StatusCode: 200, TotalMs: 5000,
	})
	stats.StopReq("frozen-done-req")
	stats.StartReq("live-other-req", "model-live-other", "user-live", "auth", true)
	stats.UpdateReq("live-other-req", func(a *stats.ActiveRequest) {
		a.StartedAt -= 3
	})

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	h := app.Handler()

	wInit := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", nil)
	docInit := decodeStatusBody(t, wInit)
	bootID := docInit["boot_id"].(string)
	arev := uint64(docInit["active_rev"].(float64))
	var doneKey string
	for _, rawRow := range docInit["active"].([]any) {
		row := rawRow.(map[string]any)
		if row["model"] == "model-frozen-done" {
			doneKey = row["_k"].(string)
			if len(row) != 3 { // model + elapsed_ms + _k，零额外字段
				t.Fatalf("unexpected keys on frozen row: %+v", row)
			}
		}
	}
	if doneKey == "" {
		t.Fatalf("missing retained finished row: %+v", docInit["active"])
	}

	// 下一秒仅活跃行自然计时推进、业务字段未变：后端仍必须将已结束无状态列的留存行放入 upserts 以阻止前端误递增，且不含未变活跃行
	stats.UpdateReq("live-other-req", func(a *stats.ActiveRequest) {
		a.StartedAt -= 1
	})
	app.status.invalidate()
	wTick := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arev), nil)
	docTick := decodeStatusBody(t, wTick)
	if docTick["delta"] != true {
		t.Fatalf("expected delta=true, got %+v", docTick)
	}
	upserts := docTick["upserts"].([]any)
	if len(upserts) != 1 {
		t.Fatalf("expected exactly 1 frozen elapsed sync upsert, got %+v", upserts)
	}
	u0 := upserts[0].(map[string]any)
	if u0["_k"] != doneKey || u0["elapsed_ms"] != float64(5000) {
		t.Fatalf("expected frozen row %q with elapsed_ms=5000 in upserts, got %+v", doneKey, u0)
	}

	// 当活跃行也完成后（liveCount == 0），空闲期不再强制下发 upsert 且稳定命中 304
	stats.Record(db.UsageRecord{
		ReqID: "live-other-req", TS: time.Now().Unix(), Success: true, StatusCode: 200, TotalMs: 4000,
	})
	stats.StopReq("live-other-req")
	app.status.invalidate()
	wAfterStop := doStatusReq(t, h, http.MethodGet, "/status/data?part=active", nil)
	docAfterStop := decodeStatusBody(t, wAfterStop)
	arevIdle := uint64(docAfterStop["active_rev"].(float64))
	idleURL := fmt.Sprintf("/status/data?part=active&boot=%s&arev=%d", bootID, arevIdle)
	wIdle1 := doStatusReq(t, h, http.MethodGet, idleURL, nil)
	docIdle1 := decodeStatusBody(t, wIdle1)
	if len(docIdle1["upserts"].([]any)) != 0 {
		t.Fatalf("idle snapshot with no live ticking rows should have empty upserts, got %+v", docIdle1)
	}
	app.status.invalidate()
	wIdle304 := doStatusReq(t, h, http.MethodGet, idleURL, map[string]string{"If-None-Match": wIdle1.Header().Get("ETag")})
	if wIdle304.Code != http.StatusNotModified {
		t.Fatalf("expected idle 304 when no live rows exist, got %d", wIdle304.Code)
	}

	// 2. 遍历大量不同页码 (1..120)，验证 summarySlots 与 pageRevState 严格有界，不发生无界内存增长
	for p := 1; p <= 120; p++ {
		wPage := doStatusReq(t, h, http.MethodGet, fmt.Sprintf("/status/data?page=%d&limit=1", p), nil)
		if wPage.Code != http.StatusOK {
			t.Fatalf("page %d status=%d", p, wPage.Code)
		}
	}
	app.status.mu.Lock()
	slotsLen := len(app.status.summarySlots)
	revStateLen := len(app.status.pageRevState)
	app.status.mu.Unlock()
	if slotsLen > summarySlotsMax {
		t.Fatalf("summarySlots exceeded cap: got %d > %d", slotsLen, summarySlotsMax)
	}
	if revStateLen > pageRevStateMax {
		t.Fatalf("pageRevState exceeded cap: got %d > %d", revStateLen, pageRevStateMax)
	}

	// invalidateAll 应同步收缩 pageRevState 至不超过 summarySlotsMax
	app.status.invalidateAll()
	app.status.mu.Lock()
	shrunkLen := len(app.status.pageRevState)
	app.status.mu.Unlock()
	if shrunkLen > summarySlotsMax {
		t.Fatalf("invalidateAll did not shrink pageRevState: got %d > %d", shrunkLen, summarySlotsMax)
	}
}
