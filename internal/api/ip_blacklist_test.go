package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestRequestClientIPTrustsXRealIPOnlyFromLoopback(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		realIP     string
		want       string
	}{
		{"loopback v4 trusts X-Real-IP", "127.0.0.1:54321", "203.0.113.10", "203.0.113.10"},
		{"loopback v6 trusts X-Real-IP mapped v4", "[::1]:54321", "::ffff:203.0.113.11", "203.0.113.11"},
		{"loopback v4-in-v6 trusts X-Real-IP with port", "[::ffff:127.0.0.1]:54321", "[2001:db8::9]:443", "2001:db8::9"},
		{"loopback invalid X-Real-IP falls back", "127.0.0.1:54321", "not-an-ip", "127.0.0.1"},
		{"public remote ignores spoofed X-Real-IP", "198.51.100.22:54321", "203.0.113.99", "198.51.100.22"},
		{"mapped public remote normalized", "[::ffff:198.51.100.23]:54321", "203.0.113.99", "198.51.100.23"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/status", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if got := requestClientIP(req); got != tc.want {
				t.Fatalf("requestClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIPBlacklistMiddlewareBlockingExemptionsExpiryAndHits(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.AdminPassword = "test-admin-pw"
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
		c.PersonalGatewayEnabled = config.BoolPtr(true)
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "ipbl.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = database.Close() }()
	store := db.NewUsageStore(database)

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	baseNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	var clockUnix atomic.Int64
	clockUnix.Store(baseNow.Unix())
	app.ipBlacklist.nowFn = func() time.Time { return time.Unix(clockUnix.Load(), 0) }
	app.ipBlacklist.syncTTL = time.Hour

	ctx := context.Background()
	// 1 条永久单 IP 规则 + 1 条 1 小时后过期的 CIDR 规则
	if _, err := store.UpsertIPBlacklist(ctx, "203.0.113.10", "永久拉黑单IP", 0, baseNow.Unix()); err != nil {
		t.Fatalf("UpsertIPBlacklist single: %v", err)
	}
	if _, err := store.UpsertIPBlacklist(ctx, "198.51.100.55/24", "临时拉黑网段", baseNow.Unix()+3600, baseNow.Unix()); err != nil {
		t.Fatalf("UpsertIPBlacklist cidr: %v", err)
	}
	if err := app.ipBlacklist.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	handler := app.Handler()
	doReq := func(method, target, clientIP string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		if clientIP != "" {
			req.Header.Set("X-Real-IP", clientIP)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. OpenAI 路径返回 403 OpenAI 错误 JSON
	for _, p := range []string{"/express/yes/v1/chat/completions", "/v1/chat/completions"} {
		w := doReq(http.MethodPost, p, "203.0.113.10")
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s status=%d, want 403", p, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s missing Cache-Control: no-store", p)
		}
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != "ip_blocked" || body.Error.Message == "" {
			t.Fatalf("%s expected OpenAI 403 JSON, got %s", p, w.Body.String())
		}
	}

	// 2. Gemini / API 路径返回 403 Gemini 错误 JSON（使用 CIDR 命中的 IP）
	for _, p := range []string{"/express/yes/v1beta/models/gemini-2.5-pro:generateContent", "/v1beta/models/gemini-2.5-pro:generateContent", "/status/data"} {
		w := doReq(http.MethodGet, p, "198.51.100.77")
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s status=%d, want 403", p, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s missing Cache-Control: no-store", p)
		}
		var body struct {
			Error struct {
				Code    int    `json:"code"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != 403 || body.Error.Status != "PERMISSION_DENIED" {
			t.Fatalf("%s expected Gemini 403 JSON, got %s", p, w.Body.String())
		}
	}

	// 3. 页面路径（/status、/credentials、/auth/discord/*）返回简洁中文 HTTP 403 提示页
	for _, p := range []string{"/status", "/credentials", "/auth/discord/login", "/auth/discord/callback"} {
		w := doReq(http.MethodGet, p, "203.0.113.10")
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s status=%d, want 403", p, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s unexpected headers: %v", p, w.Header())
		}
		if !strings.Contains(w.Body.String(), "访问受限") {
			t.Fatalf("%s expected Chinese 403 HTML page, got %s", p, w.Body.String())
		}
	}

	// 4. 绝对豁免硬防线：即便同一被拉黑的公网 IP，/healthz、管理后台路径、内部对等路径永不拦截
	if w := doReq(http.MethodGet, "/healthz", "203.0.113.10"); w.Code != http.StatusOK {
		t.Fatalf("/healthz must be exempt, got %d", w.Code)
	}
	if w := doReq(http.MethodGet, "/"+privateTestName+"/api/check-auth", "203.0.113.10"); w.Code != http.StatusOK {
		t.Fatalf("management check-auth must be exempt, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodGet, "/"+privateTestName+"/", "203.0.113.10"); w.Code != http.StatusOK {
		t.Fatalf("management page must be exempt, got %d", w.Code)
	}
	// 内部蓝绿对等路径不受黑名单拦截（返回的是内部鉴权逻辑而非黑名单 403 ip_blocked）
	for _, peerPath := range []string{"/" + privateTestName + "/api/internal/peer/health", "/api/internal/peer/health"} {
		wPeer := doReq(http.MethodGet, peerPath, "203.0.113.10")
		if strings.Contains(wPeer.Body.String(), "当前 IP 已被管理员限制") {
			t.Fatalf("internal peer route %s must be exempt from IP blacklist, got %s", peerPath, wPeer.Body.String())
		}
	}
	// 防绕过回归：非对等路径中嵌入 /api/internal/peer/ 子串绝不能豁免，必须返回 403 并计入命中统计
	spoofedPeerPaths := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1beta/models/api/internal/peer/x:generateContent"},
		{http.MethodGet, "/status/api/internal/peer/x"},
		{http.MethodPost, "/express/yes/api/internal/peer/x/v1/chat/completions"},
	}
	for _, tc := range spoofedPeerPaths {
		wSpoof := doReq(tc.method, tc.path, "203.0.113.10")
		if wSpoof.Code != http.StatusForbidden || !strings.Contains(wSpoof.Body.String(), "当前 IP 已被管理员限制") {
			t.Fatalf("spoofed path %s must be blocked with 403, got %d body=%s", tc.path, wSpoof.Code, wSpoof.Body.String())
		}
	}

	// 5. 未拉黑 IP 正常放行
	if w := doReq(http.MethodGet, "/status", "203.0.113.99"); w.Code != http.StatusOK {
		t.Fatalf("non-blocked IP expected 200 on /status, got %d", w.Code)
	}

	// 6. 验证命中统计自动刷盘（2 次 OpenAI + 4 次页面 + 3 次绕过探测 = 9 次命中单 IP；3 次 Gemini/API 命中 CIDR）
	token := issueAdminToken()
	defer dropAdminToken(token)
	listReq := httptest.NewRequest(http.MethodGet, "/"+privateTestName+"/api/ip-blacklist", nil)
	listReq.RemoteAddr = "127.0.0.1:12345"
	listReq.Header.Set("X-Real-IP", "203.0.113.10")
	listReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
	listW := httptest.NewRecorder()
	handler.ServeHTTP(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("admin GET /ip-blacklist from blocked admin IP must work: %d %s", listW.Code, listW.Body.String())
	}
	var listResp struct {
		OK      bool                    `json:"ok"`
		AdminIP string                  `json:"admin_ip"`
		Items   []db.IPBlacklistEntry   `json:"items"`
		Summary adminIPBlacklistSummary `json:"summary"`
	}
	if err := json.Unmarshal(listW.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if !listResp.OK || listResp.AdminIP != "203.0.113.10" || listResp.Summary.Total != 2 || listResp.Summary.Active != 2 || listResp.Summary.Expired != 0 || listResp.Summary.TotalHits != 12 {
		t.Fatalf("unexpected blacklist list/summary: %+v", listResp)
	}
	hitsByTarget := map[string]int64{}
	for _, it := range listResp.Items {
		hitsByTarget[it.Target] = it.HitCount
		if it.LastHitAt != baseNow.Unix() {
			t.Fatalf("expected last_hit_at=%d, got %+v", baseNow.Unix(), it)
		}
	}
	if hitsByTarget["203.0.113.10"] != 9 || hitsByTarget["198.51.100.0/24"] != 3 {
		t.Fatalf("hit counts mismatch: %+v", hitsByTarget)
	}

	// 7. 时钟推进至过期时间（now == expires_at），CIDR 自动放行且筛选 status=expired 命中
	clockUnix.Store(baseNow.Unix() + 3600)
	if w := doReq(http.MethodGet, "/status/data", "198.51.100.77"); w.Code != http.StatusOK {
		t.Fatalf("expired CIDR rule must allow request, got %d %s", w.Code, w.Body.String())
	}
	// 永久单 IP 仍拦截
	if w := doReq(http.MethodGet, "/status", "203.0.113.10"); w.Code != http.StatusForbidden {
		t.Fatalf("permanent single IP rule must remain blocked, got %d", w.Code)
	}

	expReq := httptest.NewRequest(http.MethodGet, "/"+privateTestName+"/api/ip-blacklist?status=expired&q=网段", nil)
	expReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
	expW := httptest.NewRecorder()
	handler.ServeHTTP(expW, expReq)
	var expResp struct {
		Items   []db.IPBlacklistEntry   `json:"items"`
		Summary adminIPBlacklistSummary `json:"summary"`
	}
	if err := json.Unmarshal(expW.Body.Bytes(), &expResp); err != nil {
		t.Fatalf("unmarshal expired filter: %v", err)
	}
	if len(expResp.Items) != 1 || expResp.Items[0].Target != "198.51.100.0/24" || expResp.Items[0].Active {
		t.Fatalf("expired filter mismatch: %+v", expResp.Items)
	}
	if expResp.Summary.Active != 1 || expResp.Summary.Expired != 1 {
		t.Fatalf("summary after expiry mismatch: %+v", expResp.Summary)
	}
}

func TestAdminIPBlacklistCRUDValidationMatchesSelfAndCancelInflight(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.AdminPassword = "test-admin-pw"
		c.PublicService.Enabled = config.BoolPtr(true)
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "ipbl-admin.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = database.Close() }()
	store := db.NewUsageStore(database)

	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	peerTok, err := app.EnsurePeerToken()
	if err != nil {
		t.Fatalf("EnsurePeerToken: %v", err)
	}

	// 模拟一个 draining peer 槽位，验证新增黑名单时跨槽位联动掐断在途请求。
	var peerStoppedID string
	peerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(internalPeerTokenHeader) != peerTok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, internalPeerStatePath):
			_ = writeJSON(w, http.StatusOK, peerStateSnapshot{
				OK:       true,
				Slot:     "old",
				Role:     RoleDraining,
				Draining: true,
				Active: []stats.ActiveRequest{
					{ReqID: "peer-req-match", ClientIP: "198.51.100.99", StartedAt: time.Now().Unix()},
					{ReqID: "peer-req-other", ClientIP: "203.0.113.5", StartedAt: time.Now().Unix()},
				},
			})
		case strings.HasSuffix(r.URL.Path, internalPeerStopPath):
			var b struct {
				ReqID string `json:"req_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			peerStoppedID = b.ReqID
			_ = writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": b.ReqID == "peer-req-match"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peerSrv.Close()
	if _, err := app.PeerBridge().Promote(peerSrv.URL); err != nil {
		t.Fatalf("Promote with draining peer: %v", err)
	}

	handler := app.Handler()
	token := issueAdminToken()
	defer dropAdminToken(token)

	adminCall := func(method, suffix, adminRealIP string, payload any) *httptest.ResponseRecorder {
		var bodyReader io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			bodyReader = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "/"+privateTestName+"/api"+suffix, bodyReader)
		req.RemoteAddr = "127.0.0.1:50000"
		if adminRealIP != "" {
			req.Header.Set("X-Real-IP", adminRealIP)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. 回环地址、含回环网段、全网段、无效参数均返回 400
	badPayloads := []map[string]any{
		{"target": ""},
		{"target": "127.0.0.1"},
		{"target": "::1"},
		{"target": "::ffff:127.0.0.1"},
		{"target": "127.0.0.0/8"},
		{"target": "126.0.0.0/7"},
		{"target": "0.0.0.0/0"},
		{"target": "::/0"},
		{"target": "invalid-ip"},
		{"target": "198.51.100.1", "ttl_seconds": -10},
		{"target": "198.51.100.1", "expires_at": time.Now().Unix() - 10},
		{"target": "198.51.100.1", "note": strings.Repeat("a", 501)},
	}
	for _, p := range badPayloads {
		w := adminCall(http.MethodPost, "/ip-blacklist", "198.51.100.1", p)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("payload %v status=%d, want 400 (body=%s)", p, w.Code, w.Body.String())
		}
	}

	// 2. 启动 2 条本地在途请求（1 条命中即将拉黑的网段，1 条不命中）
	ctxMatch, cancelMatch := context.WithCancel(context.Background())
	defer cancelMatch()
	ctxKeep, cancelKeep := context.WithCancel(context.Background())
	defer cancelKeep()

	stats.StartReq("local-req-match", "gemini-2.5-pro", "proj-1", "key-1", true)
	defer stats.StopReq("local-req-match")
	stats.SetReqClientIP("local-req-match", "198.51.100.42")
	stats.SetReqCancel("local-req-match", ctxMatch, cancelMatch)

	stats.StartReq("local-req-keep", "gemini-2.5-pro", "proj-2", "key-2", true)
	defer stats.StopReq("local-req-keep")
	stats.SetReqClientIP("local-req-keep", "203.0.113.88")
	stats.SetReqCancel("local-req-keep", ctxKeep, cancelKeep)

	// 3. 批量拉黑（包含管理员自身公网 IP 所在的 CIDR + 另一单 IP），验证 matches_self 与 stopped_inflight
	wAdd := adminCall(http.MethodPost, "/ip-blacklist", "198.51.100.8", map[string]any{
		"target":      "198.51.100.55/24\n::ffff:203.0.113.66",
		"note":        "批量拉黑测试",
		"ttl_seconds": 3600,
	})
	if wAdd.Code != http.StatusOK {
		t.Fatalf("POST /ip-blacklist failed: %d %s", wAdd.Code, wAdd.Body.String())
	}
	var addResp struct {
		OK              bool                  `json:"ok"`
		Item            *db.IPBlacklistEntry  `json:"item"`
		Items           []db.IPBlacklistEntry `json:"items"`
		StoppedInflight int                   `json:"stopped_inflight"`
		MatchesSelf     bool                  `json:"matches_self"`
	}
	if err := json.Unmarshal(wAdd.Body.Bytes(), &addResp); err != nil {
		t.Fatalf("unmarshal add resp: %v", err)
	}
	if !addResp.OK || len(addResp.Items) != 2 || addResp.Item == nil || !addResp.MatchesSelf || addResp.StoppedInflight != 2 {
		t.Fatalf("add resp mismatch: %+v", addResp)
	}
	select {
	case <-ctxMatch.Done():
	default:
		t.Fatal("matching local inflight request was not canceled")
	}
	if !stats.ReqStoppedByAdmin("local-req-match") {
		t.Fatal("canceled request must be classified as stopped by admin")
	}
	if ctxKeep.Err() != nil {
		t.Fatal("non-matching local inflight request must not be canceled")
	}
	if peerStoppedID != "peer-req-match" {
		t.Fatalf("expected draining peer req peer-req-match stopped, got %q", peerStoppedID)
	}

	// 4. 支持 DELETE ?target=... 与 DELETE JSON body，删除后立刻解封生效
	wDel1 := adminCall(http.MethodDelete, "/ip-blacklist?target="+url.QueryEscape("198.51.100.0/24"), "198.51.100.8", nil)
	if wDel1.Code != http.StatusOK || !strings.Contains(wDel1.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE query failed: %d %s", wDel1.Code, wDel1.Body.String())
	}
	if app.ipBlacklist.IsBlocked("198.51.100.42") {
		t.Fatal("IP should be immediately unblocked after DELETE")
	}

	wDel2 := adminCall(http.MethodDelete, "/ip-blacklist", "198.51.100.8", map[string]any{"target": "203.0.113.66"})
	if wDel2.Code != http.StatusOK || !strings.Contains(wDel2.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE json body failed: %d %s", wDel2.Code, wDel2.Body.String())
	}
	if app.ipBlacklist.IsBlocked("203.0.113.66") {
		t.Fatal("second IP should be immediately unblocked after DELETE")
	}
}

func TestAdminOverviewAndRecordsEnrichmentAndClientIPCapture(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "enrich.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = database.Close() }()
	store := db.NewUsageStore(database)

	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	ctx := context.Background()
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-alpha", "阿尔法小队", "dc-1001"); err != nil {
		t.Fatalf("SetProjectNicknameWithDiscord: %v", err)
	}
	if _, err := store.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: "dc-1001",
		Username:      "kuro_handle",
		GlobalName:    "小黑全局名",
		GuildNick:     "社区小黑",
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}

	// 1. 模拟在途请求（通过 startTrackedReq 写入 client_ip 与 discord_user_id）
	reqCtx := withRequestClientIP(withDiscordUserID(ctx, "dc-1001"), "203.0.113.50")
	startTrackedReq(reqCtx, "live-req-enrich", "gemini-2.5-pro", "proj-alpha", "key-1", true)
	defer stats.StopReq("live-req-enrich")

	// 2. 写入历史请求，验证 started_at = ts - round(total_ms/1000) 及批量补齐字段
	const endTS int64 = 1_750_000_100
	if err := store.Insert(db.UsageRecord{
		ID:            9001,
		TS:            endTS,
		ReqID:         "hist-req-1",
		Model:         "gemini-2.5-pro",
		UseID:         "proj-alpha",
		DiscordUserID: "dc-1001",
		ClientIP:      "203.0.113.51",
		TotalMs:       3600, // 四舍五入为 4 秒 -> started_at = endTS - 4
		Success:       true,
		StatusCode:    200,
	}); err != nil {
		t.Fatalf("Insert history: %v", err)
	}
	if err := store.Insert(db.UsageRecord{
		ID:         9002,
		TS:         2,
		ReqID:      "hist-req-clamp",
		Model:      "gemini-2.5-flash",
		TotalMs:    99999, // 大于 ts 时钳位为 0（保证非负且 <= ts）
		Success:    true,
		StatusCode: 200,
	}); err != nil {
		t.Fatalf("Insert clamp history: %v", err)
	}

	adm := &AdminHandler{
		handler: handler{deps: ServerDeps{Stats: store}},
		peer:    &PeerBridge{version: "v-test"},
	}

	// 验证 GET /api/admin/stats/live?monitor=1
	wLive := httptest.NewRecorder()
	adm.adminGetLiveOverview(wLive, httptest.NewRequest(http.MethodGet, "/api/admin/stats/live?monitor=1", nil))
	if wLive.Code != http.StatusOK {
		t.Fatalf("live overview status=%d body=%s", wLive.Code, wLive.Body.String())
	}
	var liveResp struct {
		Active []map[string]any `json:"active"`
	}
	if err := json.Unmarshal(wLive.Body.Bytes(), &liveResp); err != nil {
		t.Fatalf("unmarshal live: %v", err)
	}
	if len(liveResp.Active) != 1 {
		t.Fatalf("expected 1 active item, got %+v", liveResp.Active)
	}
	act := liveResp.Active[0]
	if act["req_id"] != "live-req-enrich" ||
		act["client_ip"] != "203.0.113.50" ||
		act["project_nickname"] != "阿尔法小队" ||
		act["discord_display_name"] != "社区小黑" ||
		act["discord_username"] != "kuro_handle" ||
		act["started_at"] == nil {
		t.Fatalf("enriched active item mismatch: %+v", act)
	}

	// 验证 GET /api/admin/stats/records
	wRec := httptest.NewRecorder()
	adm.adminGetHistoryRecords(wRec, httptest.NewRequest(http.MethodGet, "/api/admin/stats/records?page=1&limit=10", nil))
	if wRec.Code != http.StatusOK {
		t.Fatalf("history records status=%d body=%s", wRec.Code, wRec.Body.String())
	}
	var recResp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(wRec.Body.Bytes(), &recResp); err != nil {
		t.Fatalf("unmarshal records: %v", err)
	}
	if len(recResp.Items) != 2 {
		t.Fatalf("expected 2 records, got %+v", recResp.Items)
	}
	r0 := recResp.Items[0]
	if r0["req_id"] != "hist-req-1" ||
		r0["client_ip"] != "203.0.113.51" ||
		r0["started_at"] != float64(endTS-4) ||
		r0["discord_user_id"] != "dc-1001" ||
		r0["project_nickname"] != "阿尔法小队" ||
		r0["discord_display_name"] != "社区小黑" ||
		r0["discord_username"] != "kuro_handle" {
		t.Fatalf("enriched history item mismatch: %+v", r0)
	}
	r1 := recResp.Items[1]
	if r1["req_id"] != "hist-req-clamp" || r1["started_at"] != float64(0) {
		t.Fatalf("clamped started_at mismatch: %+v", r1)
	}
}

func TestClientIPCapturedEndToEndIntoUsageLogAndTrace(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8}}`))
	}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.AdminPassword = "test-admin-pw"
		c.PersonalGatewayEnabled = config.BoolPtr(true)
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "e2e-client-ip.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = database.Close() }()
	store := db.NewUsageStore(database)

	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	handler := app.Handler()

	// 通过完整 HTTP 链路发起一次请求（模拟回环反代传入 X-Real-IP），验证 client_ip 自动采集落库。
	const clientIP = "203.0.113.188"
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`))
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Real-IP", clientIP)
	req.Header.Set("Authorization", "Bearer sk-test-key")
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("e2e request failed: status=%d body=%s", w.Code, w.Body.String())
	}
	if err := stats.FlushNow(); err != nil {
		t.Fatalf("FlushNow: %v", err)
	}

	pg, err := store.History(1, 10)
	if err != nil || len(pg.Items) != 1 {
		t.Fatalf("History expected 1 record, got len=%d err=%v", len(pg.Items), err)
	}
	if pg.Items[0].ClientIP != clientIP {
		t.Fatalf("usage_log client_ip = %q, want %q", pg.Items[0].ClientIP, clientIP)
	}

	// 管理后台记录追踪能读到 client_ip，初始 ip_blocked=false；拉黑后 ip_blocked=true 且该 IP 后续请求被 403 拦截。
	token := issueAdminToken()
	defer dropAdminToken(token)

	traceCall := func() recordTraceResponse {
		t.Helper()
		trReq := httptest.NewRequest(http.MethodGet, "/"+privateTestName+"/api/records/trace?q="+pg.Items[0].ReqID, nil)
		trReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
		trW := httptest.NewRecorder()
		handler.ServeHTTP(trW, trReq)
		if trW.Code != http.StatusOK {
			t.Fatalf("trace status=%d body=%s", trW.Code, trW.Body.String())
		}
		var out recordTraceResponse
		if err := json.Unmarshal(trW.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal trace: %v", err)
		}
		return out
	}

	beforeBlock := traceCall()
	if beforeBlock.Record == nil || beforeBlock.Record.ClientIP != clientIP || beforeBlock.Identity.ClientIP != clientIP || beforeBlock.Identity.IPBlocked {
		t.Fatalf("trace before block mismatch: record=%+v identity=%+v", beforeBlock.Record, beforeBlock.Identity)
	}

	blockReq := httptest.NewRequest(http.MethodPost, "/"+privateTestName+"/api/ip-blacklist",
		strings.NewReader(`{"target":"`+clientIP+`","note":"e2e 拉黑"}`))
	blockReq.Header.Set("Content-Type", "application/json")
	blockReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
	blockW := httptest.NewRecorder()
	handler.ServeHTTP(blockW, blockReq)
	if blockW.Code != http.StatusOK {
		t.Fatalf("block POST failed: %d %s", blockW.Code, blockW.Body.String())
	}

	afterBlock := traceCall()
	if !afterBlock.Identity.IPBlocked {
		t.Fatalf("trace after block expected ip_blocked=true: %+v", afterBlock.Identity)
	}

	// 同一 IP 再次访问个人网关立即返回 403 Gemini 错误 JSON。
	req2 := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping2"}]}]}`))
	req2.RemoteAddr = "127.0.0.1:43211"
	req2.Header.Set("X-Real-IP", clientIP)
	req2.Header.Set("Authorization", "Bearer sk-test-key")
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("blocked IP expected 403, got %d body=%s", w2.Code, w2.Body.String())
	}
}
