package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

// TestHTTPLogSwitch 验证全局开关默认关闭、可切换、保留天数默认与配置。
func TestHTTPLogSwitch(t *testing.T) {
	s, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	InitHTTPLog(s)
	if HTTPLogRecorder().Enabled() {
		t.Fatal("http_log 开关应默认关闭")
	}
	SetHTTPLogEnabled(true)
	if !HTTPLogRecorder().Enabled() {
		t.Fatal("SetHTTPLogEnabled(true) 未生效")
	}
	SetHTTPLogEnabled(false)
	if HTTPLogRecorder().Enabled() {
		t.Fatal("SetHTTPLogEnabled(false) 未生效")
	}

	if HTTPLogRetentionDays() != 30 {
		t.Fatalf("默认保留天数应为 30, got %d", HTTPLogRetentionDays())
	}
	SetHTTPLogRetentionDays(14)
	if HTTPLogRetentionDays() != 14 {
		t.Fatalf("SetHTTPLogRetentionDays(14) 未生效, got %d", HTTPLogRetentionDays())
	}
	SetHTTPLogRetentionDays(0)
	if HTTPLogRetentionDays() != 14 {
		t.Fatalf("SetHTTPLogRetentionDays(0) 应被忽略, got %d", HTTPLogRetentionDays())
	}

	// body 捕获上限：默认 0（不截断），可配置。
	if got := HTTPLogRecorder().BodyCapBytes(); got != 0 {
		t.Fatalf("默认 body cap 应为 0, got %d", got)
	}
	SetHTTPLogBodyCapBytes(65536)
	if got := HTTPLogRecorder().BodyCapBytes(); got != 65536 {
		t.Fatalf("SetHTTPLogBodyCapBytes(65536) 未生效, got %d", got)
	}
	SetHTTPLogBodyCapBytes(-1)
	if got := HTTPLogRecorder().BodyCapBytes(); got != 65536 {
		t.Fatalf("SetHTTPLogBodyCapBytes(-1) 应被忽略, got %d", got)
	}

	CloseHTTPLog()
}

// TestHTTPLogRecorderDisabled 验证开关关闭时 Record 不落库。
func TestHTTPLogRecorderDisabled(t *testing.T) {
	s, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	store := s
	InitHTTPLog(store)
	SetHTTPLogEnabled(false)
	defer CloseHTTPLog()

	rec := HTTPLogRecorder()
	if rec.Enabled() {
		t.Fatal("开关关闭时 recorder 不应 enabled")
	}
	rec.Record(transport.HTTPLogRecord{TS: time.Now().Unix(), RequestID: "x", Success: true})

	CloseHTTPLog()

	pg, err := store.History(1, 20, db.HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if pg.Total != 0 {
		t.Fatalf("开关关闭时不应有记录, got %d", pg.Total)
	}
}

// TestHTTPLogRecorderEnabled 验证开关开启时 Record 批量落库、节点名解析生效。
func TestHTTPLogRecorderEnabled(t *testing.T) {
	s, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	store := s
	InitHTTPLog(store)
	SetHTTPLogEnabled(true)
	SetHTTPLogNodeNamer(func(uri string) string {
		if uri == "socks5://n" {
			return "node-a"
		}
		return uri
	})
	defer CloseHTTPLog()

	rec := HTTPLogRecorder()
	if !rec.Enabled() {
		t.Fatal("开关开启时 recorder 应 enabled")
	}
	rec.Record(transport.HTTPLogRecord{
		TS: time.Now().Unix(), RequestID: "ok-1", Scope: "express",
		NodeURI: "socks5://n", Success: true, StatusCode: 200, HTTPVersion: "HTTP/2",
		TCPReused: true, PeerIP: "1.2.3.4",
	})
	rec.Record(transport.HTTPLogRecord{
		TS: time.Now().Unix(), RequestID: "fail-1", Scope: "express",
		NodeURI: "socks5://n", Success: false, StatusCode: 500,
	})

	// 关闭收集器会同步排空缓冲，避免依赖 3s flush 周期。
	CloseHTTPLog()

	pg, err := store.History(1, 20, db.HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if pg.Total != 2 {
		t.Fatalf("开关开启时应有 2 条记录, got %d", pg.Total)
	}
	// 时间倒序：fail-1 后写应在前
	if pg.Items[0].RequestID != "fail-1" || pg.Items[0].NodeName != "node-a" || pg.Items[0].NodeURI != "socks5://n" {
		t.Fatalf("node 名解析/顺序不符: %+v", pg.Items[0])
	}
	// 验证成功记录字段
	okRec, found, err := store.ByID(pg.Items[1].ID)
	if err != nil || !found {
		t.Fatalf("ByID: %v %v", found, err)
	}
	if !okRec.TCPReused || okRec.PeerIP != "1.2.3.4" || okRec.HTTPVersion != "HTTP/2" {
		t.Fatalf("网络元数据未保留: %+v", okRec)
	}
}

func TestHTTPLogProbeSeparationRedactAndDiagnosticMaxKB(t *testing.T) {
	t.Cleanup(func() {
		SetHTTPLogEnabled(false)
		SetHTTPLogIncludeProbe(false)
		SetHTTPLogRedactSensitive(true)
		SetFailureDiagnosticMaxKB(64)
	})

	s, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	InitHTTPLog(s)
	SetHTTPLogEnabled(true)
	SetHTTPLogIncludeProbe(false)
	SetHTTPLogRedactSensitive(true)
	SetFailureDiagnosticMaxKB(128)

	if !HTTPLogEnabled() || HTTPLogIncludeProbe() || !HTTPLogRedactSensitive() || FailureDiagnosticMaxKB() != 128 {
		t.Fatalf("getters mismatch: enabled=%v probe=%v redact=%v maxKB=%d",
			HTTPLogEnabled(), HTTPLogIncludeProbe(), HTTPLogRedactSensitive(), FailureDiagnosticMaxKB())
	}

	scoped, ok := HTTPLogRecorder().(interface{ EnabledForScope(string) bool })
	if !ok {
		t.Fatal("HTTPLogRecorder should implement EnabledForScope")
	}
	if !scoped.EnabledForScope("express") || scoped.EnabledForScope("connectivity-probe") || scoped.EnabledForScope("node-speed") {
		t.Fatal("probe scopes should be disabled when httpLogIncludeProbe=false")
	}

	// 兜底检查：即使直接调用 RecordHTTPLog，探活/测速在 includeProbe=false 时也会被丢弃。
	now := time.Now().Unix()
	RecordHTTPLog(transport.HTTPLogRecord{TS: now, RequestID: "probe-skip", Scope: "connectivity-probe", StatusCode: 204, Success: true})
	RecordHTTPLog(transport.HTTPLogRecord{TS: now, RequestID: "speed-skip", Scope: "node-speed", StatusCode: 200, Success: true})
	RecordHTTPLog(transport.HTTPLogRecord{TS: now, RequestID: "express-keep", Scope: "express", StatusCode: 200, Success: true})

	SetHTTPLogIncludeProbe(true)
	if !scoped.EnabledForScope("connectivity-probe") || !scoped.EnabledForScope("node-speed") {
		t.Fatal("probe scopes should be enabled when httpLogIncludeProbe=true")
	}
	RecordHTTPLog(transport.HTTPLogRecord{TS: now + 1, RequestID: "probe-keep", Scope: "connectivity-probe", StatusCode: 204, Success: true})

	SetHTTPLogRedactSensitive(false)
	if HTTPLogRedactSensitive() {
		t.Fatal("SetHTTPLogRedactSensitive(false) not applied")
	}

	CloseHTTPLog()

	pg, err := s.History(1, 20, db.HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if pg.Total != 2 {
		t.Fatalf("expected 2 persisted records (express-keep + probe-keep), got %d: %+v", pg.Total, pg.Items)
	}
}

func TestNonExpressHTTPLogRedactionOnAndOff(t *testing.T) {
	t.Cleanup(func() {
		SetHTTPLogEnabled(false)
		SetHTTPLogIncludeProbe(false)
		SetHTTPLogRedactSensitive(true)
		CloseHTTPLog()
	})

	s, err := db.NewMemoryHTTPLogStore()
	if err != nil {
		t.Fatalf("NewMemoryHTTPLogStore: %v", err)
	}
	defer func() { _ = s.Close() }()

	InitHTTPLog(s)
	SetHTTPLogEnabled(true)
	SetHTTPLogIncludeProbe(true)

	now := time.Now().Unix()
	oauthRec := transport.HTTPLogRecord{
		TS:              now,
		RequestID:       "discord-oauth-redacted",
		Scope:           "other",
		FinalURL:        "https://sub.example.com/oauth?token=url-tok-secret&key=url-key-secret&flag=keep",
		RequestHeaders:  `{"Authorization":["Bearer discord-oauth-bearer-12345"],"Cookie":["sid=cookie-secret"],"X-Goog-Api-Key":["goog-key-secret"],"Content-Type":["application/x-www-form-urlencoded"]}`,
		RequestBody:     "client_id=123456&client_secret=discord-client-secret-xyz&grant_type=refresh_token&refresh_token=discord-rt-secret-999",
		ResponseHeaders: `{"Set-Cookie":["session=resp-cookie-secret"],"Content-Type":["application/json"]}`,
		ResponseBody:    `{"access_token":"discord-at-secret-111","token_type":"Bearer","expires_in":604800,"refresh_token":"discord-rt-secret-222","scope":"identify"}`,
		StatusCode:      200,
		Success:         true,
		Error:           "upstream failed with Bearer error-bearer-777 and client_secret=err-sec-888",
	}
	probeRec := transport.HTTPLogRecord{
		TS:             now + 1,
		RequestID:      "probe-redacted",
		Scope:          "connectivity-probe",
		FinalURL:       "https://probe.example.com/generate_204?key=probe-key-secret&alt=ok",
		RequestHeaders: `{"Authorization":["Bearer probe-bearer-secret"]}`,
		StatusCode:     204,
		Success:        true,
	}

	// 1. 脱敏开启（默认）
	SetHTTPLogRedactSensitive(true)
	RecordHTTPLog(oauthRec)
	RecordHTTPLog(probeRec)

	// 2. 脱敏关闭：同样内容应原样落库
	SetHTTPLogRedactSensitive(false)
	rawRec := oauthRec
	rawRec.TS = now + 2
	rawRec.RequestID = "discord-oauth-raw"
	RecordHTTPLog(rawRec)

	CloseHTTPLog()

	pg, err := s.History(1, 20, db.HTTPLogFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if pg.Total != 3 {
		t.Fatalf("expected 3 records, got %d", pg.Total)
	}
	byID := map[string]db.HTTPLogRecord{}
	for _, it := range pg.Items {
		byID[it.RequestID] = it
	}

	// 校验开启脱敏的 OAuth2 + 订阅记录
	red := byID["discord-oauth-redacted"]
	combinedRed := red.FinalURL + "\n" + red.RequestHeaders + "\n" + red.RequestBody + "\n" + red.ResponseHeaders + "\n" + red.ResponseBody + "\n" + red.Error
	for _, leaked := range []string{
		"url-tok-secret", "url-key-secret", "discord-oauth-bearer-12345",
		"cookie-secret", "goog-key-secret", "discord-client-secret-xyz",
		"discord-rt-secret-999", "resp-cookie-secret", "discord-at-secret-111",
		"discord-rt-secret-222", "error-bearer-777", "err-sec-888",
	} {
		if strings.Contains(combinedRed, leaked) {
			t.Fatalf("脱敏开启时非 express 记录仍泄露敏感值 %q:\n%s", leaked, combinedRed)
		}
	}
	for _, kept := range []string{"flag=keep", "client_id=123456", "grant_type=refresh_token", `"expires_in":604800`, `"scope":"identify"`} {
		if !strings.Contains(combinedRed, kept) {
			t.Fatalf("脱敏开启时普通字段 %q 被误删:\n%s", kept, combinedRed)
		}
	}

	// 校验开启脱敏的探活记录
	pr := byID["probe-redacted"]
	if strings.Contains(pr.FinalURL, "probe-key-secret") || strings.Contains(pr.RequestHeaders, "probe-bearer-secret") {
		t.Fatalf("探活记录未脱敏: url=%s hdr=%s", pr.FinalURL, pr.RequestHeaders)
	}
	if !strings.Contains(pr.FinalURL, "alt=ok") {
		t.Fatalf("探活记录普通 query 被误删: %s", pr.FinalURL)
	}

	// 校验关闭脱敏时原样保留
	raw := byID["discord-oauth-raw"]
	for _, expected := range []string{"url-tok-secret", "discord-oauth-bearer-12345", "discord-client-secret-xyz", "discord-at-secret-111", "discord-rt-secret-222"} {
		combinedRaw := raw.FinalURL + "\n" + raw.RequestHeaders + "\n" + raw.RequestBody + "\n" + raw.ResponseBody
		if !strings.Contains(combinedRaw, expected) {
			t.Fatalf("脱敏关闭时应原样保留 %q:\n%s", expected, combinedRaw)
		}
	}
}
