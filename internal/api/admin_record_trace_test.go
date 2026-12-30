package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

type traceTestConfigProvider struct {
	config.ConfigProvider
	configDir string
}

func (p traceTestConfigProvider) ConfigDir() string {
	return p.configDir
}

type traceTestFixture struct {
	adm       *AdminHandler
	usage     *db.UsageStore
	httpLogs  *db.HTTPLogStore
	logDir    string
	configDir string
}

func newRecordTraceFixture(t *testing.T) *traceTestFixture {
	t.Helper()
	tmpRoot := t.TempDir()
	configDir := filepath.Join(tmpRoot, "config")
	logDir := filepath.Join(tmpRoot, "logs")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("MkdirAll config: %v", err)
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("MkdirAll logs: %v", err)
	}

	dbPath := filepath.Join(tmpRoot, "trace-test.db")
	rawDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })

	usageStore := db.NewUsageStore(rawDB)
	httpLogStore := db.NewHTTPLogStore(rawDB)
	cfgProvider := traceTestConfigProvider{
		ConfigProvider: config.StaticProvider(config.DefaultConfig()),
		configDir:      configDir,
	}

	adm := &AdminHandler{handler: handler{
		cfg: cfgProvider,
		deps: ServerDeps{
			Cfg:     cfgProvider,
			Stats:   usageStore,
			HTTPLog: httpLogStore,
		},
	}}

	return &traceTestFixture{
		adm:       adm,
		usage:     usageStore,
		httpLogs:  httpLogStore,
		logDir:    logDir,
		configDir: configDir,
	}
}

func (fx *traceTestFixture) writeLogFile(t *testing.T, name, content string, modTime time.Time) {
	t.Helper()
	fullPath := filepath.Join(fx.logDir, name)
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile %s: %v", name, err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(fullPath, modTime, modTime); err != nil {
			t.Fatalf("Chtimes %s: %v", name, err)
		}
	}
}

func (fx *traceTestFixture) requestTrace(t *testing.T, rawQuery string) (int, recordTraceResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	target := "/api/admin/records/trace"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	fx.adm.adminTraceRecord(w, r)
	var body recordTraceResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal trace response: %v, raw=%s", err, w.Body.String())
		}
	}
	return w.Code, body, w.Body.String()
}

func TestAdminRecordTrace_ByRecordIDHashAndReqID(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()

	// 选择历史日期，验证日志按记录日期 ±1 天精准锁定（跳过无关日期文件）。
	recTime := time.Now().AddDate(0, 0, -2).Truncate(time.Second)
	recTS := recTime.Unix()
	const (
		recordID  int64 = 12345
		reqID           = "0123456789abcdef12345678"
		discordID       = "880011223344556677"
		projectID       = "proj-suzu-01"
	)

	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: discordID,
		Username:      "suzu_user",
		GlobalName:    "小铃用户",
		GuildNick:     "社区昵称-小铃",
		VerifiedAt:    recTS - 3600,
		ExpiresAt:     time.Now().Unix() + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	if err := fx.usage.SetDiscordUserNote(ctx, discordID, "重点观察测试账号"); err != nil {
		t.Fatalf("SetDiscordUserNote: %v", err)
	}
	if err := fx.usage.SetProjectNicknameWithDiscord(ctx, projectID, "小铃的项目", discordID); err != nil {
		t.Fatalf("SetProjectNicknameWithDiscord: %v", err)
	}

	costUSD := 0.025
	costCNY := 0.18
	rate := 7.2
	if err := fx.usage.Insert(db.UsageRecord{
		ID:                    recordID,
		TS:                    recTS,
		ReqID:                 reqID,
		Model:                 "gemini-2.5-pro",
		RequestedModel:        "抗截断-gemini-2.5-pro",
		Family:                "text",
		APIKeyName:            "key-main",
		UseID:                 projectID,
		DiscordUserID:         discordID,
		ClientIP:              "203.0.113.66",
		NodeName:              "JP-Tokyo-01",
		NodeURI:               "vless://jp-tokyo-01",
		Streaming:             true,
		ResponseMode:          "增量",
		AntiTruncate:          true,
		AntiTruncateTransport: "tool-transport",
		ToolTransportAudit:    `{"api_protocol":"Gemini","outbound_mode":"代理池","rate_limits":1,"search_grounding":true}`,
		Integrity:             "complete",
		Success:               true,
		StatusCode:            200,
		PromptTokens:          1200,
		CandidatesTokens:      600,
		TotalTokens:           1800,
		TotalMs:               3400,
		TTFBMs:                750,
		UpstreamTTFBMs:        550,
		AttemptTTFBMs:         500,
		OutputMs:              2650,
		FinishReason:          "STOP",
		RateLimits:            1,
		UsageAccounting: db.UsageAccounting{
			Channel:       "express",
			UsageSource:   "upstream",
			CachedTokens:  100,
			ThoughtTokens: 80,
			UsageMetadata: `{"promptTokenCount":1200}`,
			CostUSD:       &costUSD,
			CostDetails:   `{"input_usd":0.01}`,
			CostCNY:       &costCNY,
			ExchangeRate:  &rate,
		},
	}); err != nil {
		t.Fatalf("Insert usage: %v", err)
	}

	if err := fx.usage.InsertRaceBatch([]db.RaceRecord{
		{TS: recTS - 1, ReqID: reqID, NodeName: "US-01", NodeURI: "vless://us-01", Outcome: "ratelimit", ElapsedMs: 110},
		{TS: recTS, ReqID: reqID, NodeName: "JP-Tokyo-01", NodeURI: "vless://jp-tokyo-01", Outcome: "win", ElapsedMs: 490},
	}); err != nil {
		t.Fatalf("InsertRaceBatch: %v", err)
	}

	if err := fx.httpLogs.InsertBatch([]db.HTTPLogRecord{
		{
			TS: recTS - 1, RequestID: reqID, Scope: "express",
			NodeName: "US-01", NodeURI: "vless://us-01", StatusCode: 429, Success: false,
			Error: "quota limited", RequestHeaders: "x-test: 1", ResponseBody: `{"error":"429"}`, ElapsedMs: 110,
		},
		{
			TS: time.Now().Unix() - 10, RequestID: reqID, Scope: db.FailureDiagnosticScope,
			StatusCode: 500, Success: false, ResponseBody: `{"outcome":{"record_id":12345}}`, ElapsedMs: 300,
		},
	}); err != nil {
		t.Fatalf("InsertBatch http_log: %v", err)
	}

	day0File := fmt.Sprintf("gpp-%s.log", recTime.Format("2006-01-02"))
	dayPrevFile := fmt.Sprintf("gpp-%s.log", recTime.AddDate(0, 0, -1).Format("2006-01-02"))
	unrelatedFile := fmt.Sprintf("gpp-%s.log", recTime.AddDate(0, 0, -10).Format("2006-01-02"))

	fx.writeLogFile(t, day0File,
		"2026/01/01 10:00:00 [Server] 无关日志\n"+
			"2026/01/01 10:00:01 [Server] POST /v1beta/models - 200 (3.400s) 请求ID="+reqID+"\n",
		recTime)
	fx.writeLogFile(t, dayPrevFile,
		"2026/01/01 23:59:59 [Express] 跨天边界尝试 req="+reqID+"\n",
		recTime.AddDate(0, 0, -1))
	fx.writeLogFile(t, unrelatedFile,
		"不应被扫描的遥远日期日志 "+reqID+"\n",
		recTime.AddDate(0, 0, -10))

	// 分别验证纯数字 ?q=12345、带井号 ?q=%2312345、显式 ?record_id=%2312345、?q=<req_id> 与显式 ?req_id=<req_id>。
	queries := []struct {
		rawQuery string
		wantMode string
	}{
		{rawQuery: "q=12345", wantMode: traceModeRecordID},
		{rawQuery: "q=%2312345", wantMode: traceModeRecordID},
		{rawQuery: "record_id=%2312345", wantMode: traceModeRecordID},
		{rawQuery: "q=" + reqID, wantMode: traceModeReqID},
		{rawQuery: "req_id=" + reqID, wantMode: traceModeReqID},
	}

	for _, tc := range queries {
		code, resp, raw := fx.requestTrace(t, tc.rawQuery)
		if code != http.StatusOK {
			t.Fatalf("%s status=%d raw=%s", tc.rawQuery, code, raw)
		}
		if !resp.OK || !resp.Found || resp.InFlight || resp.Kind != traceKindSingle {
			t.Fatalf("%s unexpected header flags: ok=%v found=%v in_flight=%v kind=%q", tc.rawQuery, resp.OK, resp.Found, resp.InFlight, resp.Kind)
		}
		if resp.Query.Mode != tc.wantMode || resp.Query.RecordID != recordID || resp.Query.ReqID != reqID {
			t.Fatalf("%s query mismatch: %+v", tc.rawQuery, resp.Query)
		}
		if resp.Record == nil || resp.Record.ID != recordID || resp.Record.DiscordUserID != discordID ||
			resp.Record.ClientIP != "203.0.113.66" || resp.Record.StartedAt != recTS-3 {
			t.Fatalf("%s record mismatch: %+v", tc.rawQuery, resp.Record)
		}
		if resp.Record.AuditFields["outbound_mode"] != "代理池" || resp.Record.AuditFields["search_grounding"] != true {
			t.Fatalf("%s audit_fields mismatch: %+v", tc.rawQuery, resp.Record.AuditFields)
		}
		if resp.Identity.DiscordUserID != discordID || resp.Identity.DiscordUser == nil ||
			resp.Identity.DiscordUser.Username != "suzu_user" ||
			resp.Identity.DiscordUser.GuildNick != "社区昵称-小铃" ||
			resp.Identity.DiscordUser.Note != "重点观察测试账号" ||
			resp.Identity.ProjectID != projectID ||
			resp.Identity.ProjectNickname != "小铃的项目" ||
			resp.Identity.ClientIP != "203.0.113.66" ||
			resp.Identity.IPBlocked {
			t.Fatalf("%s identity mismatch: %+v", tc.rawQuery, resp.Identity)
		}
		if len(resp.HTTPLogs) != 2 || resp.HTTPLogs[0].IsDiagnostic || !resp.HTTPLogs[1].IsDiagnostic {
			t.Fatalf("%s http_logs mismatch: %+v", tc.rawQuery, resp.HTTPLogs)
		}
		if len(resp.RaceLogs) != 2 || resp.RaceLogs[0].Outcome != "ratelimit" || resp.RaceLogs[1].Outcome != "win" {
			t.Fatalf("%s race_logs mismatch: %+v", tc.rawQuery, resp.RaceLogs)
		}
		if len(resp.RuntimeLogs.Matched) != 2 || resp.RuntimeLogs.Truncated {
			t.Fatalf("%s runtime_logs mismatch: %+v", tc.rawQuery, resp.RuntimeLogs)
		}
		for _, scanned := range resp.RuntimeLogs.ScannedFiles {
			if scanned == unrelatedFile {
				t.Fatalf("%s 不应扫描无关日期文件 %s", tc.rawQuery, unrelatedFile)
			}
		}
	}
}

func TestAdminRecordTrace_InFlightSnapshot(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()

	// 重新绑定全局 stats 到本测试的临时仓储，结束后恢复。
	stats.Close()
	if err := stats.Init(fx.usage); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	const (
		reqID     = "inflight-req-9988776655"
		discordID = "776655443322110099"
		projectID = "proj-inflight"
	)
	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: discordID,
		Username:      "live_user",
		GlobalName:    "在途测试用户",
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	if err := fx.usage.SetProjectNickname(ctx, projectID, "在途项目昵称"); err != nil {
		t.Fatalf("SetProjectNickname: %v", err)
	}

	stats.StartReq(reqID, "gemini-2.5-flash", projectID, "key-live", true)
	t.Cleanup(func() { stats.StopReq(reqID) })
	stats.SetReqDiscordUser(reqID, discordID)
	stats.SetReqClientIP(reqID, "198.51.100.77")

	if _, err := fx.usage.UpsertIPBlacklist(ctx, "198.51.100.0/24", "追踪测试拉黑", 0, time.Now().Unix()); err != nil {
		t.Fatalf("UpsertIPBlacklist: %v", err)
	}

	snap, ok := stats.RequestSnapshot(reqID)
	if !ok || snap.RecordID <= 0 {
		t.Fatalf("RequestSnapshot failed: ok=%v snap=%+v", ok, snap)
	}

	fx.writeLogFile(t, "logs_latest.log", "2026/12/26 18:10:00 [Express] 在途请求开始 请求ID="+reqID+"\n", time.Now())

	// 用预分配的 #record_id 查询在途请求（尚未落库）。
	code, resp, raw := fx.requestTrace(t, fmt.Sprintf("q=%%23%d", snap.RecordID))
	if code != http.StatusOK {
		t.Fatalf("status=%d raw=%s", code, raw)
	}
	if !resp.OK || !resp.Found || !resp.InFlight || resp.Kind != traceKindSingle {
		t.Fatalf("expected in-flight hit: ok=%v found=%v in_flight=%v kind=%q", resp.OK, resp.Found, resp.InFlight, resp.Kind)
	}
	if resp.Record != nil {
		t.Fatalf("尚未落库时 record 应为 nil, got %+v", resp.Record)
	}
	if resp.Active == nil || resp.Active.ReqID != reqID || resp.Active.RecordID != snap.RecordID || resp.Active.ClientIP != "198.51.100.77" {
		t.Fatalf("active snapshot mismatch: %+v", resp.Active)
	}
	if resp.Query.ReqID != reqID || resp.Query.RecordID != snap.RecordID {
		t.Fatalf("query resolved fields mismatch: %+v", resp.Query)
	}
	if resp.Identity.DiscordUser == nil || resp.Identity.DiscordUser.Username != "live_user" || resp.Identity.ProjectNickname != "在途项目昵称" ||
		resp.Identity.ClientIP != "198.51.100.77" || !resp.Identity.IPBlocked {
		t.Fatalf("in-flight identity mismatch: %+v", resp.Identity)
	}
	if len(resp.RuntimeLogs.Matched) != 1 || resp.RuntimeLogs.Matched[0].File != "logs_latest.log" {
		t.Fatalf("in-flight runtime logs mismatch: %+v", resp.RuntimeLogs)
	}
}

func TestAdminRecordTrace_NotFoundAndBadRequest(t *testing.T) {
	fx := newRecordTraceFixture(t)

	// 无效/缺失参数返回 400（昵称允许空格，但 req_id/project_id 禁止空格，全部模式禁止控制字符）。
	badQueries := []string{
		"",
		"q=",
		"q=0",
		"q=-12",
		"q=%230",
		"q=%23abc",
		"record_id=abc",
		"record_id=-1",
		"req_id=" + strings.Repeat("a", 129),
		"req_id=has%20space",
		"q=has%20space&mode=req_id",
		"q=has%20space&mode=project_id",
		"q=has%0Anewline",
		"q=abc&mode=invalid_mode",
		"q=abc&limit=0",
		"q=abc&offset=-1",
	}
	for _, q := range badQueries {
		code, _, raw := fx.requestTrace(t, q)
		if code != http.StatusBadRequest {
			t.Fatalf("query %q status=%d, want 400 (body=%s)", q, code, raw)
		}
	}

	// 数据库和在途均不存在，但按 req_id 仍能扫描最近 3 个运行日志文件并捞取结果。
	now := time.Now()
	fx.writeLogFile(t, "logs_latest.log", "line-latest\n", now)
	fx.writeLogFile(t, "gpp-2026-12-26.log", "hit orphan-req-777 in recent file\n", now.Add(-time.Hour))
	fx.writeLogFile(t, "gpp-2026-12-25.log", "older-2\n", now.Add(-24*time.Hour))
	fx.writeLogFile(t, "gpp-2026-12-20.log", "too-old orphan-req-777\n", now.Add(-120*time.Hour))

	code, resp, raw := fx.requestTrace(t, "q=orphan-req-777")
	if code != http.StatusOK {
		t.Fatalf("orphan req status=%d raw=%s", code, raw)
	}
	if !resp.OK || !resp.Found || len(resp.RuntimeLogs.Matched) != 1 || len(resp.RuntimeLogs.ScannedFiles) != 3 {
		t.Fatalf("orphan req unexpected result: found=%v logs=%+v", resp.Found, resp.RuntimeLogs)
	}

	// 彻底查不到任何信息：返回 200 + ok:true + found:false + 友好提示。
	code2, resp2, raw2 := fx.requestTrace(t, "q=completely-nonexistent-req-id")
	if code2 != http.StatusOK {
		t.Fatalf("not found status=%d raw=%s", code2, raw2)
	}
	if !resp2.OK || resp2.Found || resp2.Message == "" || resp2.Record != nil || resp2.Active != nil {
		t.Fatalf("not found payload mismatch: %+v", resp2)
	}
	if resp2.HTTPLogs == nil || resp2.RaceLogs == nil || resp2.RuntimeLogs.Matched == nil {
		t.Fatalf("数组字段不应为 nil: %+v", resp2)
	}
}

func TestAdminRecordTrace_RuntimeLogRecordIDBoundaryAndTruncation(t *testing.T) {
	fx := newRecordTraceFixture(t)
	now := time.Now()

	// 验证仅凭 record_id 匹配时的边界保护（#42 不应误匹配 #420 或 2026/04/20）。
	fx.writeLogFile(t, "logs_latest.log", strings.Join([]string{
		"2026/04/20 12:42:00 [Server] 误报数字 42 和 #420 和 foo#42",
		"2026/04/20 12:42:01 [Server] 真实命中 record_id=42 完成",
		"2026/04/20 12:42:02 [Server] 真实命中 记录#42 已结束",
		`2026/04/20 12:42:03 [Diag] {"record_id":42,"status":502}`,
	}, "\n")+"\n", now)

	res := scanRuntimeLogsInDir(context.Background(), fx.logDir, "", 42, 0, false, defaultRuntimeLogScanOptions())
	if len(res.Matched) != 3 || res.Truncated {
		t.Fatalf("record_id boundary match failed: %+v", res)
	}

	// 验证命中条数上限截断保护。
	var manyLines strings.Builder
	for i := 0; i < 15; i++ {
		manyLines.WriteString(fmt.Sprintf("line-%d req=burst-req-1\n", i))
	}
	fx.writeLogFile(t, "logs_latest.log", manyLines.String(), now)

	matchLimited := scanRuntimeLogsInDir(context.Background(), fx.logDir, "burst-req-1", 0, 0, false, runtimeLogScanOptions{
		maxLineBytes:     4096,
		maxScanBytes:     1 << 20,
		maxMatches:       5,
		maxLineTextBytes: 512,
		now:              now,
	})
	if len(matchLimited.Matched) != 5 || !matchLimited.Truncated || matchLimited.Note == "" {
		t.Fatalf("match limit truncation failed: %+v", matchLimited)
	}

	// 验证总扫描字节上限截断保护（绝不读取整文件）。
	bigLine := strings.Repeat("x", 200) + " req=byte-cap-req\n"
	fx.writeLogFile(t, "logs_latest.log", strings.Repeat(bigLine, 30), now)
	byteLimited := scanRuntimeLogsInDir(context.Background(), fx.logDir, "byte-cap-req", 0, 0, false, runtimeLogScanOptions{
		maxLineBytes:     4096,
		maxScanBytes:     512,
		maxMatches:       100,
		maxLineTextBytes: 512,
		now:              now,
	})
	if !byteLimited.Truncated || len(byteLimited.Matched) >= 30 || byteLimited.Note == "" {
		t.Fatalf("byte limit truncation failed: matched=%d truncated=%v note=%q", len(byteLimited.Matched), byteLimited.Truncated, byteLimited.Note)
	}

	// 验证超长单行容错（遇到超过 maxLineBytes 的行优雅降级，不报错崩溃）。
	fx.writeLogFile(t, "logs_latest.log",
		"before req=long-line-req\n"+strings.Repeat("A", 2048)+"\n",
		now)
	longLineRes := scanRuntimeLogsInDir(context.Background(), fx.logDir, "long-line-req", 0, 0, false, runtimeLogScanOptions{
		maxLineBytes:     512,
		maxScanBytes:     1 << 20,
		maxMatches:       10,
		maxLineTextBytes: 512,
		now:              now,
	})
	if len(longLineRes.Matched) != 1 || !longLineRes.Truncated || longLineRes.Note == "" {
		t.Fatalf("long line tolerance failed: %+v", longLineRes)
	}
}

func TestAdminRecordTrace_RouteRegistered(t *testing.T) {
	route, ok := adminRoutes["/records/trace"]
	if !ok {
		t.Fatal("adminRoutes 缺少 /records/trace 路由注册")
	}
	if route.methods[http.MethodGet] == nil {
		t.Fatal("/records/trace 未绑定 GET 处理函数")
	}
	if route.methods[http.MethodPost] != nil {
		t.Fatal("/records/trace 不应允许 POST 方法")
	}
}

func TestSelectRuntimeLogFilesConfiguredTimezoneAndDailyPriority(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	fx := newRecordTraceFixture(t)
	// 2026-12-26 02:00:00 UTC -> Asia/Shanghai 为 2026-12-26 10:00:00，America/New_York 为 2026-12-25 21:00:00
	refUTC := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)
	fx.writeLogFile(t, "gpp-2026-12-24.log", "d24\n", refUTC.Add(-48*time.Hour))
	fx.writeLogFile(t, "gpp-2026-12-25.log", "d25\n", refUTC.Add(-24*time.Hour))
	fx.writeLogFile(t, "gpp-2026-12-26.log", "d26\n", refUTC)
	fx.writeLogFile(t, "gpp-2026-12-27.log", "d27\n", refUTC.Add(24*time.Hour))
	fx.writeLogFile(t, "logs_latest.log", "legacy\n", refUTC.Add(time.Minute))

	if _, _, err := tz.Set("America/New_York"); err != nil {
		t.Fatal(err)
	}
	filesNY, err := selectRuntimeLogFiles(fx.logDir, refUTC.Unix(), false, refUTC)
	if err != nil {
		t.Fatal(err)
	}
	wantNY := []string{"gpp-2026-12-25.log", "gpp-2026-12-24.log", "gpp-2026-12-26.log", "logs_latest.log"}
	if strings.Join(filesNY, ",") != strings.Join(wantNY, ",") {
		t.Fatalf("NY log file order=%v, want %v", filesNY, wantNY)
	}

	if _, _, err := tz.Set("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	filesSH, err := selectRuntimeLogFiles(fx.logDir, refUTC.Unix(), true, refUTC)
	if err != nil {
		t.Fatal(err)
	}
	wantSH := []string{"gpp-2026-12-26.log", "gpp-2026-12-25.log", "gpp-2026-12-27.log", "logs_latest.log"}
	if strings.Join(filesSH, ",") != strings.Join(wantSH, ",") {
		t.Fatalf("Shanghai in-flight log file order=%v, want %v", filesSH, wantSH)
	}
}

func (fx *traceTestFixture) requestIdentityTrace(t *testing.T, rawQuery string) (int, recordTraceIdentityResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	target := "/api/admin/records/trace"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	fx.adm.adminTraceRecord(w, r)
	var body recordTraceIdentityResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal identity trace response: %v, raw=%s", err, w.Body.String())
		}
	}
	return w.Code, body, w.Body.String()
}

func TestAdminRecordTrace_IdentityByProjectAndNickname(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()

	stats.Close()
	if err := stats.Init(fx.usage); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	now := time.Now().Unix()
	const (
		dcUserID   = "991122334455667788"
		projAlpha  = "proj-alice-alpha"
		projBeta   = "proj-alice-beta"
		projBare   = "proj-bare-unlinked"
		blockedIP  = "198.51.100.88"
		normalIP   = "203.0.113.42"
		activeReq  = "aabbccddeeff001122334455"
	)

	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: dcUserID,
		Username:      "alice_dev",
		GlobalName:    "Alice Wonderland",
		GuildNick:     "星海旅人",
		VerifiedAt:    now - 7200,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	if err := fx.usage.SetProjectNicknameWithDiscord(ctx, projAlpha, "星海主号", dcUserID); err != nil {
		t.Fatalf("SetProjectNicknameWithDiscord alpha: %v", err)
	}
	if err := fx.usage.SetProjectNicknameWithDiscord(ctx, projBeta, "星海小号", dcUserID); err != nil {
		t.Fatalf("SetProjectNicknameWithDiscord beta: %v", err)
	}
	if _, err := fx.usage.UpsertIPBlacklist(ctx, blockedIP, "身份追踪拉黑测试", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist: %v", err)
	}

	// 写入 4 条关联记录（1 成功 + 1 上游失败 + 1 取消 499 + 1 本地拦截）与 1 条裸项目记录。
	records := []db.UsageRecord{
		{ID: 5001, TS: now - 40, ReqID: "111111111111111111111111", Model: "gemini-2.5-pro", UseID: projAlpha, DiscordUserID: dcUserID, ClientIP: normalIP, Success: true, StatusCode: 200, RateLimits: 2},
		{ID: 5002, TS: now - 30, ReqID: "222222222222222222222222", Model: "gemini-2.5-pro", UseID: projBeta, DiscordUserID: dcUserID, ClientIP: blockedIP, Success: false, StatusCode: 502, ErrorReason: "upstream 502", RateLimits: 1},
		{ID: 5003, TS: now - 20, ReqID: "333333333333333333333333", Model: "gemini-2.5-flash", UseID: projAlpha, DiscordUserID: dcUserID, ClientIP: normalIP, Success: false, StatusCode: 499, ErrorReason: "client canceled request"},
		{ID: 5004, TS: now - 10, ReqID: "444444444444444444444444", Model: "gemini-2.5-pro", UseID: projAlpha, DiscordUserID: dcUserID, ClientIP: blockedIP, Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "缺少 model 字段"},
		{ID: 5005, TS: now - 5, ReqID: "555555555555555555555555", Model: "gemini-2.5-pro", UseID: projBare, ClientIP: normalIP, Success: true, StatusCode: 200},
	}
	for _, rec := range records {
		if err := fx.usage.Insert(rec); err != nil {
			t.Fatalf("Insert %d: %v", rec.ID, err)
		}
	}

	// 启动一条在途请求，验证合并 active_requests 与昵称/IP 拉黑补齐。
	stats.StartReq(activeReq, "gemini-2.5-pro", projBeta, "public-arena", true)
	t.Cleanup(func() { stats.StopReq(activeReq) })
	stats.SetReqDiscordUser(activeReq, dcUserID)
	stats.SetReqClientIP(activeReq, blockedIP)

	// 1) auto 模式用带空格的 Discord 全局昵称查询 -> 双向展开两个项目与全部 4 条历史 + 1 条在途
	code, resp, raw := fx.requestIdentityTrace(t, "q=Alice%20Wonderland")
	if code != http.StatusOK || !resp.OK || !resp.Found || resp.Kind != traceKindIdentity {
		t.Fatalf("nickname auto query failed: code=%d raw=%s", code, raw)
	}
	if len(resp.IdentitySummary.MatchedDiscordUsers) != 1 || resp.IdentitySummary.MatchedDiscordUsers[0].DiscordUserID != dcUserID ||
		resp.IdentitySummary.MatchedDiscordUsers[0].DisplayName != "星海旅人" {
		t.Fatalf("matched_discord_users mismatch: %+v", resp.IdentitySummary.MatchedDiscordUsers)
	}
	if len(resp.IdentitySummary.MatchedProjects) != 2 {
		t.Fatalf("expected 2 expanded projects, got %+v", resp.IdentitySummary.MatchedProjects)
	}
	st := resp.IdentitySummary.Stats
	if st.Total != 4 || st.Success != 1 || st.Errors != 2 || st.Canceled != 1 || st.Intercepted != 1 || st.Total429 != 3 {
		t.Fatalf("identity stats mismatch: %+v", st)
	}
	if len(resp.ActiveRequests) != 1 || resp.ActiveRequests[0].ReqID != activeReq ||
		resp.ActiveRequests[0].ProjectNickname != "星海小号" ||
		resp.ActiveRequests[0].DiscordDisplayName != "星海旅人" ||
		!resp.ActiveRequests[0].IPBlocked {
		t.Fatalf("active_requests mismatch: %+v", resp.ActiveRequests)
	}
	if resp.Total != 4 || len(resp.Records) != 4 {
		t.Fatalf("records total=%d len=%d, want 4", resp.Total, len(resp.Records))
	}
	// 最新一条是 #5004（LocalIntercept=true, blockedIP）
	if resp.Records[0].ID != 5004 || !resp.Records[0].LocalIntercept || !resp.Records[0].IPBlocked ||
		resp.Records[0].ProjectNickname != "星海主号" || resp.Records[0].DiscordDisplayName != "星海旅人" {
		t.Fatalf("first record enrichment mismatch: %+v", resp.Records[0])
	}
	// 验证 recent_ips 携带 IP 拉黑状态
	foundBlocked, foundNormal := false, false
	for _, ipItem := range resp.IdentitySummary.RecentIPs {
		if ipItem.IP == blockedIP && ipItem.Blocked {
			foundBlocked = true
		}
		if ipItem.IP == normalIP && !ipItem.Blocked {
			foundNormal = true
		}
	}
	if !foundBlocked || !foundNormal {
		t.Fatalf("recent_ips mismatch: %+v", resp.IdentitySummary.RecentIPs)
	}

	// 2) 通过单个项目 ID 查询 -> 双向展开关联 Discord 用户及另一项目，且支持 only_failed=1 与 limit/offset 分页
	code2, resp2, raw2 := fx.requestIdentityTrace(t, "q="+projAlpha+"&mode=project_id&only_failed=1&limit=2&offset=1")
	if code2 != http.StatusOK || !resp2.Found || resp2.Kind != traceKindIdentity {
		t.Fatalf("project_id query failed: code=%d raw=%s", code2, raw2)
	}
	if resp2.Total != 3 || len(resp2.Records) != 2 || resp2.Limit != 2 || resp2.Offset != 1 {
		t.Fatalf("only_failed pagination mismatch: total=%d len=%d limit=%d offset=%d", resp2.Total, len(resp2.Records), resp2.Limit, resp2.Offset)
	}
	if resp2.Records[0].ID != 5003 || resp2.Records[1].ID != 5002 {
		t.Fatalf("unexpected paginated failed records: %d, %d", resp2.Records[0].ID, resp2.Records[1].ID)
	}

	// 3) auto 模式下 18 位及 20 位超大（超 math.MaxInt64）纯数字 Discord Snowflake ID 均自动兜底匹配 Discord 用户
	code3, resp3, raw3 := fx.requestIdentityTrace(t, "q="+dcUserID)
	if code3 != http.StatusOK || !resp3.Found || resp3.Kind != traceKindIdentity || len(resp3.IdentitySummary.MatchedDiscordUsers) != 1 {
		t.Fatalf("18-digit snowflake fallback failed: code=%d raw=%s", code3, raw3)
	}
	const bigSnowflakeID = "19999999999999999999" // 20 位，超出 math.MaxInt64，走 traceModeReqID 兜底分支
	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: bigSnowflakeID,
		Username:      "big_snowflake_user",
		GlobalName:    "大数雪花用户",
		VerifiedAt:    now - 60,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin big snowflake: %v", err)
	}
	codeBig, respBig, rawBig := fx.requestIdentityTrace(t, "q="+bigSnowflakeID)
	if codeBig != http.StatusOK || !respBig.Found || respBig.Kind != traceKindIdentity ||
		len(respBig.IdentitySummary.MatchedDiscordUsers) != 1 ||
		respBig.IdentitySummary.MatchedDiscordUsers[0].DiscordUserID != bigSnowflakeID {
		t.Fatalf("20-digit snowflake fallback failed: code=%d raw=%s", codeBig, rawBig)
	}

	// 4) 未绑定昵称/Discord 的裸项目 ID 查询也能命中其历史记录
	code4, resp4, raw4 := fx.requestIdentityTrace(t, "q="+projBare+"&mode=project_id")
	if code4 != http.StatusOK || !resp4.Found || resp4.Kind != traceKindIdentity || resp4.Total != 1 || resp4.Records[0].ID != 5005 {
		t.Fatalf("bare project query failed: code=%d raw=%s", code4, raw4)
	}

	// 5) 显式 mode=nickname 查不到时返回 kind="identity", found=false（不回退 single）
	code5, resp5, raw5 := fx.requestIdentityTrace(t, "q=no-such-nickname&mode=nickname")
	if code5 != http.StatusOK || !resp5.OK || resp5.Found || resp5.Kind != traceKindIdentity || resp5.Records == nil || resp5.ActiveRequests == nil {
		t.Fatalf("explicit nickname not found mismatch: code=%d raw=%s", code5, raw5)
	}

	// 6) 原地钻取单条记录 #5004 返回 kind="single" 且带 local_intercept=true
	code6, single6, raw6 := fx.requestTrace(t, "q=%235004")
	if code6 != http.StatusOK || !single6.Found || single6.Kind != traceKindSingle || single6.Record == nil || !single6.Record.LocalIntercept {
		t.Fatalf("drill-down single trace mismatch: code=%d raw=%s", code6, raw6)
	}
}

func (fx *traceTestFixture) requestIPTrace(t *testing.T, rawQuery string) (int, recordTraceIPResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	target := "/api/admin/records/trace"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	fx.adm.adminTraceRecord(w, r)
	var body recordTraceIPResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal ip trace response: %v, raw=%s", err, w.Body.String())
		}
	}
	return w.Code, body, w.Body.String()
}

func (fx *traceTestFixture) requestNodeTrace(t *testing.T, rawQuery string) (int, recordTraceNodeResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	target := "/api/admin/records/trace"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	fx.adm.adminTraceRecord(w, r)
	var body recordTraceNodeResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal node trace response: %v, raw=%s", err, w.Body.String())
		}
	}
	return w.Code, body, w.Body.String()
}

func (fx *traceTestFixture) requestGlobalTrace(t *testing.T, rawQuery string) (int, recordTraceGlobalResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	target := "/api/admin/records/trace"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	fx.adm.adminTraceRecord(w, r)
	var body recordTraceGlobalResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal global trace response: %v, raw=%s", err, w.Body.String())
		}
	}
	return w.Code, body, w.Body.String()
}

func TestAdminRecordTrace_IPSingleAndIPv6FourSources(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()

	stats.Close()
	if err := stats.Init(fx.usage); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	now := time.Now().Unix()
	const (
		targetIP  = "198.51.100.1"
		siblingIP = "198.51.100.10" // 刻意制造相同前缀，验证单 IP 精确匹配绝不串台
		ipv6Canon = "2001:db8::cafe"
		dcUID     = "661122334455667788"
		projID    = "proj-ip-alpha"
		activeReq = "aa11bb22cc33dd44ee55ff66"
		otherReq  = "ff55ee44dd33cc22bb11aa00"
	)

	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: dcUID,
		Username:      "ip_owner",
		GlobalName:    "IP 档案用户",
		GuildNick:     "星海观测者",
		VerifiedAt:    now - 3600,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	if err := fx.usage.SetProjectNicknameWithDiscord(ctx, projID, "星海单IP项目", dcUID); err != nil {
		t.Fatalf("SetProjectNicknameWithDiscord: %v", err)
	}

	// 黑名单：单 IP 活跃规则 + 覆盖 /24 规则 + 无关规则
	if _, err := fx.usage.UpsertIPBlacklist(ctx, targetIP, "单IP封禁", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist single: %v", err)
	}
	if _, err := fx.usage.UpsertIPBlacklist(ctx, "198.51.100.0/24", "网段连坐", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist cidr: %v", err)
	}
	if _, err := fx.usage.UpsertIPBlacklist(ctx, "203.0.113.0/24", "无关网段", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist unrelated: %v", err)
	}

	// 业务请求记录：targetIP 4 条 + siblingIP 1 条 + IPv6 1 条
	usageRecs := []db.UsageRecord{
		{ID: 6001, TS: now - 40, ReqID: "100000000000000000000001", Model: "gemini-2.5-pro", UseID: projID, DiscordUserID: dcUID, ClientIP: targetIP, Success: true, StatusCode: 200, UpstreamTTFBMs: 400},
		{ID: 6002, TS: now - 30, ReqID: "100000000000000000000002", Model: "gemini-2.5-pro", UseID: projID, DiscordUserID: dcUID, ClientIP: targetIP, Success: false, StatusCode: 502, ErrorReason: "upstream 502", RateLimits: 2, UpstreamTTFBMs: 800},
		{ID: 6003, TS: now - 20, ReqID: "100000000000000000000003", Model: "gemini-2.5-flash", UseID: projID, DiscordUserID: dcUID, ClientIP: targetIP, Success: false, StatusCode: 499, ErrorReason: "canceled"},
		{ID: 6004, TS: now - 10, ReqID: "100000000000000000000004", Model: "gemini-2.5-pro", UseID: projID, DiscordUserID: dcUID, ClientIP: targetIP, Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "缺少 model"},
		{ID: 6005, TS: now - 8, ReqID: "100000000000000000000005", Model: "gemini-2.5-pro", UseID: "proj-sibling", ClientIP: siblingIP, Success: true, StatusCode: 200},
		{ID: 6006, TS: now - 5, ReqID: "100000000000000000000006", Model: "gemini-2.5-pro", UseID: projID, DiscordUserID: dcUID, ClientIP: ipv6Canon, Success: true, StatusCode: 200, UpstreamTTFBMs: 500},
	}
	for _, rec := range usageRecs {
		if err := fx.usage.Insert(rec); err != nil {
			t.Fatalf("Insert %d: %v", rec.ID, err)
		}
	}

	// 门外拦截：targetIP(auth, probe, noise) + siblingIP(auth) + IPv6(discord)
	gbEvents := []db.GatewayBlockEvent{
		{TS: now - 35, LastTS: now - 35, Category: db.GatewayBlockCatAuth, ErrorCode: "invalid_key", StatusCode: 401, Method: "POST", Path: "/v1/chat/completions", ClientIP: targetIP, Summary: "无效密钥", HitCount: 3},
		{TS: now - 25, LastTS: now - 25, Category: db.GatewayBlockCatProbe, ErrorCode: "quota_probe", StatusCode: 403, Method: "GET", Path: "/v1/dashboard/billing", ClientIP: targetIP, Summary: "外部探测", HitCount: 2},
		{TS: now - 15, LastTS: now - 15, Category: db.GatewayBlockCatNoise, ErrorCode: "not_found", StatusCode: 404, Method: "GET", Path: "/favicon.ico", ClientIP: targetIP, Summary: "404 噪声", HitCount: 5},
		{TS: now - 12, LastTS: now - 12, Category: db.GatewayBlockCatAuth, ErrorCode: "invalid_key", StatusCode: 401, Method: "POST", Path: "/v1/chat/completions", ClientIP: siblingIP, Summary: "相邻IP误报验证", HitCount: 1},
		{TS: now - 6, LastTS: now - 6, Category: db.GatewayBlockCatDiscord, ErrorCode: "pass_expired", StatusCode: 403, Method: "POST", Path: "/v1beta/models", ClientIP: ipv6Canon, Summary: "IPv6 通行证过期", HitCount: 1},
	}
	for _, ev := range gbEvents {
		if err := fx.usage.UpsertGatewayBlockEvent(ctx, ev, 0); err != nil {
			t.Fatalf("UpsertGatewayBlockEvent: %v", err)
		}
	}

	// Discord 认证审计事件
	dcEvents := []db.DiscordAuthEvent{
		{TS: now - 30, DiscordUserID: dcUID, Username: "ip_owner", EventType: "login", Success: true, Detail: "验证通过", IP: targetIP},
		{TS: now - 18, DiscordUserID: dcUID, Username: "ip_owner", EventType: "login", Success: false, ReasonCode: "missing_role", Detail: "缺少身份组", IP: siblingIP},
		{TS: now - 4, DiscordUserID: dcUID, Username: "ip_owner", EventType: "login", Success: true, Detail: "IPv6 登录", IP: ipv6Canon},
	}
	for _, ev := range dcEvents {
		if err := fx.usage.RecordDiscordAuthEvent(ctx, ev); err != nil {
			t.Fatalf("RecordDiscordAuthEvent: %v", err)
		}
	}

	// 在途请求：targetIP 与 siblingIP 各一条
	stats.StartReq(activeReq, "gemini-2.5-pro", projID, "public-arena", true)
	t.Cleanup(func() { stats.StopReq(activeReq) })
	stats.SetReqDiscordUser(activeReq, dcUID)
	stats.SetReqClientIP(activeReq, targetIP)

	stats.StartReq(otherReq, "gemini-2.5-pro", "proj-sibling", "public-arena", true)
	t.Cleanup(func() { stats.StopReq(otherReq) })
	stats.SetReqClientIP(otherReq, siblingIP)

	// 1) auto 模式识别单 IPv4，默认 include_noise=0
	code, resp, raw := fx.requestIPTrace(t, "q="+targetIP)
	if code != http.StatusOK || !resp.OK || !resp.Found || resp.Kind != traceKindIP {
		t.Fatalf("single IPv4 trace failed: code=%d raw=%s", code, raw)
	}
	if resp.IPSummary.Target != targetIP || resp.IPSummary.IsCIDR || !resp.IPSummary.Blocked || resp.IPSummary.EffectiveRange != "all" {
		t.Fatalf("ip_summary header mismatch: %+v", resp.IPSummary)
	}
	if len(resp.IPSummary.BlacklistRules) != 2 {
		t.Fatalf("expected 2 matched blacklist rules (single + /24), got %+v", resp.IPSummary.BlacklistRules)
	}
	st := resp.IPSummary.Stats
	if st.Total != 4 || st.Success != 1 || st.Errors != 2 || st.Canceled != 1 || st.Intercepted != 1 || st.Total429 != 2 || st.AvgFirstMs != 600 {
		t.Fatalf("ip stats mismatch: %+v", st)
	}
	if resp.Total != 4 || len(resp.Records) != 4 {
		t.Fatalf("records should only include targetIP (4 rows), got total=%d len=%d", resp.Total, len(resp.Records))
	}
	if resp.Records[0].ID != 6004 || !resp.Records[0].IPBlocked || resp.Records[0].ProjectNickname != "星海单IP项目" ||
		resp.Records[0].DiscordDisplayName != "星海观测者" || resp.Records[0].DiscordUsername != "ip_owner" {
		t.Fatalf("record enrichment mismatch: %+v", resp.Records[0])
	}
	if len(resp.ActiveRequests) != 1 || resp.ActiveRequests[0].ReqID != activeReq ||
		!resp.ActiveRequests[0].IPBlocked || resp.ActiveRequests[0].ProjectNickname != "星海单IP项目" {
		t.Fatalf("active_requests mismatch: %+v", resp.ActiveRequests)
	}
	if len(resp.IPSummary.MatchedProjects) != 1 || resp.IPSummary.MatchedProjects[0].ProjectID != projID ||
		resp.IPSummary.MatchedProjects[0].Nickname != "星海单IP项目" {
		t.Fatalf("matched_projects mismatch: %+v", resp.IPSummary.MatchedProjects)
	}
	if len(resp.IPSummary.MatchedDiscordUsers) != 1 || resp.IPSummary.MatchedDiscordUsers[0].DiscordUserID != dcUID {
		t.Fatalf("matched_discord_users mismatch: %+v", resp.IPSummary.MatchedDiscordUsers)
	}
	if resp.IPSummary.BlockTotal != 2 || len(resp.GatewayBlocks) != 2 ||
		resp.IPSummary.BlockCounts[db.GatewayBlockCatAuth] != 1 ||
		resp.IPSummary.BlockCounts[db.GatewayBlockCatProbe] != 1 ||
		resp.IPSummary.BlockCounts[db.GatewayBlockCatNoise] != 1 {
		t.Fatalf("gateway_blocks (exclude noise) mismatch: total=%d len=%d counts=%+v", resp.IPSummary.BlockTotal, len(resp.GatewayBlocks), resp.IPSummary.BlockCounts)
	}
	for _, gb := range resp.GatewayBlocks {
		if gb.ClientIP != targetIP || !gb.IPBlocked || gb.Category == db.GatewayBlockCatNoise {
			t.Fatalf("unexpected gateway_block item: %+v", gb)
		}
	}
	if resp.IPSummary.DiscordEventTotal != 1 || len(resp.DiscordEvents) != 1 || resp.DiscordEvents[0].IP != targetIP {
		t.Fatalf("discord_events mismatch: total=%d items=%+v", resp.IPSummary.DiscordEventTotal, resp.DiscordEvents)
	}

	// 2) include_noise=1 应包含 noise 条目（仍不含 siblingIP）
	codeN, respN, rawN := fx.requestIPTrace(t, "q="+targetIP+"&mode=ip&include_noise=1")
	if codeN != http.StatusOK || respN.IPSummary.BlockTotal != 3 || len(respN.GatewayBlocks) != 3 {
		t.Fatalf("include_noise=1 mismatch: code=%d total=%d len=%d raw=%s", codeN, respN.IPSummary.BlockTotal, len(respN.GatewayBlocks), rawN)
	}

	// 3) 非规范大写 IPv6 自动识别并归一为小写简写，精准命中四源
	codeV6, respV6, rawV6 := fx.requestIPTrace(t, "q=2001:db8:0:0::CAFE")
	if codeV6 != http.StatusOK || !respV6.Found || respV6.Kind != traceKindIP ||
		respV6.IPSummary.Target != ipv6Canon || respV6.IPSummary.IsCIDR || respV6.IPSummary.Blocked {
		t.Fatalf("IPv6 trace mismatch: code=%d raw=%s", codeV6, rawV6)
	}
	if respV6.Total != 1 || respV6.Records[0].ID != 6006 || respV6.IPSummary.BlockTotal != 1 || respV6.IPSummary.DiscordEventTotal != 1 {
		t.Fatalf("IPv6 four-source mismatch: total=%d block=%d dc=%d", respV6.Total, respV6.IPSummary.BlockTotal, respV6.IPSummary.DiscordEventTotal)
	}
}

func TestAdminRecordTrace_IPCIDRDefault7dAndRangeOverride(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()

	now := time.Now().Unix()
	const (
		ipRecent = "198.51.100.20"
		ipOld    = "198.51.100.30"
		ipOut    = "198.51.101.20"
		v6A      = "2001:db8:abcd::1"
		v6B      = "2001:db8:abcd::2"
	)

	// 网段内单个 IP 被拉黑：对于 /24 查询应出现在 blacklist_rules 中，但整段 blocked=false
	if _, err := fx.usage.UpsertIPBlacklist(ctx, ipRecent, "单IP规则", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist single: %v", err)
	}

	records := []db.UsageRecord{
		{ID: 7001, TS: now - 2*86400, ReqID: "200000000000000000000001", Model: "gemini-2.5-pro", UseID: "proj-c1", ClientIP: ipRecent, Success: true, StatusCode: 200},
		{ID: 7002, TS: now - 15*86400, ReqID: "200000000000000000000002", Model: "gemini-2.5-pro", UseID: "proj-c2", ClientIP: ipOld, Success: false, StatusCode: 503, ErrorReason: "old failure"},
		{ID: 7003, TS: now - 3600, ReqID: "200000000000000000000003", Model: "gemini-2.5-pro", UseID: "proj-out", ClientIP: ipOut, Success: true, StatusCode: 200},
		{ID: 7004, TS: now - 3600, ReqID: "200000000000000000000004", Model: "gemini-2.5-flash", UseID: "proj-v6", ClientIP: v6A, Success: true, StatusCode: 200},
		{ID: 7005, TS: now - 1800, ReqID: "200000000000000000000005", Model: "gemini-2.5-flash", UseID: "proj-v6", ClientIP: v6B, Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "bad req"},
	}
	for _, rec := range records {
		if err := fx.usage.Insert(rec); err != nil {
			t.Fatalf("Insert %d: %v", rec.ID, err)
		}
	}
	if err := fx.usage.UpsertGatewayBlockEvent(ctx, db.GatewayBlockEvent{
		TS: now - 2*86400, LastTS: now - 2*86400, Category: db.GatewayBlockCatProbe,
		ErrorCode: "probe", StatusCode: 403, Method: "GET", Path: "/admin", ClientIP: ipRecent, Summary: "recent probe",
	}, 0); err != nil {
		t.Fatalf("UpsertGatewayBlockEvent recent: %v", err)
	}
	if err := fx.usage.UpsertGatewayBlockEvent(ctx, db.GatewayBlockEvent{
		TS: now - 15*86400, LastTS: now - 15*86400, Category: db.GatewayBlockCatAuth,
		ErrorCode: "auth", StatusCode: 401, Method: "POST", Path: "/v1", ClientIP: ipOld, Summary: "old auth",
	}, 0); err != nil {
		t.Fatalf("UpsertGatewayBlockEvent old: %v", err)
	}

	// 1) 未指定 range/from_ts 时，CIDR 自动采用 7d 默认时间窗并写回 effective_range="7d"
	code, resp, raw := fx.requestIPTrace(t, "q=198.51.100.99/24")
	if code != http.StatusOK || !resp.Found || resp.Kind != traceKindIP {
		t.Fatalf("CIDR default 7d trace failed: code=%d raw=%s", code, raw)
	}
	if resp.IPSummary.Target != "198.51.100.0/24" || !resp.IPSummary.IsCIDR || resp.IPSummary.Blocked {
		t.Fatalf("CIDR summary mismatch (should mask to .0/24 and not fully blocked): %+v", resp.IPSummary)
	}
	if resp.Query.EffectiveRange != "7d" || resp.IPSummary.EffectiveRange != "7d" {
		t.Fatalf("expected effective_range=7d, got query=%q summary=%q", resp.Query.EffectiveRange, resp.IPSummary.EffectiveRange)
	}
	if len(resp.IPSummary.BlacklistRules) != 1 || resp.IPSummary.BlacklistRules[0].Target != ipRecent {
		t.Fatalf("overlapping blacklist_rules mismatch: %+v", resp.IPSummary.BlacklistRules)
	}
	if resp.Total != 1 || resp.Records[0].ID != 7001 || resp.IPSummary.BlockTotal != 1 {
		t.Fatalf("7d window should only match recent record & block, got total=%d block=%d", resp.Total, resp.IPSummary.BlockTotal)
	}

	// 2) 添加覆盖超网 /16 规则后，CIDR 整段应判 blocked=true；且传 range=all 可看到 15 天前历史记录
	if _, err := fx.usage.UpsertIPBlacklist(ctx, "198.51.0.0/16", "超网封禁", 0, now); err != nil {
		t.Fatalf("UpsertIPBlacklist supernet: %v", err)
	}
	codeAll, respAll, rawAll := fx.requestIPTrace(t, "q=198.51.100.0/24&range=all")
	if codeAll != http.StatusOK || !respAll.IPSummary.Blocked || respAll.IPSummary.EffectiveRange != "all" {
		t.Fatalf("CIDR range=all mismatch: code=%d raw=%s", codeAll, rawAll)
	}
	if respAll.Total != 2 || respAll.IPSummary.BlockTotal != 2 || len(respAll.IPSummary.RecentIPs) != 2 {
		t.Fatalf("CIDR range=all should include both .20 and .30: total=%d block=%d ips=%+v", respAll.Total, respAll.IPSummary.BlockTotal, respAll.IPSummary.RecentIPs)
	}

	// 3) IPv6 CIDR /64 查询
	codeV6, respV6, rawV6 := fx.requestIPTrace(t, "q=2001:db8:abcd::/64")
	if codeV6 != http.StatusOK || !respV6.Found || !respV6.IPSummary.IsCIDR || respV6.Total != 2 {
		t.Fatalf("IPv6 CIDR trace mismatch: code=%d total=%d raw=%s", codeV6, respV6.Total, rawV6)
	}

	// 4) 全网段 /0 在显式 mode=ip 与默认 mode=auto 下均应返回 400 明确拒收；含 / 的普通关键词不被误杀
	for _, q := range []string{
		"q=0.0.0.0/0&mode=ip",
		"q=::/0&mode=ip",
		"q=0.0.0.0/0",
		"q=::/0",
		"q=::ffff:0.0.0.0/96",
		"q=not-an-ip&mode=ip",
	} {
		badCode, _, badRaw := fx.requestIPTrace(t, q)
		if badCode != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400 (raw=%s)", q, badCode, badRaw)
		}
	}
	slashCode, _, slashRaw := fx.requestIdentityTrace(t, "q=team/alpha")
	if slashCode != http.StatusOK {
		t.Fatalf("ordinary keyword with slash should not be rejected as CIDR: status=%d raw=%s", slashCode, slashRaw)
	}
}

func TestAdminRecordTrace_NodeGlobalAndCombinedFilters(t *testing.T) {
	fx := newRecordTraceFixture(t)

	stats.Close()
	if err := stats.Init(fx.usage); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	now := time.Now().Unix()
	records := []db.UsageRecord{
		{ID: 8001, TS: now - 500, ReqID: "300000000000000000000001", Model: "gemini-2.5-pro", RequestedModel: "抗截断-gemini-2.5-pro", UseID: "proj-n1", NodeName: "JP-Tokyo-01", NodeURI: "vless://tokyo.example.com:443", Success: true, StatusCode: 200, UpstreamTTFBMs: 300},
		{ID: 8002, TS: now - 400, ReqID: "300000000000000000000002", Model: "gemini-2.5-pro", RequestedModel: "gemini-2.5-pro", UseID: "proj-n2", NodeName: "JP-Tokyo-01", NodeURI: "vless://tokyo.example.com:443", Success: false, StatusCode: 502, ErrorReason: "upstream gateway timeout", UpstreamTTFBMs: 900},
		{ID: 8003, TS: now - 300, ReqID: "300000000000000000000003", Model: "gemini-2.5-flash", RequestedModel: "gemini-2.5-flash", UseID: "proj-n2", NodeName: "US-West-02", NodeURI: "vless://uswest.example.com:443", Success: false, StatusCode: 499, ErrorReason: "client canceled"},
		{ID: 8004, TS: now - 200, ReqID: "300000000000000000000004", Model: "gemini-2.5-pro", RequestedModel: "gemini-2.5-pro", UseID: "proj-n3", NodeName: "", NodeURI: "", Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "缺少 model 字段"},
	}
	for _, rec := range records {
		if err := fx.usage.Insert(rec); err != nil {
			t.Fatalf("Insert %d: %v", rec.ID, err)
		}
	}

	// 启动一条命中 JP-Tokyo-01 的在途请求
	const activeNodeReq = "bb22cc33dd44ee55ff66aa11"
	stats.StartReq(activeNodeReq, "gemini-2.5-pro", "proj-n1", "key-main", true)
	t.Cleanup(func() { stats.StopReq(activeNodeReq) })
	stats.RecordNode(activeNodeReq, "JP-Tokyo-01", "vless://tokyo.example.com:443")

	// 1) node 模式：按节点名模糊 + URI 模糊 + 叠加 outcome/status_code/error_q 组合筛选
	codeN, respN, rawN := fx.requestNodeTrace(t, "q=Tokyo&mode=node")
	if codeN != http.StatusOK || !respN.Found || respN.Kind != traceKindNode {
		t.Fatalf("node trace failed: code=%d raw=%s", codeN, rawN)
	}
	if respN.NodeSummary.Keyword != "Tokyo" || len(respN.NodeSummary.MatchedNodes) != 1 || respN.NodeSummary.MatchedNodes[0] != "JP-Tokyo-01" {
		t.Fatalf("node_summary mismatch: %+v", respN.NodeSummary)
	}
	if respN.NodeSummary.Stats.Total != 2 || respN.NodeSummary.Stats.AvgFirstMs != 600 || len(respN.ActiveRequests) != 1 {
		t.Fatalf("node stats/active mismatch: stats=%+v active=%d", respN.NodeSummary.Stats, len(respN.ActiveRequests))
	}

	codeURI, respURI, rawURI := fx.requestNodeTrace(t, "q=uswest.example.com&mode=node")
	if codeURI != http.StatusOK || !respURI.Found || respURI.Total != 1 || respURI.Records[0].ID != 8003 {
		t.Fatalf("node URI trace mismatch: code=%d raw=%s", codeURI, rawURI)
	}

	codeNF, respNF, rawNF := fx.requestNodeTrace(t, "q=Tokyo&mode=node&outcome=upstream_failed&status_code=502&error_q=timeout")
	if codeNF != http.StatusOK || respNF.Total != 1 || respNF.Records[0].ID != 8002 || len(respNF.ActiveRequests) != 0 {
		t.Fatalf("node combined filter mismatch: code=%d raw=%s", codeNF, rawNF)
	}

	// 2) auto 模式下 q 为空但带筛选条件 -> 自动进入 global 模式
	codeG1, respG1, rawG1 := fx.requestGlobalTrace(t, "status_code=502&error_q=gateway")
	if codeG1 != http.StatusOK || !respG1.Found || respG1.Kind != traceKindGlobal || respG1.Query.Mode != traceModeGlobal {
		t.Fatalf("auto->global trace failed: code=%d raw=%s", codeG1, rawG1)
	}
	if respG1.Total != 1 || respG1.Records[0].ID != 8002 || respG1.GlobalSummary.Stats.Errors != 1 {
		t.Fatalf("global 502 filter mismatch: total=%d stats=%+v", respG1.Total, respG1.GlobalSummary.Stats)
	}

	// 验证各类 outcome 与 model/时间窗筛选
	globalCases := []struct {
		query   string
		wantIDs []int64
	}{
		{"outcome=intercepted", []int64{8004}},
		{"outcome=canceled", []int64{8003}},
		{"outcome=failed", []int64{8004, 8003, 8002}},
		{"only_failed=1", []int64{8004, 8003, 8002}},
		{"model=%E6%8A%97%E6%88%AA%E6%96%AD", []int64{8001}},
		{fmt.Sprintf("from_ts=%d&to_ts=%d", now-450, now-250), []int64{8003, 8002}},
		{"mode=global&limit=2&offset=1", []int64{8003, 8002}},
	}
	for _, tc := range globalCases {
		c, g, r := fx.requestGlobalTrace(t, tc.query)
		if c != http.StatusOK || g.Kind != traceKindGlobal {
			t.Fatalf("global %q failed: code=%d raw=%s", tc.query, c, r)
		}
		if len(g.Records) != len(tc.wantIDs) {
			t.Fatalf("global %q len=%d want=%d (raw=%s)", tc.query, len(g.Records), len(tc.wantIDs), r)
		}
		for i, wantID := range tc.wantIDs {
			if g.Records[i].ID != wantID {
				t.Fatalf("global %q record[%d]=%d want=%d", tc.query, i, g.Records[i].ID, wantID)
			}
		}
	}

	// 3) 非法筛选参数返回 400
	badFilterQueries := []string{
		"mode=global&range=99d",
		"mode=global&outcome=bogus",
		"mode=global&from_ts=-5",
		"mode=global&from_ts=200&to_ts=100",
		"mode=global&status_code=99",
		"mode=global&status_code=600",
		"mode=global&model=bad%0Amodel",
		"mode=global&error_q=bad%0Aerr",
	}
	for _, q := range badFilterQueries {
		badCode, _, badRaw := fx.requestGlobalTrace(t, q)
		if badCode != http.StatusBadRequest {
			t.Fatalf("bad filter %q status=%d, want 400 (raw=%s)", q, badCode, badRaw)
		}
	}
}

func TestAdminRecordTrace_IdentityWithDiscordEventsAndFilters(t *testing.T) {
	fx := newRecordTraceFixture(t)
	ctx := context.Background()
	now := time.Now().Unix()

	const (
		dcUID   = "554433221100998877"
		barePrj = "proj-bare-with-dc"
	)
	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: dcUID,
		Username:      "audit_user",
		GlobalName:    "审计联动用户",
		VerifiedAt:    now - 7200,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	// 故意不给 barePrj 绑定昵称，仅在 usage_log 里携带 discord_user_id，验证自动联动查出 discord_events。
	if err := fx.usage.Insert(db.UsageRecord{
		ID: 9001, TS: now - 100, ReqID: "400000000000000000000001",
		Model: "gemini-2.5-pro", UseID: barePrj, DiscordUserID: dcUID,
		ClientIP: "203.0.113.99", Success: true, StatusCode: 200,
	}); err != nil {
		t.Fatalf("Insert 9001: %v", err)
	}
	if err := fx.usage.Insert(db.UsageRecord{
		ID: 9002, TS: now - 50, ReqID: "400000000000000000000002",
		Model: "gemini-2.5-flash", UseID: barePrj, DiscordUserID: dcUID,
		ClientIP: "203.0.113.99", Success: false, LocalIntercept: true, StatusCode: 400, ErrorReason: "非法思考等级",
	}); err != nil {
		t.Fatalf("Insert 9002: %v", err)
	}
	if err := fx.usage.RecordDiscordAuthEvent(ctx, db.DiscordAuthEvent{
		TS: now - 3600, DiscordUserID: dcUID, Username: "audit_user",
		EventType: "login", Success: true, Detail: "旧登录事件", IP: "203.0.113.99",
	}); err != nil {
		t.Fatalf("RecordDiscordAuthEvent old: %v", err)
	}
	if err := fx.usage.RecordDiscordAuthEvent(ctx, db.DiscordAuthEvent{
		TS: now - 60, DiscordUserID: dcUID, Username: "audit_user",
		EventType: "refresh", Success: false, ReasonCode: "missing_role", Detail: "近期刷新失败", IP: "203.0.113.99",
	}); err != nil {
		t.Fatalf("RecordDiscordAuthEvent new: %v", err)
	}

	// 1) 按未绑定昵称的 barePrj 查身份，同时叠加 outcome=intercepted 与 error_q 筛选
	code, resp, raw := fx.requestIdentityTrace(t, "q="+barePrj+"&mode=project_id&outcome=intercepted&error_q=%E6%80%9D%E8%80%83")
	if code != http.StatusOK || !resp.Found || resp.Kind != traceKindIdentity {
		t.Fatalf("identity filtered query failed: code=%d raw=%s", code, raw)
	}
	if resp.Total != 1 || resp.Records[0].ID != 9002 || resp.IdentitySummary.Stats.Intercepted != 1 {
		t.Fatalf("identity intercepted filter mismatch: total=%d stats=%+v", resp.Total, resp.IdentitySummary.Stats)
	}
	if resp.DiscordEventTotal != 2 || len(resp.DiscordEvents) != 2 {
		t.Fatalf("expected 2 linked discord_events from bare project record, got total=%d len=%d", resp.DiscordEventTotal, len(resp.DiscordEvents))
	}

	// 2) 时间窗筛选同时过滤 discord_events
	codeT, respT, rawT := fx.requestIdentityTrace(t, fmt.Sprintf("q=audit_user&mode=nickname&from_ts=%d", now-300))
	if codeT != http.StatusOK || !respT.Found || respT.DiscordEventTotal != 1 || len(respT.DiscordEvents) != 1 ||
		respT.DiscordEvents[0].ReasonCode != "missing_role" {
		t.Fatalf("identity discord_events time filter mismatch: code=%d total=%d raw=%s", codeT, respT.DiscordEventTotal, rawT)
	}

	// 3) 通过项目昵称查询且历史关联用户落在后续分页（不在当前页 rawRecords 中）时，仍通过 summary.AssociatedUsers 完整补齐档案与 discord_events
	const (
		nickProj = "proj-nick-paged-dc"
		oldDCUID = "554433221100998800"
	)
	if _, err := fx.usage.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: oldDCUID,
		Username:      "paged_old_user",
		GlobalName:    "次页历史用户",
		VerifiedAt:    now - 7200,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin oldDCUID: %v", err)
	}
	// 仅绑定项目昵称（不绑 Discord），两页记录分属两个不同历史用户
	if err := fx.usage.SetProjectNickname(ctx, nickProj, "分页补齐测试项目"); err != nil {
		t.Fatalf("SetProjectNickname: %v", err)
	}
	if err := fx.usage.Insert(db.UsageRecord{
		ID: 9003, TS: now - 200, ReqID: "400000000000000000000003",
		Model: "gemini-2.5-pro", UseID: nickProj, DiscordUserID: oldDCUID,
		ClientIP: "203.0.113.100", Success: true, StatusCode: 200,
	}); err != nil {
		t.Fatalf("Insert 9003: %v", err)
	}
	if err := fx.usage.Insert(db.UsageRecord{
		ID: 9004, TS: now - 20, ReqID: "400000000000000000000004",
		Model: "gemini-2.5-pro", UseID: nickProj, DiscordUserID: dcUID,
		ClientIP: "203.0.113.100", Success: true, StatusCode: 200,
	}); err != nil {
		t.Fatalf("Insert 9004: %v", err)
	}
	if err := fx.usage.RecordDiscordAuthEvent(ctx, db.DiscordAuthEvent{
		TS: now - 150, DiscordUserID: oldDCUID, Username: "paged_old_user",
		EventType: "login", Success: true, Detail: "次页用户登录事件", IP: "203.0.113.100",
	}); err != nil {
		t.Fatalf("RecordDiscordAuthEvent oldDCUID: %v", err)
	}

	// limit=1&offset=0 仅返回 #9004（属于 dcUID），#9003（属于 oldDCUID）在第 2 页
	codeP, respP, rawP := fx.requestIdentityTrace(t, "q=%E5%88%86%E9%A1%B5%E8%A1%A5%E9%BD%90%E6%B5%8B%E8%AF%95%E9%A1%B9%E7%9B%AE&mode=nickname&limit=1&offset=0")
	if codeP != http.StatusOK || !respP.Found || respP.Kind != traceKindIdentity {
		t.Fatalf("paged nickname identity trace failed: code=%d raw=%s", codeP, rawP)
	}
	if len(respP.Records) != 1 || respP.Records[0].ID != 9004 || respP.Total != 2 {
		t.Fatalf("paged records mismatch: total=%d records=%+v", respP.Total, respP.Records)
	}
	foundOldUser, foundNewUser := false, false
	for _, u := range respP.IdentitySummary.MatchedDiscordUsers {
		if u.DiscordUserID == oldDCUID {
			foundOldUser = true
		}
		if u.DiscordUserID == dcUID {
			foundNewUser = true
		}
	}
	if !foundOldUser || !foundNewUser {
		t.Fatalf("expected both current-page and next-page discord users via summary.AssociatedUsers, got %+v", respP.IdentitySummary.MatchedDiscordUsers)
	}
	foundOldEvent := false
	for _, ev := range respP.DiscordEvents {
		if ev.DiscordUserID == oldDCUID && ev.Detail == "次页用户登录事件" {
			foundOldEvent = true
		}
	}
	if !foundOldEvent || respP.DiscordEventTotal != 3 {
		t.Fatalf("expected discord_events to include next-page user event (total=3), got total=%d events=%+v", respP.DiscordEventTotal, respP.DiscordEvents)
	}
}
