package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

func (s *Server) publicStatusJSON(activeOnly ...bool) []byte {
	onlyActive := len(activeOnly) > 0 && activeOnly[0]
	return s.publicStatusPageJSON(onlyActive, 1, 30)
}

func TestPublicStatusFiltersAtServerAndNeverExposesIdentityOrAdminPath(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(true)
		active := []string{"id", "state"}
		history := []string{"time", "result"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	database, err := db.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	rec := db.UsageRecord{TS: time.Now().Unix(), ReqID: "secret-request", Model: "AQ.secret-model", APIKeyName: "secret-user", UseID: "secret-project", NodeName: "secret-node", NodeURI: "trojan://secret-password@example.test:443", ErrorReason: "secret-error-key", ToolTransportAudit: `{"credential_projects":["secret-project"]}`, StatusCode: 502, TotalMs: 5000}
	if err := store.Insert(rec); err != nil {
		t.Fatal(err)
	}
	stats.Init(store)
	defer stats.Close()
	stats.StartReq("secret-active-id", "AQ.secret-model", "secret-node", "secret-user", true)
	defer stats.StopReq("secret-active-id")
	stats.UpdateReq("secret-active-id", func(a *stats.ActiveRequest) {
		a.UseID = "secret-project"
		a.ExpressProject = "secret-project"
		a.Status = "secret-error-key"
	})
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	app.ConfigurePeer(PeerOptions{Version: "v1.0.0-test"})
	server := httptest.NewServer(app.Handler())
	defer server.Close()
	get := func() map[string]json.RawMessage {
		response, err := http.Get(server.URL + "/status/data?fields=project_id,node_uri")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		if response.StatusCode != 200 || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), privateTestName) || response.Header.Get("Set-Cookie") != "" {
			t.Fatal("public view leaked private data", response.StatusCode, string(raw))
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(raw, &data) != nil {
			t.Fatal("invalid status JSON")
		}
		return data
	}
	data := get()
	var policy struct{ Version string }
	if err := json.Unmarshal(data["policy"], &policy); err != nil || policy.Version != "v1.0.0-test" {
		t.Fatalf("public policy version missing: %s, %v", data["policy"], err)
	}
	var active, history []map[string]any
	json.Unmarshal(data["active"], &active)
	json.Unmarshal(data["history"], &history)
	if len(active) < 1 || len(history) != 1 || len(history[0]) != 2 {
		t.Fatal("unselected fields were returned", active, history)
	}
	for _, row := range active {
		k, ok := row["_k"].(string)
		if !ok || len(k) != 12 || k != row["id"] {
			t.Fatal("missing or invalid anonymous internal key _k", row)
		}
		if len(row) != 3 || row["model"] != nil {
			t.Fatal("unselected active fields returned", row)
		}
	}
	expectedActive := len(stats.ActiveRequests())
	before := stats.RunSnapshot().Requests
	response, err := http.Post(server.URL+"/status/data", "application/json", strings.NewReader(`{"stop":"secret-active-id"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 405 || len(stats.ActiveRequests()) != expectedActive || stats.RunSnapshot().Requests != before {
		t.Fatal("public status mutated requests/counters")
	}
	for _, fields := range []string{`["project_id"]`, `["node_uri"]`, `["error_reason"]`, `[42]`} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(`{"settings":{"public_active_fields":`+fields+`}}`)))
		if w.Code != 400 {
			t.Fatal("unsafe field accepted", fields, w.Code)
		}
	}
	w := httptest.NewRecorder()
	app.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(`{"settings":{"public_active_fields":[],"public_history_fields":[]}}`)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	app.status.invalidate()
	data = get()
	json.Unmarshal(data["active"], &active)
	json.Unmarshal(data["history"], &history)
	if len(active) != 0 || len(history) != 0 {
		t.Fatal("empty selection did not remove rows")
	}
}

func TestPublicStatusAllFieldsAreSelectableAndRevocationIsImmediate(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	database, err := db.Open(filepath.Join(t.TempDir(), "public-all.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	price := 0.012345
	secret := "AQ.DummySecretKeyForRedactionOnly0000"
	record := db.UsageRecord{TS: time.Now().Unix(), ReqID: "chosen-request", UseID: "chosen-user", APIKeyName: "friendly-key-name", NodeName: "chosen-node", NodeURI: "trojan://proxy-secret@example.test:443?password=hidden", RequestedModel: "抗截断-gemini-4-argon", Model: "gemini-4-argon", Success: true, StatusCode: 200, ErrorReason: "upstream key=" + secret, PromptTokens: 12, CandidatesTokens: 23, TotalTokens: 35, TotalMs: 1500, UsageAccounting: db.UsageAccounting{CachedTokens: 3, ThoughtTokens: 4, ToolInputTokens: 5, CostUSD: &price, UsageSource: "upstream"}}
	if err := store.Insert(record); err != nil {
		t.Fatal(err)
	}
	stats.Init(store)
	defer stats.Close()
	stats.StartReq("chosen-active", "gemini-4-argon", "chosen-node", "friendly-key-name", true)
	defer stats.StopReq("chosen-active")
	stats.UpdateReq("chosen-active", func(a *stats.ActiveRequest) {
		a.UseID = "chosen-user"
		a.ExpressProject = "chosen-effective"
		a.ExpressNode429 = 2
		a.CachedTokens = 3
	})
	app := NewServer(ServerDeps{Cfg: config.GetProvider(), Stats: store})
	before := string(app.publicStatusJSON())
	if strings.Contains(before, "friendly-key-name") || strings.Contains(before, "example.test:443") || strings.Contains(before, "chosen-active") {
		t.Fatal("non-default fields enabled by default")
	}
	all := func(active bool) []string {
		out := []string{}
		for _, f := range config.PublicFieldCatalog(active) {
			out = append(out, f.ID)
		}
		return out
	}
	if err := config.WriteSettings(map[string]any{"public_active_fields": all(true), "public_history_fields": all(false)}); err != nil {
		t.Fatal(err)
	}
	var data struct{ Active, History []map[string]any }
	raw := app.publicStatusJSON()
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.History) != 1 {
		t.Fatalf("history query failed: %s", raw)
	}
	history := data.History[0]
	if len(history) != len(all(false)) || history["username"] != "chosen-user" || history["node_address"] != "example.test:443" || history["cached_tokens"] != float64(3) || history["cost"].(map[string]any)["usd"] != price || history["success"] != true {
		t.Fatalf("selected fields missing or wrong: %+v", history)
	}
	found := false
	for _, a := range data.Active {
		if a["request_id"] == "chosen-active" {
			found = true
			if k, ok := a["_k"].(string); !ok || len(k) != 12 || len(a) != len(all(true))+1 || a["express_project"] != "chosen-effective" || a["node_rate_limits"] != float64(2) {
				t.Fatal(a)
			}
		}
	}
	if !found {
		t.Fatal("selected active identity missing")
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "proxy-secret") || strings.Contains(string(raw), "password=hidden") {
		t.Fatal("credentials exposed")
	}
	if err := config.WriteSettings(map[string]any{"public_active_fields": []string{"id"}, "public_history_fields": []string{"result"}}); err != nil {
		t.Fatal(err)
	}
	after := string(app.publicStatusJSON())
	if strings.Contains(after, "chosen-user") || strings.Contains(after, "chosen-node") || strings.Contains(after, "friendly-key-name") {
		t.Fatal("revoked fields survived cache")
	}
}

func TestPublicStatusSharesManagementThemeAndOnlyConfiguredBackground(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	app := NewServer(ServerDeps{Cfg: config.GetProvider()})
	for _, tc := range []struct{ path, contains string }{{"/status.css", "--gold: #f0bd5c"}, {"/status.css", ".bg-veil"}, {"/status-theme.js", "function applyThemeColorFromBg"}, {"/status", "/status-theme.js"}} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatalf("theme asset unavailable: %s %d", tc.path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/status/background", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.Len() < 100 {
		t.Fatal("default background unavailable")
	}
	if err := config.WriteSettings(map[string]any{"background_image": "url('/assets/../../config/config.json')"}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	app.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/status/background", nil))
	if w.Code != 404 {
		t.Fatal("background path escaped allowed asset")
	}
	if err := config.WriteSettings(map[string]any{"background_image": "#002fa7", "font_size": "16px"}); err != nil {
		t.Fatal(err)
	}
	appearance := publicAppearance(config.GetProvider())
	if appearance["background_image"] != "#002fa7" || appearance["font_size"] != "16px" {
		t.Fatal(appearance)
	}
	for _, path := range []string{"/status.css", "/status-theme.js", "/status/background"} {
		w = httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 405 {
			t.Fatal("theme endpoint accepted write")
		}
	}
}

func TestPublicPagesPermitTheirLinkedStylesAndKeepCredentialFormOffline(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	app := NewServer(ServerDeps{Cfg: config.GetProvider()})
	for _, page := range []struct{ path, css string }{{"/status", "/status.css"}, {"/credentials", "/credentials.css"}} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest("GET", page.path, nil))
		csp := w.Header().Get("Content-Security-Policy")
		if w.Code != 200 || !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || !strings.Contains(w.Body.String(), page.css) {
			t.Fatalf("linked style blocked by page policy: %s %s", page.path, csp)
		}
		if page.path == "/credentials" && (!strings.Contains(csp, "connect-src 'self'") || !strings.Contains(csp, "form-action 'none'") || strings.Contains(w.Body.String(), "{{PUBLIC_APPEARANCE}}") || !strings.Contains(w.Body.String(), "/credentials-theme.js")) {
			t.Fatal("credential theme broke offline contract")
		}
		asset := httptest.NewRecorder()
		app.Handler().ServeHTTP(asset, httptest.NewRequest("GET", page.css, nil))
		if asset.Code != 200 || !strings.HasPrefix(asset.Header().Get("Content-Type"), "text/css") || !strings.Contains(asset.Body.String(), "--gold: #f0bd5c") {
			t.Fatal("missing or incorrect stylesheet")
		}
	}
	for _, path := range []string{"/credentials.css", "/credentials-theme.js"} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 405 {
			t.Fatal("credential assets accepted a write")
		}
	}
}

func TestPublicAssetCachingUsesOnlyCurrentVersionedStaticURLs(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	app := NewServer(ServerDeps{Cfg: config.GetProvider()})
	fetch := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	bg := "/status/background.jpg?v=" + defaultPublicBackground().version
	for _, page := range []string{"/status", "/credentials"} {
		w := fetch(page)
		if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), bg) ||
			strings.Contains(w.Body.String(), "{{ASSET_VERSION}}") || !strings.Contains(w.Body.String(), ".css?v=") {
			t.Fatal("page shell must remain fresh and link versioned assets", page)
		}
	}
	for path, asset := range publicAssets() {
		w := fetch(path + "?v=" + asset.version)
		want := versionedPublicCache
		if path == "/credentials.js" {
			want = "no-store"
		}
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != want {
			t.Fatal(path, w.Code, w.Header())
		}
		if w := fetch(path + "?v=old"); w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("stale version must not cache current bytes", path)
		}
	}
	if w := fetch(bg); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != versionedPublicCache {
		t.Fatal("versioned background is not cacheable", w.Code, w.Header())
	}
	if w := fetch("/status/background.jpg?v=old"); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("stale background URL accepted", w.Code, w.Header())
	}
	if w := fetch("/status/data?part=active"); w.Header().Get("Cache-Control") != publicStatusCacheControl || w.Header().Get("ETag") == "" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatal("unexpected live statistics caching headers", w.Header())
	}
}

func TestPublicQueryAndBearerCompatibilityAndFirstProjectIdentity(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "identity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	stats.Init(store)
	defer stats.Close()
	calls := 0
	var attemptedKeys []string
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		attemptedKeys = append(attemptedKeys, r.Header.Get("X-Goog-Api-Key"))
		if r.URL.Query().Has("key") {
			t.Error("incoming packet leaked to Google URL")
		}
		found := false
		for _, active := range stats.ActiveRequests() {
			if active.UseID == "identity-first" && active.ThinkingStrength == "LOW" {
				found = true
				break
			}
		}
		if !found {
			t.Error("active request did not record the upstream thinking level")
		}
		if calls == 1 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
			return
		}
		if len(attemptedKeys) != 2 || attemptedKeys[0] == attemptedKeys[1] {
			t.Error("retry did not rotate to the next credential group")
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})
	token := publicTestAccountsToken([]credentialAccount{{ProjectID: "identity-first", Key: "first-key"}, {ProjectID: "identity-second", Key: "second-key"}})
	for _, auth := range []bool{false, true} {
		req, _ := http.NewRequest("GET", server.URL+"/express/no/v1beta/models?key="+url.QueryEscape(token), nil)
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal("compatible authentication rejected", resp.StatusCode)
		}
	}
	req, _ := http.NewRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent?key="+url.QueryEscape(token), strings.NewReader(`{"userId":"forged","generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	req.Header.Set("X-User-Id", "forged-header")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	stats.Close()
	page, err := store.History(1, 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err, page)
	}
	item := page.Items[0]
	successfulProject := map[string]string{"first-key": "identity-first", "second-key": "identity-second"}[attemptedKeys[len(attemptedKeys)-1]]
	if item.UseID != "identity-first" || successfulProject == "" || !strings.Contains(item.ToolTransportAudit, `"successful_express_project":"`+successfulProject+`"`) || !strings.Contains(item.ToolTransportAudit, `"request_adjusted":false`) {
		t.Fatal("request identity or adjustment audit wrong", item)
	}
	publicRows, err := store.PublicRecent([]string{"thinking_strength"})
	if err != nil || len(publicRows) != 1 || publicRows[0]["thinking_strength"] != "LOW" {
		t.Fatal("public history did not retain the upstream thinking level", publicRows, err)
	}
}

func TestPublicStatusShowsUnspecifiedThinkingAndBlanksUnknownValues(t *testing.T) {
	adjusted := false
	for _, tc := range []struct {
		strength, channel, want string
	}{
		{"未指定", "express", "未指定"},
		{"LOW", "express", "LOW"},
		{"", "express", ""},
		{"不知道", "express", ""},
		{"HIGH", "anonymous", ""},
	} {
		active := stats.ActiveRequest{RequestAdjusted: &adjusted, ThinkingStrength: tc.strength}
		active.Channel = tc.channel
		if got := publicActiveExtras(active)["thinking_strength"]; got != tc.want {
			t.Fatalf("active strength=%q channel=%s: got %v, want %q", tc.strength, tc.channel, got, tc.want)
		}
	}
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i, row := range []struct{ channel, audit string }{
		{"express", `{"request_adjusted":false}`},
		{"express", `{"request_adjusted":false,"thinking_strength":"LOW"}`},
		{"express", `{"request_adjusted":true}`},
		{"anonymous", `{"request_adjusted":false}`},
		{"express", `{"request_adjusted":false,"thinking_strength":"未指定"}`},
		{"express", `{"request_adjusted":false,"thinking_strength":"不知道"}`},
		{"express", `invalid audit`},
	} {
		if err := store.Insert(db.UsageRecord{TS: int64(i + 1), UsageAccounting: db.UsageAccounting{Channel: row.channel}, ToolTransportAudit: row.audit}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.PublicRecent([]string{"thinking_strength"})
	if err != nil || len(rows) != 7 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	for i, want := range []any{"", "", "未指定", "", "", "LOW", ""} {
		if got := rows[i]["thinking_strength"]; got != want {
			t.Errorf("row %d: got %v, want %v", i, got, want)
		}
	}
}

func TestPublicStatusPresentationTransformsAndActiveOnlyPayload(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	if got := publicDisplayValue("node_name", "example-provider@nodes Tokyo", "example-provider@nodes"); got != "Tokyo" {
		t.Fatal(got)
	}
	finish := publicDisplayValue("finish_reason", `{"reason":"UNKNOWN_CODE","status":502,"error":"details"}`, "").(map[string]any)
	if finish["label"] != "HTTP 502" || !strings.Contains(finish["detail"].(string), "details") {
		t.Fatal(finish)
	}
	known := publicDisplayValue("finish_reason", `{"reason":"MAX_TOKENS","status":200,"error":""}`, "").(map[string]any)
	if known["label"] != "达到输出上限" {
		t.Fatal(known)
	}
	for code, want := range map[string]string{"MALFORMED_FUNCTION_CALL": "工具调用错误", "MALFORMED_RESPONSE": "响应格式错误"} {
		reason := publicFinishReason(code, http.StatusOK, "", false, false).(map[string]any)
		if reason["label"] != want || reason["detail"] != code {
			t.Fatal(reason)
		}
	}
	canceledOut := publicFinishReason("", 499, "client canceled request", false, true).(map[string]any)
	if canceledOut["label"] != "出字取消" {
		t.Fatal(canceledOut)
	}
	if publicDisplayValue("request_adjusted", `{"request_adjusted":false}`, "").(*bool) == nil {
		t.Fatal("adjustment false lost")
	}
	app := NewServer(ServerDeps{Cfg: config.GetProvider()})
	var part map[string]any
	json.Unmarshal(app.publicStatusJSON(true), &part)
	if part["active"] == nil || part["run"] != nil || part["history"] != nil || part["policy"] != nil {
		t.Fatal("active poll contains full stats", part)
	}
	if !strings.Contains(string(app.publicStatusJSON()), "avg_attempt_ms") {
		t.Fatal("full stats lost summary")
	}
}

func TestPublicAttemptFieldsSecondPrecisionAndStartTimeSorting(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		active := []string{"username", "tried_nodes", "pvp_attempts", "current_wait_ms", "express_group"}
		history := []string{"time", "tried_nodes", "pvp_attempts", "express_group"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Init(store)
	defer stats.Close()
	stamp := time.Now().Truncate(time.Minute).Add(-3 * time.Second).Unix()
	if err := store.Insert(db.UsageRecord{TS: stamp, ToolTransportAudit: `{"node_visits":2,"tried_nodes":2,"pvp_attempts":3,"last_express_project":"current-project","last_express_group":"2"}`}); err != nil {
		t.Fatal(err)
	}
	stats.StartReq("sort-z", "gemini-test", "Zulu", "auth", true)
	defer stats.StopReq("sort-z")
	stats.StartReq("sort-a", "gemini-test", "alpha", "auth", true)
	defer stats.StopReq("sort-a")
	stats.UpdateReq("sort-a", func(a *stats.ActiveRequest) {
		a.ExpressProject = "effective-project"
		a.ExpressGroup = "2"
		a.StartedAt -= 5
	})
	attempt := stats.BeginUpstreamAttempt("sort-a", stats.UpstreamExpress, "node-a")
	defer attempt.Close()
	app := NewServer(ServerDeps{Cfg: config.GetProvider(), Stats: store})
	var data struct{ Active, History []map[string]any }
	if err := json.Unmarshal(app.publicStatusJSON(), &data); err != nil {
		t.Fatal(err)
	}
	alpha, zulu := -1, -1
	for i, row := range data.Active {
		switch row["username"] {
		case "alpha":
			alpha = i
			if row["tried_nodes"] != float64(1) || row["pvp_attempts"] != float64(1) || row["current_wait_ms"] == nil || row["express_group"] != "effective-project" {
				t.Fatal(row)
			}
		case "Zulu":
			zulu = i
		}
	}
	if alpha < 0 || zulu < 0 || alpha <= zulu {
		t.Fatal("requests not sorted by newest start time", data.Active)
	}
	h := data.History[0]
	if h["time"] != float64(stamp) || h["tried_nodes"] != float64(2) || h["pvp_attempts"] != float64(3) || h["express_group"] != "current-project" {
		t.Fatal("history precision/count/project wrong", h)
	}
	attempt.MarkFirstData()
	app.status.invalidate()
	json.Unmarshal(app.publicStatusJSON(true), &data)
	for _, row := range data.Active {
		if row["username"] == "alpha" && row["current_wait_ms"] != nil {
			t.Fatal("wait field still set after first data", row)
		}
	}
}

func TestRequestTotal429CountsHTTPAndStreamErrorsOnceAcrossKeysAndNodes(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Init(store)
	defer stats.Close()
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls <= 3 {
			fmt.Fprint(w, "data: {\"error\":{\"code\":429,\"status\":\"RESOURCE_EXHAUSTED\",\"message\":\"quota in stream\"}}\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"success\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1,\"totalTokenCount\":2}}\n\n")
	})
	token := publicTestAccountsToken([]credentialAccount{{ProjectID: "first-counter", Key: "key-a"}, {ProjectID: "second-counter", Key: "key-b"}})
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode != 200 || !strings.Contains(string(raw), "success") {
			t.Fatal(resp.StatusCode, string(raw))
		}
	}
	stats.Close()
	page, err := store.History(1, 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatal(err, page)
	}
	var first, second map[string]any
	json.Unmarshal([]byte(page.Items[1].ToolTransportAudit), &first)
	json.Unmarshal([]byte(page.Items[0].ToolTransportAudit), &second)
	if first["rate_limits"] != float64(3) || first["pvp_attempts"] != float64(4) || first["node_visits"] != float64(2) {
		t.Fatal("HTTP/body 429 lost, duplicated or streak reset early", first)
	}
	if second["rate_limits"] != float64(0) || second["pvp_attempts"] != float64(1) || second["node_visits"] != float64(1) {
		t.Fatal("same user's next request inherited counters", second)
	}
}

func TestPublicActiveStatusUsesFinalErrorAfterCompletion(t *testing.T) {
	request := stats.ActiveRequest{ExpressHTTPStatus: 429}
	live := publicActiveExtras(request)
	if live["http_status"] != 429 || live["finish_reason"] != nil {
		t.Fatal("live request should display the last upstream status", live)
	}
	request.FinishedAt = 1
	request.FinalStatus = 502
	request.ErrorReason = "unexpected EOF"
	finished := publicActiveExtras(request)
	reason, ok := finished["finish_reason"].(map[string]any)
	detail, _ := reason["detail"].(string)
	if finished["http_status"] != 502 || !ok || reason["label"] != "HTTP 502" || !strings.HasPrefix(detail, "HTTP 502 | ") || !strings.Contains(detail, "unexpected EOF") {
		t.Fatal("finished request should display its final status and 4-part error", finished)
	}
}

func TestLiveRecordNumberMatchesFinishedHistory(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		fields := []string{"record_id", "username", "tps"}
		c.PublicActiveFields = &fields
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Init(store)
	defer stats.Close()
	stats.StartReq("live-record-number", "gemini-test", "record-user", "auth", true)
	app := NewServer(ServerDeps{Cfg: config.GetProvider(), Stats: store})
	var data struct{ Active []map[string]any }
	json.Unmarshal(app.publicStatusJSON(true), &data)
	var number float64
	for _, row := range data.Active {
		if n, ok := row["record_id"].(float64); ok && n > 0 && row["username"] == "record-user" {
			number = n
			if row["tps"] != nil {
				t.Fatal("TPS should be empty before completion", row)
			}
		}
	}
	if number <= 0 {
		t.Fatal("live record has no number", data)
	}
	stats.Record(db.UsageRecord{ReqID: "live-record-number", TS: time.Now().Unix(), Success: true,
		ResponseMode: string(ResponseIncrement), CandidatesTokens: 120, OutputMs: 3000, TotalMs: 12000})
	stats.StopReq("live-record-number")
	found := false
	for _, item := range stats.PublicRequests() {
		if item.ReqID == "live-record-number" {
			found = item.TPS != nil && *item.TPS == 40
		}
	}
	if !found {
		t.Fatal("retained request has no TPS")
	}
	stats.Close()
	history, err := store.History(1, 10)
	if err != nil || len(history.Items) != 1 || float64(history.Items[0].ID) != number {
		t.Fatal("record number changed after completion", number, history, err)
	}
	rows, err := store.PublicRecent([]string{"tps"})
	if err != nil || len(rows) != 1 || rows[0]["tps"] != float64(40) {
		t.Fatal("history TPS did not use output duration", rows, err)
	}
	now := time.Now().Unix() + 1
	if err := store.Insert(db.UsageRecord{TS: now, Success: true, ResponseMode: string(ResponseSingle),
		CandidatesTokens: 100, TotalMs: 12000, UpstreamTTFBMs: 10000}); err != nil {
		t.Fatal(err)
	}
	rows, _, err = store.PublicRecentPage([]string{"tps"}, now, 1, 10)
	if err != nil || len(rows) != 1 || rows[0]["tps"] != float64(50) {
		t.Fatal("single response TPS did not start at the upstream first data", rows, err)
	}
	if err := store.Insert(db.UsageRecord{TS: now + 1, Success: true, StatusCode: 200,
		Integrity: "content_filter", ErrorReason: "safety block: Express response blocked",
		CandidatesTokens: 2273, OutputMs: 42070}); err != nil {
		t.Fatal(err)
	}
	rows, _, err = store.PublicRecentPage([]string{"finish_reason"}, now+1, 1, 10)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	reason := publicDisplayValue("finish_reason", rows[0]["finish_reason"], "").(map[string]any)
	if reason["label"] != "审查截断" || reason["detail"] != "safety block: Express response blocked" {
		t.Fatal("historical safety truncation lost the upstream detail", reason)
	}
}

func TestPublicWinnerEventsAndTableLayoutSettings(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		active := []string{"id", "model"}
		history := []string{"time", "result"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Init(store)
	defer stats.Close()
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	for _, body := range []string{`{"settings":{"public_table_layout":{"active_widths":{"unknown":12}}}}`, `{"settings":{"public_table_layout":{"row_height":-2}}}`} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, widths := range []string{`{"model":222,"username":160}`, `{"model":190}`} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(`{"settings":{"public_table_layout":{"active_widths":`+widths+`,"row_height":72}}}`)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	got := config.PublicTableLayout(config.GetProvider())
	if got.ActiveWidths["model"] != 190 || len(got.ActiveWidths) != 1 || got.RowHeight != 72 {
		t.Fatal(got)
	}
	stats.StartReq("private-winner-request", "gemini-test", "winner-user", "auth", true)
	stats.UpdateReq("private-winner-request", func(a *stats.ActiveRequest) { a.OutputStarted = true; a.UpstreamTTFBMs = 12345 })
	stats.StopReq("private-winner-request")
	var data struct {
		Winners []struct {
			ID, Username, Model string
			FirstMs             int64 `json:"first_ms"`
			WonAt               int64 `json:"won_at"`
			ExpiresAt           int64 `json:"expires_at"`
			FinishedAt          int64 `json:"finished_at"`
		}
	}
	raw := app.publicStatusJSON(true)
	if strings.Contains(string(raw), "private-winner-request") {
		t.Fatal("raw request id leaked")
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Winners) != 1 || data.Winners[0].Username != "神秘选手" || data.Winners[0].FirstMs != 12345 || data.Winners[0].FinishedAt == 0 || data.Winners[0].ExpiresAt-data.Winners[0].FinishedAt != 60000 {
		t.Fatal(string(raw))
	}
	var full map[string]json.RawMessage
	if json.Unmarshal(app.publicStatusJSON(), &full) != nil || len(full["winners"]) == 0 || len(full["table_layout"]) == 0 {
		t.Fatal("missing full payload fields")
	}
}

func TestPublicPauseWhenUnfocusedDefaultsAndSaving(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys})
	if config.PublicPauseWhenUnfocused(config.GetProvider()) {
		t.Fatal("must default to continued background refresh")
	}
	for _, value := range []string{"true", "false"} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(`{"settings":{"public_pause_when_unfocused":`+value+`}}`)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		app.status.invalidate()
		var data struct {
			Refresh struct {
				Pause bool `json:"pause_when_unfocused"`
			}
		}
		if json.Unmarshal(app.publicStatusJSON(), &data) != nil || data.Refresh.Pause != (value == "true") {
			t.Fatal("refresh configuration not published")
		}
	}
}

func TestPublicBattleDayStart(t *testing.T) {
	boundary := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	for _, offset := range []time.Duration{-time.Second, 0, time.Second} {
		want := boundary
		if offset < 0 {
			want = boundary.AddDate(0, 0, -1)
		}
		if got := publicBattleDayStart(boundary.Add(offset)); !got.Equal(want) {
			t.Errorf("offset %v: got %v, want %v", offset, got, want)
		}
	}
}

func TestPublicStatusActivePollingAndPagingShareSummary(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().Unix()
	for _, stamp := range []int64{now - 2, now - 1, now - 90000} {
		if err := store.Insert(db.UsageRecord{TS: stamp, Success: true, StatusCode: 200}); err != nil {
			t.Fatal(err)
		}
	}
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	app.publicStatusPageJSON(true, 1, 20)
	if !app.status.historyAt.IsZero() || !app.status.summaryAt.IsZero() {
		t.Fatal("active-only request ran historical queries")
	}
	app.publicStatusPageJSON(false, 1, 1)
	summaryAt := app.status.summaryAt
	raw := app.publicStatusPageJSON(false, 100, 1)
	var page struct {
		Total int       `json:"history_total"`
		Page  int       `json:"history_page"`
		Run   publicRun `json:"run_today"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	wantDaily := 0
	for _, stamp := range []int64{now - 2, now - 1} {
		if stamp*1000 >= page.Run.Since {
			wantDaily++
		}
	}
	if page.Total != 2 || page.Page != 2 || page.Run.Requests != int64(wantDaily) {
		t.Fatalf("unexpected history window or page: %+v", page)
	}
	if !app.status.summaryAt.Equal(summaryAt) || len(app.status.historyPages) != 2 {
		t.Fatal("paging rebuilt the shared summary or discarded the first page")
	}
}

func TestPublicLeaderboardUsesRequestedMetrics(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().Unix()
	expensive, expensiveCNY, extraUSD, extraCNY, cheap := 5.0, 36.5, 2.0, 14.5, 1.0
	for _, r := range []db.UsageRecord{
		{TS: now, UseID: "winner", Model: "gemini-c", Success: true, UpstreamTTFBMs: 200, TotalMs: 5000, ToolTransportAudit: `{"rate_limits":2}`},
		{TS: now, UseID: "winner", Model: "gemini-a", Success: true, UpstreamTTFBMs: 1400, TotalMs: 10000},
		{TS: now, UseID: "winner", Model: "gemini-b", StatusCode: 429, TotalMs: 60000, ToolTransportAudit: `{"rate_limits":7}`},
		{TS: now, UseID: "other", Model: "gemini-b", Success: true, UpstreamTTFBMs: 300, TotalMs: 12000, UsageAccounting: db.UsageAccounting{CostUSD: &expensive, CostCNY: &expensiveCNY}},
		{TS: now, UseID: "other", Model: "gemini-b", StatusCode: 500, TotalMs: 2000, UsageAccounting: db.UsageAccounting{CostUSD: &extraUSD, CostCNY: &extraCNY}},
		{TS: now, UseID: "unpriced", StatusCode: 429, TotalMs: 90000, TotalTokens: 100000},
		{TS: now, UseID: "cheap", Success: true, UpstreamTTFBMs: 400, TotalMs: 1500, TotalTokens: 90000, UsageAccounting: db.UsageAccounting{CostUSD: &cheap}},
		{TS: now - 90000, UseID: "winner", Success: true, UpstreamTTFBMs: 1, TotalMs: 90000},
	} {
		if err := store.Insert(r); err != nil {
			t.Fatal(err)
		}
	}
	players, err := store.PublicPlayerStatsSince(now - 86400)
	if err != nil {
		t.Fatal(err)
	}
	boards := buildPublicLeaderboard(players, true, "", []byte("test"), nil)
	nicknames := map[string]string{"winner": "同名", "other": "同名"}
	named := buildPublicLeaderboard(players, true, "", []byte("test"), nicknames)
	fastest := named["fastest"].([]map[string]any)
	if len(fastest) < 2 || fastest[0]["username"] != "同名" || fastest[1]["username"] != "同名" || fastest[0]["first_ms"] == fastest[1]["first_ms"] {
		t.Fatal("same nickname changed player grouping", fastest)
	}
	hidden := buildPublicLeaderboard(players, false, "", []byte("test"), nicknames)
	if hidden["fastest"].([]map[string]any)[0]["username"] == "同名" {
		t.Fatal("nickname shown while user IDs are hidden")
	}
	checks := []struct {
		board, user string
		fields      map[string]any
	}{
		{"winners", "winner", map[string]any{"success": int64(2), "most_used_model": "gemini-a"}},
		{"rate_limits", "winner", map[string]any{"total_429": int64(9), "max_single_429": int64(7), "max_wait_ms": int64(60000), "total_wait_ms": int64(75000), "requests": int64(3)}},
		{"fastest", "winner", map[string]any{"first_ms": int64(200), "model": "gemini-c"}},
		{"hardest", "other", map[string]any{"max_total_ms": int64(12000), "total_ms_sum": int64(12000)}},
		{"spending", "other", map[string]any{"cost_usd": 7.0, "cost_cny": 51.0, "max_cost_usd": 5.0, "max_cost_cny": 36.5}},
	}
	for _, check := range checks {
		rows := boards[check.board].([]map[string]any)
		if len(rows) == 0 || rows[0]["username"] != check.user {
			t.Fatalf("%s: %v", check.board, rows)
		}
		for key, value := range check.fields {
			if rows[0][key] != value {
				t.Fatalf("%s.%s: got %v, want %v", check.board, key, rows[0][key], value)
			}
		}
	}
	// rate_limits 榜仅统计 Total429 > 0 的选手（other/cheap 等 0 次 429 选手不入榜）
	rlRows := boards["rate_limits"].([]map[string]any)
	for _, r := range rlRows {
		if r["total_429"].(int64) <= 0 {
			t.Fatalf("rate_limits board must exclude players with total_429 == 0: %+v", rlRows)
		}
	}
	// 前 10 名支持（共 12 名选手时输出 10 名）
	var many []db.PublicPlayerStats
	for i := 1; i <= 12; i++ {
		many = append(many, db.PublicPlayerStats{
			RawUser:      fmt.Sprintf("p%02d", i),
			Requests:     int64(20 - i),
			Success:      int64(20 - i),
			Total429:     int64(12 - i), // p12 有 0 次 429，应被过滤
			MaxSingle429: int64(12 - i),
			MinFirstMs:   int64(i * 100),
			MaxSuccessMs: int64((20 - i) * 1000),
			HasCostUSD:   true,
			CostUSD:      float64(20 - i),
		})
	}
	boards10 := buildPublicLeaderboard(many, true, "", []byte("test"), nil)
	if got := len(boards10["winners"].([]map[string]any)); got != 10 {
		t.Fatalf("expected top 10 winners, got %d", got)
	}
	rl10 := boards10["rate_limits"].([]map[string]any)
	if len(rl10) != 10 {
		t.Fatalf("expected top 10 rate_limits (out of 11 with >0 429), got %d", len(rl10))
	}
	for _, r := range rl10 {
		if r["total_429"].(int64) <= 0 {
			t.Fatalf("zero 429 player leaked into top 10 rate_limits: %+v", r)
		}
	}
}

func TestPublicStatusHourlySuccess72hWindowCacheAndActiveIsolation(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().Unix()
	curHour := (now / 3600) * 3600
	startHour := curHour - 71*3600
	for _, r := range []db.UsageRecord{
		{TS: startHour - 10, Success: true, StatusCode: 200},
		{TS: startHour + 5, Success: true, StatusCode: 200},
		{TS: curHour - 3600 + 10, Success: true, StatusCode: 200},
		{TS: curHour - 3600 + 20, Success: false, StatusCode: 499},
		{TS: curHour + 1, Success: true, StatusCode: 200},
		{TS: curHour + 2, Success: false, StatusCode: 500},
	} {
		if err := store.Insert(r); err != nil {
			t.Fatal(err)
		}
	}

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})

	// Active-only poll must stay lightweight and omit hourly_success_72h without querying DB.
	var activePart map[string]any
	if err := json.Unmarshal(app.publicStatusPageJSON(true, 1, 20), &activePart); err != nil {
		t.Fatal(err)
	}
	if _, exists := activePart["hourly_success_72h"]; exists {
		t.Fatalf("active-only payload must not contain hourly_success_72h: %v", activePart)
	}
	if !app.status.hourlySuccessAt.IsZero() {
		t.Fatal("active-only poll populated hourly success cache")
	}

	var full struct {
		Timezone      string `json:"timezone"`
		TimezoneLabel string `json:"timezone_label"`
		Hourly        struct {
			Timezone      string                        `json:"timezone"`
			TimezoneLabel string                        `json:"timezone_label"`
			Hours         int                           `json:"hours"`
			Buckets       []db.PublicHourlySuccessPoint `json:"buckets"`
		} `json:"hourly_success_72h"`
	}
	if err := json.Unmarshal(app.publicStatusPageJSON(false, 1, 20), &full); err != nil {
		t.Fatal(err)
	}
	if full.Timezone != "Asia/Shanghai" || full.TimezoneLabel != "UTC+8" ||
		full.Hourly.Timezone != "Asia/Shanghai" || full.Hourly.TimezoneLabel != "UTC+8" ||
		full.Hourly.Hours != 72 || len(full.Hourly.Buckets) != 72 {
		t.Fatalf("unexpected hourly payload meta: tz=%q/%q hourly=%+v (len=%d)", full.Timezone, full.TimezoneLabel, full.Hourly, len(full.Hourly.Buckets))
	}
	b := full.Hourly.Buckets
	if b[0].Hour != startHour || b[0].Requests != 1 || b[0].Success != 1 {
		t.Fatalf("first bucket mismatch: %+v", b[0])
	}
	if b[70].Requests != 2 || b[70].Success != 1 || b[70].Canceled != 1 {
		t.Fatalf("prev hour bucket mismatch: %+v", b[70])
	}
	if b[71].Hour != curHour || b[71].Requests != 2 || b[71].Success != 1 || b[71].Canceled != 0 {
		t.Fatalf("current hour bucket mismatch: %+v", b[71])
	}

	// Resetting stats bumps StatsRevision and must invalidate hourly cache immediately.
	if _, err := store.ResetAll(); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(app.publicStatusPageJSON(false, 1, 20), &full); err != nil {
		t.Fatal(err)
	}
	for i, pt := range full.Hourly.Buckets {
		if pt.Requests != 0 || pt.Success != 0 || pt.Canceled != 0 {
			t.Fatalf("bucket %d not cleared after ResetAll: %+v", i, pt)
		}
	}
}

func TestPublicViewersDeduplicateAndExpire(t *testing.T) {
	var viewers publicViewers
	now := time.Now()
	const first = "0123456789abcdef0123456789abcdef"
	const second = "fedcba9876543210fedcba9876543210"
	for _, tc := range []struct {
		id   string
		at   time.Duration
		want int
	}{
		{"invalid", 0, 0},
		{first, 0, 1},
		{first, 10 * time.Second, 1},
		{second, 15 * time.Second, 2},
		{"", 40 * time.Second, 1},
		{"", 45 * time.Second, 0},
	} {
		if got := viewers.count(tc.id, now.Add(tc.at)); got != tc.want {
			t.Fatalf("at %v: got %d viewers, want %d", tc.at, got, tc.want)
		}
	}
}

func TestPublicModelNamesPreservedAcrossActiveAndHistory(t *testing.T) {
	for _, name := range []string{"Nano Banana 2", "自定义模型", "Gemini-4-argon", "publishers/google/models/gemini-4-argon", "gemini-" + strings.Repeat("x", 120), "<model & variant>", ""} {
		t.Run(name, func(t *testing.T) {
			if got := publicModel(name); got != name {
				t.Fatalf("model name = %q, want %q", got, name)
			}
			columns := []config.PublicField{{ID: "model", Label: "使用模型", Kind: "text"}}
			active := formatPublicActiveRow(stats.ActiveRequest{Model: name}, "test", columns, "", nil)
			history := []map[string]any{{"model": name}}
			formatPublicHistoryRows(history, "", nil)
			if active["model"] != name || history[0]["model"] != name {
				t.Fatalf("active/history changed model name: %v / %v", active, history)
			}
		})
	}
}

func TestPublicModelNamesStillRedactCredentials(t *testing.T) {
	for _, secret := range []string{"AQ." + strings.Repeat("x", 28), "AIza" + strings.Repeat("y", 28), "Bearer test-secret-value"} {
		if got := publicModel("custom " + secret); got != "custom [已隐藏凭据]" {
			t.Fatalf("credential not redacted: %q", got)
		}
	}
}

func TestPublicStatusRunYesterdayWindowAndPersonalIsolation(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	dayStart := publicBattleDayStart(time.Now()).Unix()
	yesterdayStart := dayStart - 86400
	usdYesterday, cnyYesterday := 1.5, 10.8
	usdToday, usdOlder, usdPersonal := 3.0, 7.0, 88.0

	for _, rec := range []db.UsageRecord{
		// 前日请求（边界外 1 秒）：不计入 run_yesterday 与 run_today
		{
			TS: yesterdayStart - 1, ReqID: "older-pub", UseID: "u1", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 50, CandidatesTokens: 50, TotalTokens: 100,
			UpstreamTTFBMs: 200, TotalMs: 1200, UsageAccounting: db.UsageAccounting{CostUSD: &usdOlder},
		},
		// 昨日左闭边界请求：计入 run_yesterday
		{
			TS: yesterdayStart, ReqID: "yesterday-ok", UseID: "u1", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 120, CandidatesTokens: 240, TotalTokens: 360,
			UpstreamTTFBMs: 300, AttemptTTFBMs: 200, TotalMs: 1500,
			UsageAccounting: db.UsageAccounting{CachedTokens: 30, CostUSD: &usdYesterday, CostCNY: &cnyYesterday},
		},
		// 昨日取消请求：计入 run_yesterday
		{
			TS: dayStart - 1, ReqID: "yesterday-cancel", UseID: "u2", Model: "gemini-3.8-flash",
			Success: false, StatusCode: 499, TotalMs: 900,
		},
		// 昨日 is_personal=1 个人服务请求：绝不计入 run_yesterday
		{
			TS: dayStart - 600, ReqID: "yesterday-personal", UseID: "u1", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 500, CandidatesTokens: 500, TotalTokens: 1000,
			TotalMs: 1000, PersonalDirect: true, UsageAccounting: db.UsageAccounting{CostUSD: &usdPersonal},
		},
		// 今日左闭边界请求（ts == dayStart）：只计入 run_today，绝不计入 run_yesterday
		{
			TS: dayStart, ReqID: "today-ok", UseID: "u1", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 40, CandidatesTokens: 60, TotalTokens: 100,
			UpstreamTTFBMs: 150, TotalMs: 750, UsageAccounting: db.UsageAccounting{CostUSD: &usdToday},
		},
	} {
		if err := store.Insert(rec); err != nil {
			t.Fatal(err)
		}
	}

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	// active 局部轮询不应携带 run_yesterday
	activeResp, err := http.Get(server.URL + "/status/data?part=active")
	if err != nil {
		t.Fatal(err)
	}
	activeRaw, _ := io.ReadAll(activeResp.Body)
	activeResp.Body.Close()
	var activeMap map[string]any
	if err := json.Unmarshal(activeRaw, &activeMap); err != nil {
		t.Fatal(err)
	}
	if _, exists := activeMap["run_yesterday"]; exists {
		t.Fatalf("active-only payload must not include run_yesterday: %s", string(activeRaw))
	}

	// 完整 /status/data 请求必须携带精确的 run_yesterday 与 run_today
	resp, err := http.Get(server.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status=%d body=%s", resp.StatusCode, string(raw))
	}

	var payload struct {
		RunToday     publicRun `json:"run_today"`
		RunYesterday publicRun `json:"run_yesterday"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal /status/data: %v", err)
	}
	if payload.RunYesterday.Since != yesterdayStart*1000 {
		t.Fatalf("run_yesterday.since = %d, want %d", payload.RunYesterday.Since, yesterdayStart*1000)
	}
	if payload.RunYesterday.Requests != 2 || payload.RunYesterday.Success != 1 || payload.RunYesterday.Errors != 1 || payload.RunYesterday.Canceled != 1 {
		t.Fatalf("unexpected run_yesterday counts: %+v", payload.RunYesterday)
	}
	if payload.RunYesterday.PromptTokens != 120 || payload.RunYesterday.OutputTokens != 240 || payload.RunYesterday.Tokens != 360 || payload.RunYesterday.CachedTokens != 30 {
		t.Fatalf("unexpected run_yesterday tokens: %+v", payload.RunYesterday)
	}
	if payload.RunYesterday.CostUSD == nil || *payload.RunYesterday.CostUSD != 1.5 || payload.RunYesterday.CostCNY == nil || *payload.RunYesterday.CostCNY != 10.8 {
		t.Fatalf("unexpected run_yesterday cost: usd=%v cny=%v", payload.RunYesterday.CostUSD, payload.RunYesterday.CostCNY)
	}
	if payload.RunToday.Since != dayStart*1000 || payload.RunToday.Requests != 1 || payload.RunToday.Success != 1 || payload.RunToday.Tokens != 100 {
		t.Fatalf("unexpected run_today: %+v", payload.RunToday)
	}
}

func TestPublicStatusSanitizeReturnToAndAppearanceFields(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", "/status"},
		{"/status", "/status"},
		{"/credentials", "/credentials"},
		{"  /credentials  ", "/credentials"},
		{"https://evil.example/credentials", "/status"},
		{"//evil.example", "/status"},
		{"/admin", "/status"},
	} {
		if got := sanitizeStatusPageReturnTo(tc.in); got != tc.want {
			t.Fatalf("sanitizeStatusPageReturnTo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	cfg := config.DefaultConfig()
	app := publicAppearance(config.StaticProvider(cfg))
	for _, key := range []string{
		"bg_focus_x", "bg_focus_y", "mobile_bg_custom", "mobile_bg_size",
		"mobile_bg_focus_x", "mobile_bg_focus_y", "mobile_bg_zoom",
		"mobile_bg_offset_x", "mobile_bg_offset_y",
	} {
		if _, ok := app[key]; !ok {
			t.Fatalf("publicAppearance missing extra appearance field %q", key)
		}
	}
}

// TestPublicStatusNeverExposesClientIP 隐私硬红线回归测试：
// 即使启用了全部公开字段并在数据库/在途快照中写入真实 client_ip，公开 /status/data 响应绝不泄露任何客户端 IP。
func TestPublicStatusNeverExposesClientIP(t *testing.T) {
	allFields := func(active bool) []string {
		out := []string{}
		for _, f := range config.PublicFieldCatalog(active) {
			out = append(out, f.ID)
		}
		return out
	}
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		active := allFields(true)
		history := allFields(false)
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "public-ip-privacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	store := db.NewUsageStore(database)

	const (
		secretIPv4 = "203.0.113.244"
		secretIPv6 = "2001:db8::cafe:beef"
	)
	if err := store.Insert(db.UsageRecord{
		TS:         time.Now().Unix(),
		ReqID:      "public-privacy-hist",
		Model:      "gemini-2.5-pro",
		UseID:      "proj-public-1",
		ClientIP:   secretIPv4,
		Success:    true,
		StatusCode: 200,
		TotalMs:    1200,
	}); err != nil {
		t.Fatal(err)
	}

	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()

	stats.StartReq("public-privacy-live", "gemini-2.5-pro", "proj-public-1", "key-pub", true)
	defer stats.StopReq("public-privacy-live")
	stats.SetReqClientIP("public-privacy-live", secretIPv6)

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	for _, endpoint := range []string{
		"/status/data",
		"/status/data?part=active",
		"/status/data?fields=client_ip",
	} {
		resp, err := http.Get(srv.URL + endpoint)
		if err != nil {
			t.Fatalf("GET %s: %v", endpoint, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", endpoint, resp.StatusCode, string(raw))
		}
		bodyText := string(raw)
		if strings.Contains(bodyText, secretIPv4) || strings.Contains(bodyText, secretIPv6) || strings.Contains(bodyText, `"client_ip"`) {
			t.Fatalf("GET %s leaked client_ip in public response: %s", endpoint, bodyText)
		}
	}

	// 尝试将 client_ip 加入公开字段白名单必须被后台设置接口拒绝。
	for _, settingKey := range []string{"public_active_fields", "public_history_fields"} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest(http.MethodPut, "/api/admin/settings",
			strings.NewReader(`{"settings":{"`+settingKey+`":["client_ip"]}}`)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted client_ip: status=%d body=%s", settingKey, w.Code, w.Body.String())
		}
	}
}

func TestPublicStatusCredentialsAndPersonalDynamicTimezone(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	if _, _, err := tz.Set("Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
		c.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	handler := app.Handler()

	// 1. /status/data 返回动态 timezone / timezone_label 及 hourly_success_72h
	wData := httptest.NewRecorder()
	handler.ServeHTTP(wData, httptest.NewRequest(http.MethodGet, "/status/data", nil))
	if wData.Code != http.StatusOK {
		t.Fatalf("/status/data status=%d", wData.Code)
	}
	var statusData struct {
		Timezone      string `json:"timezone"`
		TimezoneLabel string `json:"timezone_label"`
		Hourly        struct {
			Timezone      string `json:"timezone"`
			TimezoneLabel string `json:"timezone_label"`
		} `json:"hourly_success_72h"`
	}
	if err := json.Unmarshal(wData.Body.Bytes(), &statusData); err != nil {
		t.Fatal(err)
	}
	if statusData.Timezone != "Asia/Tokyo" || statusData.TimezoneLabel != "UTC+9" ||
		statusData.Hourly.Timezone != "Asia/Tokyo" || statusData.Hourly.TimezoneLabel != "UTC+9" {
		t.Fatalf("/status/data dynamic timezone mismatch: %+v", statusData)
	}

	// 2. /status SSR gate 与 /credentials SSR appearance、/auth/discord/me 均携带动态时区
	wStatusPage := httptest.NewRecorder()
	handler.ServeHTTP(wStatusPage, httptest.NewRequest(http.MethodGet, "/status", nil))
	if wStatusPage.Code != http.StatusOK || !strings.Contains(wStatusPage.Body.String(), `"timezone":"Asia/Tokyo"`) || !strings.Contains(wStatusPage.Body.String(), `"timezone_label":"UTC+9"`) {
		t.Fatalf("/status SSR missing dynamic timezone: status=%d", wStatusPage.Code)
	}

	wCredPage := httptest.NewRecorder()
	handler.ServeHTTP(wCredPage, httptest.NewRequest(http.MethodGet, "/credentials", nil))
	if wCredPage.Code != http.StatusOK || !strings.Contains(wCredPage.Body.String(), `"timezone":"Asia/Tokyo"`) || !strings.Contains(wCredPage.Body.String(), `"timezone_label":"UTC+9"`) {
		t.Fatalf("/credentials SSR missing dynamic timezone: status=%d", wCredPage.Code)
	}

	wMe := httptest.NewRecorder()
	handler.ServeHTTP(wMe, httptest.NewRequest(http.MethodGet, "/auth/discord/me", nil))
	if wMe.Code != http.StatusOK || !strings.Contains(wMe.Body.String(), `"timezone":"Asia/Tokyo"`) || !strings.Contains(wMe.Body.String(), `"timezone_label":"UTC+9"`) {
		t.Fatalf("/auth/discord/me missing dynamic timezone: status=%d body=%s", wMe.Code, wMe.Body.String())
	}

	// 3. /status/personal 携带动态时区
	wPersonal := httptest.NewRecorder()
	handler.ServeHTTP(wPersonal, httptest.NewRequest(http.MethodPost, "/status/personal", strings.NewReader(`{"queries":["proj-tz"],"range":"today"}`)))
	if wPersonal.Code != http.StatusOK || !strings.Contains(wPersonal.Body.String(), `"timezone":"Asia/Tokyo"`) || !strings.Contains(wPersonal.Body.String(), `"timezone_label":"UTC+9"`) {
		t.Fatalf("/status/personal missing dynamic timezone: status=%d body=%s", wPersonal.Code, wPersonal.Body.String())
	}

	// 4. 在 5s 缓存窗口内直接切换 tz.Set("UTC")，不手动失效缓存，/status/data 缓存 key 含 tz.Name() 必须立刻返回 UTC
	if _, _, err := tz.Set("UTC"); err != nil {
		t.Fatal(err)
	}
	wDataUTC := httptest.NewRecorder()
	handler.ServeHTTP(wDataUTC, httptest.NewRequest(http.MethodGet, "/status/data", nil))
	var statusUTC struct {
		Timezone      string `json:"timezone"`
		TimezoneLabel string `json:"timezone_label"`
		Hourly        struct {
			Timezone      string `json:"timezone"`
			TimezoneLabel string `json:"timezone_label"`
		} `json:"hourly_success_72h"`
	}
	if err := json.Unmarshal(wDataUTC.Body.Bytes(), &statusUTC); err != nil {
		t.Fatal(err)
	}
	if statusUTC.Timezone != "UTC" || statusUTC.TimezoneLabel != "UTC" ||
		statusUTC.Hourly.Timezone != "UTC" || statusUTC.Hourly.TimezoneLabel != "UTC" {
		t.Fatalf("/status/data cache key did not reflect tz hot-switch: %+v", statusUTC)
	}
}

func TestPublicBattleYesterdayBoundaryAcrossDST(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })

	cases := []struct {
		name           string
		tzName         string
		now            func(loc *time.Location) time.Time
		wantToday      func(loc *time.Location) time.Time
		wantYesterday  func(loc *time.Location) time.Time
		wantSpanSecond int64
	}{
		{
			name:   "America/New_York 春季前拨 23 小时切换日（08:00 后）",
			tzName: "America/New_York",
			now: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 8, 10, 0, 0, 0, loc)
			},
			wantToday: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 8, 8, 0, 0, 0, loc)
			},
			wantYesterday: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 7, 8, 0, 0, 0, loc)
			},
			wantSpanSecond: 23 * 3600,
		},
		{
			name:   "America/New_York 秋季回拨 25 小时切换日（08:00 后）",
			tzName: "America/New_York",
			now: func(loc *time.Location) time.Time {
				return time.Date(2026, 11, 1, 10, 0, 0, 0, loc)
			},
			wantToday: func(loc *time.Location) time.Time {
				return time.Date(2026, 11, 1, 8, 0, 0, 0, loc)
			},
			wantYesterday: func(loc *time.Location) time.Time {
				return time.Date(2026, 10, 31, 8, 0, 0, 0, loc)
			},
			wantSpanSecond: 25 * 3600,
		},
		{
			name:   "Europe/London 春季前拨 23 小时切换日（08:00 前归属前一日）",
			tzName: "Europe/London",
			now: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 30, 7, 30, 0, 0, loc)
			},
			wantToday: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 29, 8, 0, 0, 0, loc)
			},
			wantYesterday: func(loc *time.Location) time.Time {
				return time.Date(2026, 3, 28, 8, 0, 0, 0, loc)
			},
			wantSpanSecond: 23 * 3600,
		},
		{
			name:   "Europe/London 秋季回拨 25 小时切换日（08:00 后）",
			tzName: "Europe/London",
			now: func(loc *time.Location) time.Time {
				return time.Date(2026, 10, 25, 9, 0, 0, 0, loc)
			},
			wantToday: func(loc *time.Location) time.Time {
				return time.Date(2026, 10, 25, 8, 0, 0, 0, loc)
			},
			wantYesterday: func(loc *time.Location) time.Time {
				return time.Date(2026, 10, 24, 8, 0, 0, 0, loc)
			},
			wantSpanSecond: 25 * 3600,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loc, _, err := tz.Set(tc.tzName)
			if err != nil {
				t.Fatal(err)
			}
			now := tc.now(loc)
			wantToday := tc.wantToday(loc)
			wantYest := tc.wantYesterday(loc)

			gotToday := publicBattleDayStart(now)
			gotYest := publicBattleYesterdayStart(now)
			if !gotToday.Equal(wantToday) || !gotYest.Equal(wantYest) {
				t.Fatalf("battle day start mismatch: today=%v (want %v) yesterday=%v (want %v)",
					gotToday, wantToday, gotYest, wantYest)
			}
			if span := gotToday.Unix() - gotYest.Unix(); span != tc.wantSpanSecond {
				t.Fatalf("DST yesterday span=%ds, want %ds", span, tc.wantSpanSecond)
			}

			rk, fromTS, toTS, errMsg := parsePersonalRange("yesterday", now)
			if errMsg != "" || rk != "yesterday" || fromTS != wantYest.Unix() || toTS != wantToday.Unix() {
				t.Fatalf("parsePersonalRange(yesterday) mismatch: rk=%q from=%d(want %d) to=%d(want %d) err=%q",
					rk, fromTS, wantYest.Unix(), toTS, wantToday.Unix(), errMsg)
			}

			// 验证 rebuildPublicSummarySlot 精确按 yesterdayStart..dayStart 聚合，且 run_yesterday.since == yesterdayStart*1000
			store, err := db.NewMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			// 前日边界前 1 秒不计入昨日；昨日起点与昨日终点前 1 秒计入昨日；今日起点计入今日
			for _, rec := range []db.UsageRecord{
				{TS: wantYest.Unix() - 1, ReqID: "dst-prev", Model: "gemini-4-argon", Success: true, StatusCode: 200},
				{TS: wantYest.Unix(), ReqID: "dst-y1", Model: "gemini-4-argon", Success: true, StatusCode: 200},
				{TS: wantToday.Unix() - 1, ReqID: "dst-y2", Model: "gemini-4-argon", Success: true, StatusCode: 200},
				{TS: wantToday.Unix(), ReqID: "dst-t1", Model: "gemini-4-argon", Success: true, StatusCode: 200},
			} {
				if err := store.Insert(rec); err != nil {
					t.Fatal(err)
				}
			}
			cfg := config.DefaultConfig()
			cfg.PublicService.Enabled = config.BoolPtr(true)
			app := NewServer(ServerDeps{Cfg: config.StaticProvider(cfg), Stats: store})
			ps := app.mw.cfg.PublicService()
			ex := config.PublicExpressSettings(app.mw.cfg)
			slot, _ := app.rebuildPublicSummarySlot(
				1, 20, nil, "k", "full-dst", "", false, "",
				wantToday.Unix(), wantYest.Unix(), (now.Unix()/3600)*3600,
				store.StatsRevision(), ps, ex, "", nil, tc.tzName, tz.OffsetLabel(now),
			)
			if slot == nil || app.status.runYesterday.Since != wantYest.Unix()*1000 ||
				app.status.runYesterday.Requests != 2 || app.status.runToday.Requests != 1 {
				t.Fatalf("rebuildPublicSummarySlot DST summary mismatch: yest=%+v today=%+v",
					app.status.runYesterday, app.status.runToday)
			}
		})
	}
}
