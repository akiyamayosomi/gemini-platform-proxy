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
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func newTestServerWithStoreAndPublic(
	t *testing.T,
	upstreamHandler http.HandlerFunc,
	mutate func(*config.AppConfig),
) (*Server, *httptest.Server, *db.UsageStore, string) {
	t.Helper()
	priv, _, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	effUpstream := func(w http.ResponseWriter, r *http.Request) {
		if upstreamHandler != nil {
			upstreamHandler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8}}`)
	}
	fx := newTestServerCustomMock(t, effUpstream, func(c *config.AppConfig) {
		c.AdminPassword = "test-admin-pw"
		c.AdminPath = privateTestName
		c.PersonalGatewayEnabled = config.BoolPtr(true)
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.Mode = "proxy"
		c.PublicService.ExpressGatewayEnabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
		c.PublicService.PrivateKey = priv
		c.Express.Enabled = true
		c.Express.Location = "global"
		c.Express.Locations = []string{"global"}
		c.Express.RetryIntervalSeconds = 1
		c.Express.SwitchAfter429 = 1
		c.Express.AttemptWaitTimeoutSeconds = 5
		c.Express.StreamIdleTimeoutSeconds = 5
		c.Express.ResponseIdleTimeoutSeconds = 5
		if mutate != nil {
			mutate(c)
		}
	})

	dbPath := filepath.Join(t.TempDir(), "three-layer.db")
	rawDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	store := db.NewUsageStore(rawDB)

	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("stats.Init: %v", err)
	}
	t.Cleanup(func() { stats.Close() })

	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
		Endpoint: fx.mockUpstream.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "A"}} },
	}, "")

	app := NewServer(ServerDeps{
		Public:       pool,
		PublicDirect: pool,
		VC:           fx.vc,
		Keys:         fx.keys,
		Cfg:          config.GetProvider(),
		Stats:        store,
	})
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)
	return app, ts, store, priv
}

func makeSignedPublicToken(t *testing.T, privKey string, accounts []credentialAccount, discordPass string) string {
	t.Helper()
	pubKey, err := config.DerivePublicServicePublicKey(privKey)
	if err != nil {
		t.Fatal(err)
	}
	token, err := sealCredentialBundleWithDiscordPass(pubKey, accounts, discordPass)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestThreeLayerInterception_DualProtocolAndDenominatorIsolation(t *testing.T) {
	const (
		projMain    = "proj-layer-main"
		projExtra1  = "proj-layer-extra1"
		projExtra2  = "proj-layer-extra2"
		discordUID  = "770011223344556677"
		personalKey = "sk-test-key"
	)

	var (
		upstreamMu    sync.Mutex
		upstreamBlock = make(chan struct{})
		releaseBlock  sync.Once
		upstreamHits  int
	)
	unlockBlock := func() {
		releaseBlock.Do(func() { close(upstreamBlock) })
	}
	t.Cleanup(unlockBlock)

	app, ts, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamHits++
		hit := upstreamHits
		upstreamMu.Unlock()
		if hit == 1 {
			// 第一笔正常请求稍作阻塞，供并发 429 场景触发；随后返回 200 成功。
			select {
			case <-upstreamBlock:
			case <-r.Context().Done():
				return
			}
		}
		if strings.Contains(r.URL.Path, "force-upstream-502") {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `{"error":{"code":502,"status":"UNAVAILABLE","message":"upstream boom"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":6,"totalTokenCount":16}}`)
	}, func(c *config.AppConfig) {
		c.MaxRequestMB = 1
		c.PublicService.DiscordAuth.Enabled = config.BoolPtr(true)
		c.PublicService.DiscordAuth.MaxConcurrentPerUser = config.IntPtr(1)
		c.PublicService.DiscordAuth.MaxProjectsPerUser = config.IntPtr(1)
		c.PublicHistoryFields = &[]string{"record_id", "result", "raw_status", "finish_reason", "error_reason", "status", "username", "model"}
	})

	ctx := context.Background()
	now := time.Now().Unix()
	if _, err := store.UpsertDiscordUserLogin(ctx, db.DiscordUserLoginInput{
		DiscordUserID: discordUID,
		Username:      "layer_tester",
		GlobalName:    "三层测试者",
		VerifiedAt:    now - 60,
		ExpiresAt:     now + 86400,
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	pass, err := app.discordAuth.issuePass(discordUID, 1, config.DefaultDiscordPassEpoch, now, now+86400)
	if err != nil {
		t.Fatalf("issuePass: %v", err)
	}
	pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projMain, Key: "AQ.DummyKeyForPublicTest00001"}}, pass)
	overProjToken := makeSignedPublicToken(t, priv, []credentialAccount{
		{ProjectID: projExtra1, Key: "AQ.DummyKeyForPublicTest00002"},
		{ProjectID: projExtra2, Key: "AQ.DummyKeyForPublicTest00003"},
	}, pass)

	doReq := func(method, path, token, body string) *http.Response {
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp
	}

	// --- A. 发起 1 笔正常请求并在途占位，期间触发 Discord 单用户并发 429 ---
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken,
			`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("normal request status=%d, want 200", resp.StatusCode)
		}
	}()
	// 等待第一笔请求进入上游并占住并发槽
	deadline := time.Now().Add(3 * time.Second)
	for {
		upstreamMu.Lock()
		hits := upstreamHits
		upstreamMu.Unlock()
		if hits >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken,
		`{"contents":[{"role":"user","parts":[{"text":"second"}]}]}`); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("discord concurrent limit status=%d, want 429", resp.StatusCode)
	}
	unlockBlock()
	wg.Wait()

	// --- B. 触发各类已鉴权本地业务拦截（公共双协议 + Discord 项目数超限）---
	// 1. Discord 项目数超限 403
	if resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro:generateContent", overProjToken,
		`{"contents":[{"role":"user","parts":[{"text":"over-projects"}]}]}`); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("discord project limit status=%d, want 403", resp.StatusCode)
	}
	// 2. Gemini 读体非法 JSON 400
	if resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken, `{bad json`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("gemini bad json status=%d, want 400", resp.StatusCode)
	}
	// 3. Gemini 请求体超限 413（MaxRequestMB=1）
	oversized := `{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("a", (1<<20)+1024) + `"}]}]}`
	if resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro:generateContent", pubToken, oversized); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("gemini 413 status=%d, want 413", resp.StatusCode)
	}
	// 4. Gemini /express/no 变体不支持 400
	if resp := doReq(http.MethodPost, "/express/no/v1beta/models/gemini-2.5-pro-抗截断:generateContent", pubToken,
		`{"contents":[{"role":"user","parts":[{"text":"variant"}]}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("gemini variant reject status=%d, want 400", resp.StatusCode)
	}
	// 5. Gemini -搜索 + 自定义工具策略拒收 400
	if resp := doReq(http.MethodPost, "/express/yes/v1beta/models/gemini-2.5-pro-搜索:generateContent", pubToken,
		`{"contents":[{"role":"user","parts":[{"text":"tool"}]}],"tools":[{"functionDeclarations":[{"name":"fn1"}]}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("gemini search tool conflict status=%d, want 400", resp.StatusCode)
	}
	// 6. OpenAI 读体非法 JSON 400
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken, `{not json`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai bad json status=%d, want 400", resp.StatusCode)
	}
	// 7. OpenAI 请求体超限 413
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken, oversized); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("openai 413 status=%d, want 413", resp.StatusCode)
	}
	// 8. OpenAI 缺 model 字段 400
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken, `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai missing model status=%d, want 400", resp.StatusCode)
	}
	// 9. OpenAI 图片模型流式拦截 400
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken,
		`{"model":"gemini-2.5-flash-image-preview","stream":true,"messages":[{"role":"user","content":"draw"}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai image stream status=%d, want 400", resp.StatusCode)
	}
	// 10. OpenAI 图片尺寸错误 400
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken,
		`{"model":"gemini-2.5-flash-image-preview","stream":false,"size":"invalid-size","messages":[{"role":"user","content":"draw"}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai image bad size status=%d, want 400", resp.StatusCode)
	}
	// 11. OpenAI 非文本模型拦截 400
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken,
		`{"model":"gemini-3.1-flash-tts-preview","messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai non-text status=%d, want 400", resp.StatusCode)
	}
	// 12. OpenAI OpenAIChatToGemini 失败 400（空 messages）
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken,
		`{"model":"gemini-2.5-pro","messages":[]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai empty messages status=%d, want 400", resp.StatusCode)
	}
	// 13. OpenAI 工具策略拒收 400（-搜索 + 自定义工具）
	if resp := doReq(http.MethodPost, "/express/yes/v1/chat/completions", pubToken,
		`{"model":"gemini-2.5-pro-搜索","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f1"}}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("openai search conflict status=%d, want 400", resp.StatusCode)
	}
	// 14. 个人服务入口已鉴权变体不支持 400（PersonalDirect=true, LocalIntercept=true，不计入公开统计）
	if resp := doReq(http.MethodPost, "/v1beta/models/gemini-2.5-flash-image-preview-抗截断:generateContent", personalKey,
		`{"contents":[{"role":"user","parts":[{"text":"p"}]}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("personal variant reject status=%d, want 400", resp.StatusCode)
	}

	// 15. 再补写入一条含敏感片段的 LocalIntercept 记录和一条 499 取消记录以验证脱敏与双态分母
	stats.Record(db.UsageRecord{
		TS:             time.Now().Unix(),
		ReqID:          "999988887777666655554444",
		Model:          "gemini-2.5-pro",
		UseID:          projMain,
		DiscordUserID:  discordUID,
		Success:        false,
		LocalIntercept: true,
		StatusCode:     400,
		ErrorReason:    `本地拦截 IP 198.51.100.77 key=AQ.SecretLeakShouldBeMasked00001 {"secret_body":"this is a very long raw request body payload that must be stripped"}`,
	})
	stats.Record(db.UsageRecord{
		TS:            time.Now().Unix(),
		ReqID:         "999988887777666655554445",
		Model:         "gemini-2.5-pro",
		UseID:         projMain,
		DiscordUserID: discordUID,
		Success:       false,
		StatusCode:    499,
		ErrorReason:   "client canceled request",
	})

	// 刷新异步写盘缓冲
	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("re-init stats: %v", err)
	}
	if err := app.gatewayBlocks.Flush(ctx); err != nil {
		t.Fatalf("Flush gatewayBlocks: %v", err)
	}

	// 验证门外拦截表绝不含上述已鉴权拦截记录
	gbRes, err := store.ListGatewayBlockEvents(ctx, db.GatewayBlockQuery{IncludeNoise: true, Limit: 100})
	if err != nil {
		t.Fatalf("ListGatewayBlockEvents: %v", err)
	}
	if gbRes.Total != 0 {
		t.Fatalf("已鉴权本地拦截不应写入 gateway_block_events，实得 %d 条: %+v", gbRes.Total, gbRes.Items)
	}

	// 验证 usage_log 中准确记录了全部拦截条目
	page, err := store.History(1, 50)
	if err != nil {
		t.Fatalf("store.History: %v", err)
	}
	const wantPublicIntercepted = 15 // 并发429 + 项目403 + 12次双协议400/413 + 1条手工LocalIntercept
	publicInterceptedCount := 0
	personalInterceptedCount := 0
	normalUpstreamCount := 0
	for _, it := range page.Items {
		if it.LocalIntercept {
			if it.Success {
				t.Fatalf("LocalIntercept 记录必须 Success=false: %+v", it)
			}
			if it.PersonalDirect {
				personalInterceptedCount++
			} else {
				publicInterceptedCount++
			}
		} else {
			normalUpstreamCount++
		}
	}
	if publicInterceptedCount != wantPublicIntercepted {
		t.Fatalf("public local_intercept count=%d, want %d (total history=%d)", publicInterceptedCount, wantPublicIntercepted, len(page.Items))
	}
	if personalInterceptedCount != 1 {
		t.Fatalf("personal local_intercept count=%d, want 1", personalInterceptedCount)
	}
	if normalUpstreamCount != 2 { // 1 成功 + 1 取消 499
		t.Fatalf("normal upstream count=%d, want 2", normalUpstreamCount)
	}

	// 验证 /status/data 口径：success_rate_include_canceled、intercepted 隔离、hourly canceled、明细「请求非法」与脱敏
	app.status.invalidateAll()
	var statusData struct {
		SuccessRateIncludeCanceled bool      `json:"success_rate_include_canceled"`
		Run                        publicRun `json:"run"`
		RunToday                   publicRun `json:"run_today"`
		Hourly                     struct {
			Buckets []db.PublicHourlySuccessPoint `json:"buckets"`
		} `json:"hourly_success_72h"`
		History []map[string]any `json:"history"`
	}
	rawStatus := app.publicStatusPageJSON(false, 1, 50)
	if strings.Contains(string(rawStatus), "本地拦截") {
		t.Fatalf("/status/data 严禁出现「本地拦截」文案: %s", string(rawStatus))
	}
	if strings.Contains(string(rawStatus), "SecretLeakShouldBeMasked") ||
		strings.Contains(string(rawStatus), "198.51.100.77") ||
		strings.Contains(string(rawStatus), "very long raw request body") {
		t.Fatalf("/status/data 公开明细存在敏感信息泄漏: %s", string(rawStatus))
	}
	if err := json.Unmarshal(rawStatus, &statusData); err != nil {
		t.Fatalf("unmarshal /status/data: %v", err)
	}
	if !statusData.SuccessRateIncludeCanceled {
		t.Fatal("success_rate_include_canceled 默认应为 true")
	}
	// Requests 只含 1 成功 + 1 取消 499 = 2，不含 15 条 LocalIntercept！
	if statusData.RunToday.Requests != 2 || statusData.RunToday.Success != 1 || statusData.RunToday.Canceled != 1 || statusData.RunToday.Intercepted != wantPublicIntercepted {
		t.Fatalf("run_today 口径异常: %+v", statusData.RunToday)
	}
	var hourlyReqs, hourlyCanceled int64
	for _, b := range statusData.Hourly.Buckets {
		hourlyReqs += b.Requests
		hourlyCanceled += b.Canceled
	}
	if hourlyReqs != 2 || hourlyCanceled != 1 {
		t.Fatalf("hourly_success_72h 口径异常: reqs=%d canceled=%d", hourlyReqs, hourlyCanceled)
	}
	foundInterceptRow := false
	for _, row := range statusData.History {
		if li, _ := row["local_intercept"].(bool); li {
			foundInterceptRow = true
			if row["result"] != "请求非法" || row["raw_status"] != "请求非法 (｀д´)" {
				t.Fatalf("公开明细 local_intercept 文案异常: result=%v raw_status=%v", row["result"], row["raw_status"])
			}
			fr, _ := row["finish_reason"].(map[string]any)
			if fr == nil || fr["label"] != "请求非法" || !strings.HasPrefix(fmt.Sprint(fr["detail"]), "HTTP ") {
				t.Fatalf("公开明细 finish_reason 应为「请求非法」及标准三段式, got %+v", row["finish_reason"])
			}
		}
	}
	if !foundInterceptRow {
		t.Fatal("/status/data 公开明细应保留 local_intercept=true 行")
	}

	// 验证 /status/personal 返回 success_rate_include_canceled、summary.intercepted 及 models[*].canceled / intercepted
	reqPers := httptest.NewRequest(http.MethodPost, "/status/personal", strings.NewReader(`{"queries":["`+projMain+`"],"range":"today","page":1,"limit":20}`))
	reqPers.Header.Set("Content-Type", "application/json")
	wPers := httptest.NewRecorder()
	app.handlePublicPersonalStatus(wPers, reqPers)
	if wPers.Code != http.StatusOK {
		t.Fatalf("/status/personal status=%d body=%s", wPers.Code, wPers.Body.String())
	}
	if strings.Contains(wPers.Body.String(), "本地拦截") {
		t.Fatalf("/status/personal 严禁出现「本地拦截」: %s", wPers.Body.String())
	}
	var persData struct {
		Found                      bool                     `json:"found"`
		SuccessRateIncludeCanceled bool                     `json:"success_rate_include_canceled"`
		Summary                    db.PublicPersonalSummary `json:"summary"`
	}
	if err := json.Unmarshal(wPers.Body.Bytes(), &persData); err != nil {
		t.Fatalf("unmarshal /status/personal: %v", err)
	}
	if !persData.Found || !persData.SuccessRateIncludeCanceled {
		t.Fatalf("personal header mismatch: %+v", persData)
	}
	// projMain 下的 14 条拦截（overProjToken 是 projExtra1），正常请求 2 条（1 成功 + 1 取消）
	if persData.Summary.Requests != 2 || persData.Summary.Success != 1 || persData.Summary.Canceled != 1 || persData.Summary.Intercepted != 14 {
		t.Fatalf("personal summary mismatch: %+v", persData.Summary)
	}
	var foundProModel bool
	for _, m := range persData.Summary.Models {
		if m.Model == "gemini-2.5-pro" {
			foundProModel = true
			if m.Requests != 2 || m.Success != 1 || m.Canceled != 1 || m.Intercepted < 1 {
				t.Fatalf("personal model stats mismatch: %+v", m)
			}
		}
	}
	if !foundProModel {
		t.Fatalf("personal models missing gemini-2.5-pro: %+v", persData.Summary.Models)
	}
}

func TestGatewayBlocks_AllCategoriesFoldFilterAndClear(t *testing.T) {
	if _, ok := adminRoutes["/gateway-blocks"]; !ok {
		t.Fatal("adminRoutes 缺少 /gateway-blocks 路由注册")
	}

	var blockCh = make(chan struct{})
	var closeOnce sync.Once
	unlock := func() { closeOnce.Do(func() { close(blockCh) }) }
	t.Cleanup(unlock)

	const personalKey = "sk-test-key"
	app, ts, store, priv := newTestServerWithStoreAndPublic(t, func(w http.ResponseWriter, r *http.Request) {
		<-blockCh
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}, func(c *config.AppConfig) {
		c.MaxConcurrent = 1
		c.PublicService.DiscordAuth.Enabled = config.BoolPtr(true)
	})

	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	var clockMu sync.Mutex
	curTime := now
	app.gatewayBlocks.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}

	// 准备一条黑名单规则（203.0.113.99）
	const blacklistedIP = "203.0.113.99"
	if _, err := store.UpsertIPBlacklist(ctx, blacklistedIP, "门外拦截单测拉黑", 0, now.Unix()); err != nil {
		t.Fatalf("UpsertIPBlacklist: %v", err)
	}
	if err := app.ipBlacklist.Reload(ctx); err != nil {
		t.Fatalf("ipBlacklist.Reload: %v", err)
	}

	send := func(method, path, ip, authHeader, body string) int {
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if ip != "" {
			req.Header.Set("X-Real-IP", ip)
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// 1. ip_blacklist (403)
	if st := send(http.MethodGet, "/status", blacklistedIP, "", ""); st != http.StatusForbidden {
		t.Fatalf("ip_blacklist status=%d, want 403", st)
	}

	// 2. probe (403)
	if st := send(http.MethodGet, "/v1/dashboard/billing/subscription", "198.51.100.10", "", ""); st != http.StatusForbidden {
		t.Fatalf("probe status=%d, want 403", st)
	}

	// 3. auth（401/403，且夹带真实样貌密钥/查询参数验证脱敏）
	if st := send(http.MethodPost, "/express/yes/v1/chat/completions?key=AIzaSySuperSecretKeyValue1234567890", "198.51.100.11", "Bearer sk-leak-secret-1234567890", `{"secret":"do-not-store"}`); st != http.StatusForbidden && st != http.StatusUnauthorized && st != http.StatusBadRequest {
		t.Fatalf("auth cross-scope status=%d", st)
	}
	if st := send(http.MethodPost, "/v1/chat/completions", "198.51.100.11", "Bearer sk-wrong-secret-abcdef123456", `{"raw":"never-persist"}`); st != http.StatusUnauthorized {
		t.Fatalf("personal bad key status=%d, want 401", st)
	}

	// 4. discord（缺通行证 401）
	noPassToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: "proj-nopass", Key: "AQ.DummyKey00001"}}, "")
	if st := send(http.MethodPost, "/express/yes/v1/chat/completions", "198.51.100.12", "Bearer "+noPassToken, `{}`); st != http.StatusUnauthorized {
		t.Fatalf("discord missing pass status=%d, want 401", st)
	}

	// 5. noise（404 连续命中 3 次验证 60s 折叠 + 405）
	for i := 0; i < 3; i++ {
		if st := send(http.MethodGet, "/favicon.ico", "198.51.100.13", "", ""); st != http.StatusNotFound {
			t.Fatalf("noise 404 #%d status=%d, want 404", i, st)
		}
	}
	if st := send(http.MethodPost, "/healthz", "198.51.100.13", "", ""); st != http.StatusMethodNotAllowed {
		t.Fatalf("noise 405 status=%d, want 405", st)
	}

	// 推进时钟 61s 后再发一次 /favicon.ico，验证拆分为新一条而非折叠
	clockMu.Lock()
	curTime = curTime.Add(61 * time.Second)
	clockMu.Unlock()
	if st := send(http.MethodGet, "/favicon.ico", "198.51.100.13", "", ""); st != http.StatusNotFound {
		t.Fatalf("noise 404 after 61s status=%d, want 404", st)
	}

	// 6. rate_limit（占满全局并发 max_concurrent=1 后第二路等待 2s 返回 429）
	// 使用直接调 middleware 避免测试等待 2s 外加真实上游依赖，或者真实发两路并发请求。
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = send(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", "198.51.100.14", "Bearer "+personalKey,
			`{"contents":[{"role":"user","parts":[{"text":"hold"}]}]}`)
	}()
	time.Sleep(60 * time.Millisecond)
	if st := send(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", "198.51.100.15", "Bearer "+personalKey,
		`{"contents":[{"role":"user","parts":[{"text":"overflow"}]}]}`); st != http.StatusTooManyRequests {
		t.Fatalf("global rate_limit status=%d, want 429", st)
	}
	unlock()
	wg.Wait()

	if err := app.gatewayBlocks.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// 确认门外拦截（除占并发槽那 1 条已鉴权测试请求外）均不污染 usage_log
	hist, err := store.History(1, 50)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	for _, item := range hist.Items {
		if item.ClientIP == blacklistedIP || item.ClientIP == "198.51.100.10" || item.ClientIP == "198.51.100.11" ||
			item.ClientIP == "198.51.100.12" || item.ClientIP == "198.51.100.13" || item.ClientIP == "198.51.100.15" {
			t.Fatalf("门外拦截不应落入 usage_log: %+v", item)
		}
	}

	// 通过管理接口查询（默认 include_noise=0）
	callAdmin := func(method, rawURL string) (int, map[string]any, string) {
		r := httptest.NewRequest(method, rawURL, nil)
		w := httptest.NewRecorder()
		if method == http.MethodDelete {
			app.admin.adminClearGatewayBlocks(w, r)
		} else {
			app.admin.adminGetGatewayBlocks(w, r)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}

	code, body, raw := callAdmin(http.MethodGet, "/api/admin/gateway-blocks")
	if code != http.StatusOK {
		t.Fatalf("GET gateway-blocks status=%d raw=%s", code, raw)
	}
	// 严禁落库原始密钥与请求体明文
	if strings.Contains(raw, "AIzaSySuperSecret") || strings.Contains(raw, "sk-wrong-secret") ||
		strings.Contains(raw, "do-not-store") || strings.Contains(raw, "never-persist") {
		t.Fatalf("gateway-blocks 泄露了敏感密钥或请求体明文: %s", raw)
	}
	counts := body["counts"].(map[string]any)
	if counts["ip_blacklist"] != float64(1) || counts["probe"] != float64(1) ||
		counts["discord"] != float64(1) || counts["rate_limit"] != float64(1) ||
		counts["auth"].(float64) < 2 || counts["noise"] != float64(3) {
		t.Fatalf("counts 异常: %+v", counts)
	}
	// 默认 include_noise=0，返回列表不含 noise
	items := body["items"].([]any)
	foundBlockedIPFlag := false
	for _, elem := range items {
		m := elem.(map[string]any)
		if m["category"] == "noise" {
			t.Fatalf("默认 include_noise=0 不应返回 noise 条目: %+v", m)
		}
		if m["client_ip"] == blacklistedIP && m["ip_blocked"] == true {
			foundBlockedIPFlag = true
		}
	}
	if !foundBlockedIPFlag {
		t.Fatalf("ip_blacklist 条目应附带 ip_blocked=true: %+v", items)
	}

	// 查询 category=noise 验证 60s 折叠（第一条 hit_count=3，61s 后新一条 hit_count=1，加 405 共 3 条）
	codeN, bodyN, rawN := callAdmin(http.MethodGet, "/api/admin/gateway-blocks?category=noise")
	if codeN != http.StatusOK || bodyN["total"] != float64(3) {
		t.Fatalf("noise query mismatch: code=%d raw=%s", codeN, rawN)
	}
	foundFolded3 := false
	for _, elem := range bodyN["items"].([]any) {
		m := elem.(map[string]any)
		if m["path"] == "/favicon.ico" && m["hit_count"] == float64(3) {
			foundFolded3 = true
		}
	}
	if !foundFolded3 {
		t.Fatalf("60s 折叠窗口未正确合并 hit_count=3: %s", rawN)
	}

	// 按分类清空 noise，高价值分类保留
	codeDel1, bodyDel1, rawDel1 := callAdmin(http.MethodDelete, "/api/admin/gateway-blocks?category=noise")
	if codeDel1 != http.StatusOK || bodyDel1["deleted"] != float64(3) {
		t.Fatalf("delete noise failed: code=%d raw=%s", codeDel1, rawDel1)
	}
	_, bodyAfterNoiseDel, _ := callAdmin(http.MethodGet, "/api/admin/gateway-blocks?include_noise=1")
	if bodyAfterNoiseDel["counts"].(map[string]any)["noise"] != float64(0) ||
		bodyAfterNoiseDel["counts"].(map[string]any)["probe"] != float64(1) {
		t.Fatalf("按分类清空 noise 后计数异常: %+v", bodyAfterNoiseDel["counts"])
	}

	// 全部清空
	codeDelAll, _, rawDelAll := callAdmin(http.MethodDelete, "/api/admin/gateway-blocks")
	if codeDelAll != http.StatusOK {
		t.Fatalf("delete all failed: code=%d raw=%s", codeDelAll, rawDelAll)
	}
	_, bodyEmpty, _ := callAdmin(http.MethodGet, "/api/admin/gateway-blocks?include_noise=1")
	if bodyEmpty["total"] != float64(0) {
		t.Fatalf("全部清空后 total 应为 0, got %+v", bodyEmpty)
	}

	// 非法分类返回 400
	if badCode, _, _ := callAdmin(http.MethodGet, "/api/admin/gateway-blocks?category=invalid"); badCode != http.StatusBadRequest {
		t.Fatalf("invalid category GET status=%d, want 400", badCode)
	}
	if badCode, _, _ := callAdmin(http.MethodDelete, "/api/admin/gateway-blocks?category=invalid"); badCode != http.StatusBadRequest {
		t.Fatalf("invalid category DELETE status=%d, want 400", badCode)
	}
}

func TestAdminExpressExitPolicyAndSuccessRateToggle(t *testing.T) {
	app, ts, _, _ := newTestServerWithStoreAndPublic(t, nil, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	cookie := issueAdminToken()

	// --- 1. Express 5 项新调度字段 GET/PUT 校验与持久化 ---
	reqAdmin := func(method, apiPath, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/admin"+apiPath, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
		w := httptest.NewRecorder()
		app.admin.handleAdminAPI(w, r)
		return w
	}

	// GET 验证 5 项默认值
	wGet := reqAdmin(http.MethodGet, "/express/settings", "")
	var getEx map[string]any
	_ = json.Unmarshal(wGet.Body.Bytes(), &getEx)
	exSettings := getEx["settings"].(map[string]any)
	if exSettings["exit_exploration_interval"] != float64(config.DefaultExpressExitExplorationInterval) ||
		exSettings["exit_success_window_hours"] != float64(config.DefaultExpressExitSuccessWindowHours) ||
		exSettings["exit_rank2_threshold"] != float64(config.DefaultExpressExitRank2Threshold) ||
		exSettings["exit_rank3_threshold"] != float64(config.DefaultExpressExitRank3Threshold) ||
		exSettings["exit_allow_borrow_cooling"] != config.DefaultExpressExitAllowBorrowCooling {
		t.Fatalf("Express 5 项默认值异常: %+v", exSettings)
	}

	// PUT 非法越界与交叉违约全部返回 400
	badPayloads := []string{
		`{"exit_exploration_interval":-1}`,
		`{"exit_exploration_interval":1001}`,
		`{"exit_success_window_hours":0}`,
		`{"exit_success_window_hours":721}`,
		`{"exit_rank2_threshold":0}`,
		`{"exit_rank2_threshold":1001}`,
		`{"exit_rank3_threshold":0}`,
		`{"exit_rank3_threshold":10001}`,
		`{"exit_rank2_threshold":12,"exit_rank3_threshold":10}`,
		`{"exit_rank2_threshold":15}`, // 当前 rank3=10 < 15，应拒绝
		`{"exit_rank3_threshold":2}`,  // 当前 rank2=3 > 2，应拒绝
		`{"exit_allow_borrow_cooling":"false"}`,
	}
	for _, payload := range badPayloads {
		w := reqAdmin(http.MethodPut, "/express/settings", payload)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 Express 调度配置 %s 应返回 400，实得 %d (%s)", payload, w.Code, w.Body.String())
		}
	}

	// PUT 合法边界值并持久化
	wPut := reqAdmin(http.MethodPut, "/express/settings", `{
		"exit_exploration_interval": 0,
		"exit_success_window_hours": 720,
		"exit_rank2_threshold": 5,
		"exit_rank3_threshold": 5,
		"exit_allow_borrow_cooling": false
	}`)
	if wPut.Code != http.StatusOK {
		t.Fatalf("合法 Express 调度配置保存失败: %d (%s)", wPut.Code, wPut.Body.String())
	}
	config.InvalidateCache()
	savedEx := config.GetProvider().ExpressSettings()
	r2, r3 := savedEx.ExitRankThresholds()
	if savedEx.ExitExplorationIntervalVal() != 0 || savedEx.ExitSuccessWindowHoursVal() != 720 ||
		r2 != 5 || r3 != 5 || savedEx.ExitAllowBorrowCoolingVal() != false {
		t.Fatalf("Express 5 项持久化值异常: interval=%d win=%d r2=%d r3=%d borrow=%v",
			savedEx.ExitExplorationIntervalVal(), savedEx.ExitSuccessWindowHoursVal(), r2, r3, savedEx.ExitAllowBorrowCoolingVal())
	}

	// --- 2. public_service.status_success_rate_include_canceled 校验、保存与 /status 缓存立即失效 ---
	fetchStatusFlag := func() bool {
		resp, err := http.Get(ts.URL + "/status/data")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var data map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		v, ok := data["success_rate_include_canceled"].(bool)
		if !ok {
			t.Fatalf("/status/data 缺少布尔字段 success_rate_include_canceled: %+v", data)
		}
		return v
	}
	fetchPersonalFlag := func() bool {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/status/personal", strings.NewReader(`{"queries":["any-proj"],"range":"today"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var data map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		v, ok := data["success_rate_include_canceled"].(bool)
		if !ok {
			t.Fatalf("/status/personal 缺少布尔字段 success_rate_include_canceled: %+v", data)
		}
		return v
	}

	if !fetchStatusFlag() || !fetchPersonalFlag() {
		t.Fatal("默认 success_rate_include_canceled 应为 true")
	}

	// 校验非布尔值返回 400
	wBadSetting := reqAdmin(http.MethodPut, "/settings", `{"settings":{"public_service":{"status_success_rate_include_canceled":"false"}}}`)
	if wBadSetting.Code != http.StatusBadRequest {
		t.Fatalf("非布尔 status_success_rate_include_canceled 应返回 400，实得 %d", wBadSetting.Code)
	}

	// PUT 设为 false，绝不手动调 invalidate，直接断言 /status/data 与 /status/personal 立即返回 false！
	wOkPut := reqAdmin(http.MethodPut, "/settings", `{"settings":{"public_service":{"status_success_rate_include_canceled":false}}}`)
	if wOkPut.Code != http.StatusOK {
		t.Fatalf("保存 status_success_rate_include_canceled=false 失败: %d (%s)", wOkPut.Code, wOkPut.Body.String())
	}
	if fetchStatusFlag() {
		t.Fatal("保存后 /status/data 缓存未立即失效，仍返回 true")
	}
	if fetchPersonalFlag() {
		t.Fatal("保存后 /status/personal 未立即返回 false")
	}

	// GET /api/admin/settings 验证回读为 false
	wGetSettings := reqAdmin(http.MethodGet, "/settings", "")
	var settingsBody map[string]any
	_ = json.Unmarshal(wGetSettings.Body.Bytes(), &settingsBody)
	psView := settingsBody["settings"].(map[string]any)["public_service"].(map[string]any)
	if psView["status_success_rate_include_canceled"] != false {
		t.Fatalf("GET /api/admin/settings public_service.status_success_rate_include_canceled=%v, want false", psView["status_success_rate_include_canceled"])
	}

	// 点分写法切回 true 验证同样立即生效
	wOkPut2 := reqAdmin(http.MethodPut, "/settings", `{"settings":{"public_service.status_success_rate_include_canceled":true}}`)
	if wOkPut2.Code != http.StatusOK {
		t.Fatalf("点分写法保存失败: %d (%s)", wOkPut2.Code, wOkPut2.Body.String())
	}
	if !fetchStatusFlag() || !fetchPersonalFlag() {
		t.Fatal("切回 true 后 /status 缓存未立即失效")
	}

	_ = url.Values{}
	if app.status == nil {
		t.Fatal("server status cache nil")
	}
}

func TestPublicStatusActiveRow_LocalInterceptRenderingAndSanitization(t *testing.T) {
	const (
		projBadJSON = "proj-active-badjson"
		projLeak    = "proj-active-leak"
	)
	app, ts, store, priv := newTestServerWithStoreAndPublic(t, nil, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
		c.PublicActiveFields = &[]string{"id", "state", "raw_status", "finish_reason", "http_status", "username", "model"}
		c.PublicHistoryFields = &[]string{"record_id", "result", "raw_status", "finish_reason", "error_reason", "status", "username", "model"}
	})
	pubToken := makeSignedPublicToken(t, priv, []credentialAccount{{ProjectID: projBadJSON, Key: "AQ.DummyKeyForActiveTest00001"}}, "")

	// 1. 经真实公开 Gemini 入口触发读体非法 JSON 400（handleGeminiGenerate 先调用 startTrackedReq，
	// 读体失败后写入 LocalIntercept=true 并以 Status="请求非法" 进入 publicCompleted 活跃保留区）。
	reqBad, err := http.NewRequest(http.MethodPost, ts.URL+"/express/yes/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(`{invalid json`))
	if err != nil {
		t.Fatal(err)
	}
	reqBad.Header.Set("Authorization", "Bearer "+pubToken)
	reqBad.Header.Set("Content-Type", "application/json")
	respBad, err := http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, respBad.Body)
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("gemini bad json status=%d, want 400", respBad.StatusCode)
	}

	// 2. 注入另一项目的含敏感信息（密钥、公网 IP、长 JSON 片段、「本地拦截」字样）的 LocalIntercept 完成态活跃记录，
	// 校验 active 区与 history 区的二次脱敏与「请求非法」一致性。
	const leakReqID = "deadbeefcafebabe00112233"
	stats.StartReq(leakReqID, "gemini-2.5-pro", projLeak, "public-arena", false)
	stats.Record(db.UsageRecord{
		TS:             time.Now().Unix(),
		ReqID:          leakReqID,
		Model:          "gemini-2.5-pro",
		UseID:          projLeak,
		Success:        false,
		LocalIntercept: true,
		StatusCode:     400,
		ErrorReason:    `本地拦截 IP 198.51.100.55 key=AQ.ActiveLeakSecretShouldBeMasked00001 {"secret_payload":"this is an oversized request body segment that must not leak"}`,
	})
	stats.StopReq(leakReqID)

	// 刷库确保 history 亦立即可查（但不调用 stats.Close 以保留内存 publicCompleted 活跃区）。
	app.status.invalidateAll()
	rawActiveOnly := app.publicStatusPageJSON(true, 1, 20)
	rawFull := app.publicStatusPageJSON(false, 1, 20)

	for label, raw := range map[string][]byte{"part=active": rawActiveOnly, "full": rawFull} {
		text := string(raw)
		if strings.Contains(text, "本地拦截") {
			t.Fatalf("%s 严禁出现「本地拦截」文案: %s", label, text)
		}
		if strings.Contains(text, "ActiveLeakSecretShouldBeMasked") ||
			strings.Contains(text, "198.51.100.55") ||
			strings.Contains(text, "oversized request body segment") {
			t.Fatalf("%s 活跃区泄露了敏感密钥/IP/请求体片段: %s", label, text)
		}
		var parsed struct {
			Active []map[string]any `json:"active"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("%s unmarshal: %v", label, err)
		}
		seenBadJSON, seenLeak := false, false
		for _, row := range parsed.Active {
			if row["username"] != projBadJSON && row["username"] != projLeak {
				continue
			}
			if row["username"] == projBadJSON {
				seenBadJSON = true
			}
			if row["username"] == projLeak {
				seenLeak = true
			}
			if li, _ := row["local_intercept"].(bool); !li {
				t.Fatalf("%s active 行缺少 local_intercept=true: %+v", label, row)
			}
			if row["state"] != "请求非法 (｀д´)" || row["raw_status"] != "请求非法 (｀д´)" {
				t.Fatalf("%s active 行状态文案应为「请求非法 (｀д´)」，实得 state=%v raw_status=%v", label, row["state"], row["raw_status"])
			}
			fr, _ := row["finish_reason"].(map[string]any)
			if fr == nil || fr["label"] != "请求非法" || !strings.HasPrefix(fmt.Sprint(fr["detail"]), "HTTP ") {
				t.Fatalf("%s active 行 finish_reason 应为「请求非法」及标准三段式，实得 %+v", label, row["finish_reason"])
			}
		}
		if !seenBadJSON || !seenLeak {
			t.Fatalf("%s 未命中全部 2 条活跃拦截记录 (badJSON=%v leak=%v): %+v", label, seenBadJSON, seenLeak, parsed.Active)
		}
	}

	// 验证 /status/personal 返回的 active 列表同样渲染为「请求非法」且脱敏干净。
	reqPers := httptest.NewRequest(http.MethodPost, "/status/personal", strings.NewReader(`{"queries":["`+projBadJSON+`","`+projLeak+`"],"range":"today","page":1,"limit":20}`))
	reqPers.Header.Set("Content-Type", "application/json")
	wPers := httptest.NewRecorder()
	app.handlePublicPersonalStatus(wPers, reqPers)
	if wPers.Code != http.StatusOK {
		t.Fatalf("/status/personal status=%d body=%s", wPers.Code, wPers.Body.String())
	}
	persText := wPers.Body.String()
	if strings.Contains(persText, "本地拦截") || strings.Contains(persText, "ActiveLeakSecretShouldBeMasked") || strings.Contains(persText, "198.51.100.55") {
		t.Fatalf("/status/personal 活跃区存在文案违规或敏感信息泄露: %s", persText)
	}
	var persParsed struct {
		Active []map[string]any `json:"active"`
	}
	if err := json.Unmarshal(wPers.Body.Bytes(), &persParsed); err != nil {
		t.Fatalf("unmarshal personal active: %v", err)
	}
	if len(persParsed.Active) != 2 {
		t.Fatalf("/status/personal 活跃区应含 2 条「请求非法」记录，实得 %d: %s", len(persParsed.Active), persText)
	}
	for _, row := range persParsed.Active {
		if li, _ := row["local_intercept"].(bool); !li || row["state"] != "请求非法 (｀д´)" || row["raw_status"] != "请求非法 (｀д´)" {
			t.Fatalf("/status/personal active 行渲染异常: %+v", row)
		}
		fr, _ := row["finish_reason"].(map[string]any)
		if fr == nil || fr["label"] != "请求非法" || !strings.HasPrefix(fmt.Sprint(fr["detail"]), "HTTP ") {
			t.Fatalf("/status/personal active finish_reason 应为「请求非法」及标准三段式，实得 %+v", row["finish_reason"])
		}
	}

	// 关闭刷新统计写库后，确认 history 中同样一致落库并保持「请求非法」脱敏。
	stats.Close()
	if err := stats.Init(store); err != nil {
		t.Fatalf("re-init stats: %v", err)
	}
	app.status.invalidateAll()
	rawHist := app.publicStatusPageJSON(false, 1, 20)
	if strings.Contains(string(rawHist), "本地拦截") || strings.Contains(string(rawHist), "ActiveLeakSecretShouldBeMasked") || strings.Contains(string(rawHist), "198.51.100.55") {
		t.Fatalf("history 存在文案违规或敏感信息泄露: %s", string(rawHist))
	}
	var histParsed struct {
		History []map[string]any `json:"history"`
	}
	if err := json.Unmarshal(rawHist, &histParsed); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if len(histParsed.History) < 2 {
		t.Fatalf("history 应含 2 条拦截记录，实得 %d", len(histParsed.History))
	}
	for _, row := range histParsed.History {
		if li, _ := row["local_intercept"].(bool); !li || row["result"] != "请求非法" || row["raw_status"] != "请求非法 (｀д´)" {
			t.Fatalf("history 行状态异常: %+v", row)
		}
		fr, _ := row["finish_reason"].(map[string]any)
		if fr == nil || fr["label"] != "请求非法" || !strings.HasPrefix(fmt.Sprint(fr["detail"]), "HTTP ") {
			t.Fatalf("history finish_reason 应为「请求非法」及标准三段式，实得 %+v", row["finish_reason"])
		}
	}
}
