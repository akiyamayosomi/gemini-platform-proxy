package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

func clearActiveRequestsForPersonalTest() {
	for _, item := range stats.ActiveRequests() {
		stats.StopReq(item.ReqID)
	}
}

func TestPublicPersonalStatusMethodAndCredentialGuard(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	getResp, err := http.Get(server.URL + "/status/personal")
	if err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed || getResp.Header.Get("Allow") != http.MethodPost {
		t.Fatalf("expected 405 Allow POST, got status=%d allow=%q", getResp.StatusCode, getResp.Header.Get("Allow"))
	}

	for _, badInput := range []string{
		"vxe1.eyJ2IjoxfQ",
		"vx1.eyJ2IjoxfQ",
		"vpriv1.SuperSecretPrivateKeyScalar",
		"AQ." + strings.Repeat("x", 26),
		"AIza" + strings.Repeat("y", 20),
		"sk-secretkey1234567890",
	} {
		body, _ := json.Marshal(map[string]any{"queries": []string{badInput}, "range": "today"})
		resp, err := http.Post(server.URL+"/status/personal", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || strings.Contains(string(raw), badInput) {
			t.Fatalf("expected 400 without echoing secret %q, got status=%d body=%s", badInput, resp.StatusCode, string(raw))
		}
	}
}

func TestPublicPersonalStatusMergeNicknamePrivacyRanksAndActive(t *testing.T) {
	stats.Close()
	clearActiveRequestsForPersonalTest()

	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		active := []string{"username", "model", "state"}
		history := []string{"time", "username", "model", "result", "express_project"}
		c.PublicActiveFields = &active
		c.PublicHistoryFields = &history
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "personal-api.db"))
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	clearActiveRequestsForPersonalTest()
	t.Cleanup(func() {
		clearActiveRequestsForPersonalTest()
		stats.Close()
		_ = database.Close()
	})

	const (
		secretProjectA = "secret-proj-alpha-991"
		secretProjectB = "proj-beta-992"
		otherProject   = "rival-proj-100"
	)
	if err := store.SetProjectNickname(context.Background(), secretProjectA, "小千玩家"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNickname(context.Background(), "dup-proj-1", "重名选手"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNickname(context.Background(), "dup-proj-2", "重名选手"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	usdA, usdB, usdRival := 2.0, 3.0, 4.0
	for _, rec := range []db.UsageRecord{
		{
			TS: now - 10, ReqID: "p1", UseID: secretProjectA, Model: "gemini-4-argon",
			Success: true, StatusCode: 200,
			UpstreamTTFBMs: 200, TotalMs: 1000, PromptTokens: 10, CandidatesTokens: 20, TotalTokens: 30,
			ToolTransportAudit: `{"successful_express_project":"` + secretProjectA + `","rate_limits":1}`,
			UsageAccounting:    db.UsageAccounting{Channel: "express", CostUSD: &usdA},
		},
		{
			TS: now - 20, ReqID: "p2", UseID: secretProjectB, Model: "custom-private-model",
			Success: true, StatusCode: 200,
			UpstreamTTFBMs: 600, TotalMs: 2000, PromptTokens: 30, CandidatesTokens: 40, TotalTokens: 70,
			UsageAccounting: db.UsageAccounting{Channel: "express", CostUSD: &usdB},
		},
		{
			TS: now - 10*86400, ReqID: "p-old", UseID: secretProjectA, Model: "gemini-4-argon",
			Success: true, StatusCode: 200, TotalMs: 900,
			UsageAccounting: db.UsageAccounting{Channel: "express"},
		},
		{
			TS: now - 5, ReqID: "rival-1", UseID: otherProject, Model: "gemini-4-argon",
			Success: true, StatusCode: 200,
			UpstreamTTFBMs: 100, TotalMs: 5000,
			UsageAccounting: db.UsageAccounting{Channel: "express", CostUSD: &usdRival},
		},
	} {
		if err := store.Insert(rec); err != nil {
			t.Fatal(err)
		}
	}

	// Register one live active request for secretProjectA
	stats.StartReq("live-p-req", "gemini-4-argon", secretProjectA, "key-alpha", true)
	stats.UpdateReq("live-p-req", func(a *stats.ActiveRequest) {
		a.OutputStarted = true
		a.TTFBMs = 120
	})

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	postPersonal := func(payload any) (int, string) {
		b, _ := json.Marshal(payload)
		resp, err := http.Post(server.URL+"/status/personal", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 1. Query by bound nickname only: must never leak raw secretProjectA anywhere in body
	code, nickRaw := postPersonal(map[string]any{"queries": []string{"小千玩家"}, "range": "today", "page": 1, "limit": 10})
	if code != 200 {
		t.Fatalf("nickname lookup failed: status=%d body=%s", code, nickRaw)
	}
	if strings.Contains(nickRaw, secretProjectA) {
		t.Fatalf("nickname lookup leaked raw project_id %q: %s", secretProjectA, nickRaw)
	}
	var nickResp struct {
		Found       bool     `json:"found"`
		MergedCount int      `json:"merged_count"`
		ActiveCount int      `json:"active_count"`
		Display     []string `json:"display_names"`
		Identities  []struct {
			Label     string `json:"label"`
			Nickname  string `json:"nickname"`
			MatchedBy string `json:"matched_by"`
		} `json:"identities"`
		Summary struct {
			Requests int64 `json:"requests"`
		} `json:"summary"`
		Active  []map[string]any `json:"active"`
		History []map[string]any `json:"history"`
	}
	if err := json.Unmarshal([]byte(nickRaw), &nickResp); err != nil {
		t.Fatal(err)
	}
	if !nickResp.Found || nickResp.MergedCount != 1 || nickResp.Summary.Requests != 1 || nickResp.ActiveCount != 1 || len(nickResp.History) != 1 {
		t.Fatalf("unexpected nickname response: %+v", nickResp)
	}
	if len(nickResp.Identities) != 1 || nickResp.Identities[0].Label != "小千玩家" || nickResp.Identities[0].Nickname != "" || nickResp.Identities[0].MatchedBy != "nickname" {
		t.Fatalf("expected nickname-only identity without raw project id leak, got %+v", nickResp.Identities)
	}
	if nickResp.History[0]["username"] != "小千玩家" || nickResp.Active[0]["username"] != "小千玩家" {
		t.Fatalf("expected nickname username display, got active=%v history=%v", nickResp.Active, nickResp.History)
	}

	// 2. Duplicate nickname must warn and NOT merge stranger data
	code, dupRaw := postPersonal(map[string]any{"queries": []string{"重名选手"}, "range": "today"})
	if code != 200 {
		t.Fatalf("dup nickname status=%d body=%s", code, dupRaw)
	}
	var dupResp struct {
		Found    bool     `json:"found"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(dupRaw), &dupResp); err != nil {
		t.Fatal(err)
	}
	if dupResp.Found || len(dupResp.Warnings) == 0 || !strings.Contains(dupResp.Warnings[0], "重名") {
		t.Fatalf("expected duplicate nickname warning and found=false, got: %+v", dupResp)
	}

	// 3. Merged query across secretProjectA + secretProjectB: check combined summary, models, today_ranks & all-time window
	code, mergedRaw := postPersonal(map[string]any{"queries": []string{secretProjectA, secretProjectB}, "range": "today", "page": 1, "limit": 10})
	if code != 200 {
		t.Fatalf("merged lookup failed: status=%d body=%s", code, mergedRaw)
	}
	if !strings.Contains(mergedRaw, "custom-private-model") {
		t.Fatalf("custom model name was not preserved: %s", mergedRaw)
	}
	var merged struct {
		Found        bool  `json:"found"`
		MergedCount  int   `json:"merged_count"`
		HistoryTotal int64 `json:"history_total"`
		Identities   []struct {
			Label     string `json:"label"`
			Nickname  string `json:"nickname"`
			MatchedBy string `json:"matched_by"`
		} `json:"identities"`
		Summary struct {
			Requests int64 `json:"requests"`
			Success  int64 `json:"success"`
			Models   []struct {
				Model    string `json:"model"`
				Requests int64  `json:"requests"`
			} `json:"models"`
		} `json:"summary"`
		TodayRanks struct {
			Winners  struct{ Rank, Total int } `json:"winners"`
			Spending struct{ Rank, Total int } `json:"spending"`
			Fastest  struct{ Rank, Total int } `json:"fastest"`
		} `json:"today_ranks"`
	}
	if err := json.Unmarshal([]byte(mergedRaw), &merged); err != nil {
		t.Fatal(err)
	}
	// Combined A+B today: 2 successes (beats rival's 1), $5 spending (beats rival's $4), 200ms min first (rank 2 behind rival's 100ms)
	if !merged.Found || merged.MergedCount != 2 || merged.Summary.Requests != 2 || merged.HistoryTotal != 2 {
		t.Fatalf("unexpected merged counts: %+v", merged)
	}
	if len(merged.Identities) != 2 ||
		merged.Identities[0].Label != secretProjectA || merged.Identities[0].Nickname != "小千玩家" || merged.Identities[0].MatchedBy != "project_id" ||
		merged.Identities[1].Label != secretProjectB || merged.Identities[1].Nickname != "" || merged.Identities[1].MatchedBy != "project_id" {
		t.Fatalf("expected dual-line project_id + nickname for A and project_id-only for B, got %+v", merged.Identities)
	}
	if merged.TodayRanks.Winners.Rank != 1 || merged.TodayRanks.Winners.Total != 2 {
		t.Fatalf("expected winners rank 1/2, got %+v", merged.TodayRanks.Winners)
	}
	if merged.TodayRanks.Spending.Rank != 1 || merged.TodayRanks.Spending.Total != 2 {
		t.Fatalf("expected spending rank 1/2, got %+v", merged.TodayRanks.Spending)
	}
	if merged.TodayRanks.Fastest.Rank != 2 || merged.TodayRanks.Fastest.Total != 2 {
		t.Fatalf("expected fastest rank 2/2, got %+v", merged.TodayRanks.Fastest)
	}

	// Range=all includes the 10-day-old record
	code, allRaw := postPersonal(map[string]any{"queries": []string{secretProjectA, secretProjectB}, "range": "all"})
	if code != 200 {
		t.Fatal(code, allRaw)
	}
	var allResp struct {
		Summary struct {
			Requests int64 `json:"requests"`
		} `json:"summary"`
		HistoryTotal int64 `json:"history_total"`
	}
	if err := json.Unmarshal([]byte(allRaw), &allResp); err != nil {
		t.Fatal(err)
	}
	if allResp.Summary.Requests != 3 || allResp.HistoryTotal != 3 {
		t.Fatalf("expected all-time requests=3 history_total=3, got %+v", allResp)
	}
}

func TestPublicPersonalYesterdayRangeAndWindowIsolation(t *testing.T) {
	// 1. 校验 parsePersonalRange 在配置时区 08:00 切日前后的精确区间与错误提示
	loc := tz.Location()
	beforeCut := time.Date(2026, 11, 15, 7, 59, 59, 0, loc)
	wantCutBefore := time.Date(2026, 11, 14, 8, 0, 0, 0, loc).Unix()
	if rk, fromTS, toTS, errMsg := parsePersonalRange(" yesterday ", beforeCut); errMsg != "" || rk != "yesterday" || fromTS != wantCutBefore-86400 || toTS != wantCutBefore {
		t.Fatalf("before 08:00 yesterday mismatch: rk=%q from=%d to=%d err=%q", rk, fromTS, toTS, errMsg)
	}
	afterCut := time.Date(2026, 11, 15, 8, 0, 0, 0, loc)
	wantCutAfter := afterCut.Unix()
	if rk, fromTS, toTS, errMsg := parsePersonalRange("YESTERDAY", afterCut); errMsg != "" || rk != "yesterday" || fromTS != wantCutAfter-86400 || toTS != wantCutAfter {
		t.Fatalf("at 08:00 yesterday mismatch: rk=%q from=%d to=%d err=%q", rk, fromTS, toTS, errMsg)
	}
	if rk, fromTS, toTS, errMsg := parsePersonalRange("", afterCut); errMsg != "" || rk != "today" || fromTS != wantCutAfter || toTS != 0 {
		t.Fatalf("default today mismatch: rk=%q from=%d to=%d err=%q", rk, fromTS, toTS, errMsg)
	}
	if _, _, _, errMsg := parsePersonalRange("2d", afterCut); errMsg != "不支持的时间范围，仅支持 today、yesterday、7d、30d 或 all" {
		t.Fatalf("unexpected error message: %q", errMsg)
	}

	// 2. 校验 POST /status/personal range="yesterday" 的汇总、模型分布、分页记录与 until_ms
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		history := []string{"request_id", "time", "model", "result"}
		c.PublicHistoryFields = &history
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	dayStartTime := publicBattleDayStart(time.Now())
	dayStart := dayStartTime.Unix()
	yesterdayStart := dayStartTime.AddDate(0, 0, -1).Unix()
	usdY1, usdY2, usdToday, usdPersonal := 0.4, 0.6, 5.0, 50.0

	for _, rec := range []db.UsageRecord{
		// 前日记录（ts < yesterdayStart）：不得计入
		{
			TS: yesterdayStart - 1, ReqID: "req-before-yesterday", UseID: "proj-y-user", Model: "gemini-legacy",
			Success: true, StatusCode: 200, PromptTokens: 10, CandidatesTokens: 10, TotalTokens: 20,
		},
		// 昨日记录 1（左边界 ts == yesterdayStart）
		{
			TS: yesterdayStart, ReqID: "req-y-1", UseID: "proj-y-user", Model: "gemini-4-argon",
			Success: true, StatusCode: 200, PromptTokens: 100, CandidatesTokens: 150, TotalTokens: 250,
			UpstreamTTFBMs: 250, TotalMs: 1250, UsageAccounting: db.UsageAccounting{CostUSD: &usdY1},
		},
		// 昨日记录 2（右开边界内 ts == dayStart - 1）
		{
			TS: dayStart - 1, ReqID: "req-y-2", UseID: "proj-y-user", Model: "gemini-3.8-flash",
			Success: false, StatusCode: 499, PromptTokens: 20, CandidatesTokens: 0, TotalTokens: 20,
			TotalMs: 800, ToolTransportAudit: `{"rate_limits":2}`, UsageAccounting: db.UsageAccounting{CostUSD: &usdY2},
		},
		// 昨日个人网关记录（is_personal = 1）：不得混入
		{
			TS: dayStart - 120, ReqID: "req-y-personal", UseID: "proj-y-user", Model: "gemini-personal-only",
			Success: true, StatusCode: 200, TotalTokens: 999, PersonalDirect: true,
			UsageAccounting: db.UsageAccounting{CostUSD: &usdPersonal},
		},
		// 今日记录（ts == dayStart）：不得混入昨日查询
		{
			TS: dayStart, ReqID: "req-today-1", UseID: "proj-y-user", Model: "gemini-today-only",
			Success: true, StatusCode: 200, PromptTokens: 80, CandidatesTokens: 120, TotalTokens: 200,
			UpstreamTTFBMs: 180, TotalMs: 900, UsageAccounting: db.UsageAccounting{CostUSD: &usdToday},
		},
	} {
		if err := store.Insert(rec); err != nil {
			t.Fatal(err)
		}
	}

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	post := func(payload map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(payload)
		resp, err := http.Post(server.URL+"/status/personal", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("invalid JSON (status=%d): %s", resp.StatusCode, string(raw))
		}
		return resp.StatusCode, out
	}

	// 第一页（limit=1）：验证 until_ms、汇总、模型分布与第一条最新昨日记录
	code, yPage1 := post(map[string]any{
		"queries": []string{"proj-y-user"},
		"range":   "yesterday",
		"page":    1,
		"limit":   1,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %+v", code, yPage1)
	}
	if yPage1["range"] != "yesterday" || yPage1["since_ms"] != float64(yesterdayStart*1000) || yPage1["until_ms"] != float64(dayStart*1000) {
		t.Fatalf("unexpected yesterday range bounds: range=%v since_ms=%v until_ms=%v", yPage1["range"], yPage1["since_ms"], yPage1["until_ms"])
	}
	summary := yPage1["summary"].(map[string]any)
	if summary["requests"] != float64(2) || summary["success"] != float64(1) || summary["canceled"] != float64(1) ||
		summary["tokens"] != float64(270) || summary["total_429"] != float64(2) || summary["cost_usd"] != float64(1.0) {
		t.Fatalf("unexpected yesterday summary: %+v", summary)
	}
	models := summary["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("expected 2 yesterday models, got %+v", models)
	}
	for _, item := range models {
		m := item.(map[string]any)["model"].(string)
		if m != "gemini-4-argon" && m != "gemini-3.8-flash" {
			t.Fatalf("leaked non-yesterday or personal model %q in models: %+v", m, models)
		}
	}
	hist1 := yPage1["history"].([]any)
	if yPage1["history_total"] != float64(2) || len(hist1) != 1 || hist1[0].(map[string]any)["request_id"] != "req-y-2" {
		t.Fatalf("unexpected yesterday page 1 history: total=%v rows=%+v", yPage1["history_total"], hist1)
	}

	// 第二页（page=2, limit=1）：返回昨日较早的 req-y-1
	code, yPage2 := post(map[string]any{
		"queries": []string{"proj-y-user"},
		"range":   "yesterday",
		"page":    2,
		"limit":   1,
	})
	hist2 := yPage2["history"].([]any)
	if code != http.StatusOK || len(hist2) != 1 || hist2[0].(map[string]any)["request_id"] != "req-y-1" {
		t.Fatalf("unexpected yesterday page 2 history: code=%d rows=%+v", code, hist2)
	}

	// 对比 range="today"：不应包含 until_ms，且只返回今日记录 req-today-1
	code, todayResp := post(map[string]any{
		"queries": []string{"proj-y-user"},
		"range":   "today",
	})
	if code != http.StatusOK {
		t.Fatalf("today status=%d: %+v", code, todayResp)
	}
	if _, hasUntil := todayResp["until_ms"]; hasUntil {
		t.Fatalf("today response should omit until_ms, got %+v", todayResp)
	}
	todayHist := todayResp["history"].([]any)
	if todayResp["history_total"] != float64(1) || len(todayHist) != 1 || todayHist[0].(map[string]any)["request_id"] != "req-today-1" {
		t.Fatalf("unexpected today history: %+v", todayResp)
	}

	// 非法 range 校验
	badCode, badResp := post(map[string]any{
		"queries": []string{"proj-y-user"},
		"range":   "invalid-range",
	})
	if badCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid range, got %d: %+v", badCode, badResp)
	}
}
