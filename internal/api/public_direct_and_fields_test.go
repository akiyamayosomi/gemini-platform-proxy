package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type forbiddenProxyDialer struct {
	transport.ProxyDialer
	called atomic.Int32
}

func (d *forbiddenProxyDialer) CreateDialer(string, string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	d.called.Add(1)
	return nil, nil, fmt.Errorf("proxy dialer must not be invoked in direct mode")
}

func TestPublicServiceDirectModeHotSwitchAndNicknameProbe(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		_, _ = io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"direct-ok\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5,\"totalTokenCount\":15}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":2,"totalTokenCount":10}}`)
	}))
	defer upstream.Close()

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.Mode = "proxy"
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
		c.PublicService.NicknameBindingEnabled = config.BoolPtr(true)
		c.ExpressRaceMode = "proxy"
		c.Express.Enabled = true
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "direct-mode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()
	stats.SetPublicTrackingEnabled(true)

	badDialer := &forbiddenProxyDialer{}
	// 零代理节点：Nodes 返回空切片。
	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
		Endpoint: upstream.URL + "/v1/publishers/google/models/",
		Dialer:   badDialer,
		Nodes:    func() []express.Node { return nil },
	}, "")
	defer pool.Close()

	app := NewServer(ServerDeps{
		VC:     fx.vc,
		Keys:   fx.keys,
		Cfg:    config.GetProvider(),
		Stats:  store,
		Public: pool,
	})
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	// 1. 校验非法 public_service.mode 返回 400 指定错误文案（嵌套与扁平键均校验）。
	for _, payload := range []string{
		`{"settings":{"public_service":{"enabled":true,"mode":"socks"}}}`,
		`{"settings":{"public_service.mode":"invalid"}}`,
	} {
		w := httptest.NewRecorder()
		app.admin.adminPutSettings(w, httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(payload)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "公共服务出站方式仅支持 proxy 或 direct") {
			t.Fatalf("expected 400 validation message for %s, got code=%d body=%s", payload, w.Code, w.Body.String())
		}
	}

	// 2. 在线热切换 public_service.mode 为 "direct"，验证 adminGetSettings 与 adminOverview 输出。
	wPut := httptest.NewRecorder()
	app.admin.adminPutSettings(wPut, httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"settings":{"public_service":{"enabled":true,"mode":"direct"}}}`)))
	if wPut.Code != http.StatusOK {
		t.Fatalf("PUT direct mode failed: %d %s", wPut.Code, wPut.Body.String())
	}
	if config.GetProvider().ExpressRaceSettings().Mode != "proxy" {
		t.Fatalf("personal express_race_mode was unexpectedly mutated: %s", config.GetProvider().ExpressRaceSettings().Mode)
	}

	wGet := httptest.NewRecorder()
	app.admin.adminGetSettings(wGet, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil))
	var getSettingsResp struct {
		Settings struct {
			ExpressRaceMode string         `json:"express_race_mode"`
			PublicService   map[string]any `json:"public_service"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(wGet.Body.Bytes(), &getSettingsResp); err != nil {
		t.Fatal(err)
	}
	if getSettingsResp.Settings.PublicService["mode"] != "direct" || getSettingsResp.Settings.ExpressRaceMode != "proxy" {
		t.Fatalf("unexpected settings view: %+v", getSettingsResp.Settings)
	}

	wOv := httptest.NewRecorder()
	app.admin.adminGetLiveOverview(wOv, httptest.NewRequest(http.MethodGet, "/api/admin/stats/live?resources=1", nil))
	var ovResp struct {
		Public    map[string]any `json:"public"`
		Resources map[string]any `json:"resources"`
	}
	if err := json.Unmarshal(wOv.Body.Bytes(), &ovResp); err != nil {
		t.Fatal(err)
	}
	if ovResp.Public["mode"] != "direct" || ovResp.Resources["public_service_mode"] != "direct" {
		t.Fatalf("unexpected live overview mode: public=%v resources=%v", ovResp.Public, ovResp.Resources)
	}

	// 3. 零代理节点下，公共 /express 模型列表、Gemini 对话、OpenAI 对话及 POST /credentials 均走直连 200 成功。
	credToken := publicTestToken("direct-proj-1", "AIzaDirectKey1234567890")

	modelsReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/express/yes/v1beta/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+credToken)
	modelsResp, err := http.DefaultClient.Do(modelsReq)
	if err != nil {
		t.Fatal(err)
	}
	modelsResp.Body.Close()
	if modelsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET models in direct mode status=%d", modelsResp.StatusCode)
	}

	genReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	genReq.Header.Set("Authorization", "Bearer "+credToken)
	genReq.Header.Set("Content-Type", "application/json")
	genResp, err := http.DefaultClient.Do(genReq)
	if err != nil {
		t.Fatal(err)
	}
	genBody, _ := io.ReadAll(genResp.Body)
	genResp.Body.Close()
	if genResp.StatusCode != http.StatusOK || !strings.Contains(string(genBody), `"OK"`) {
		t.Fatalf("POST generateContent in direct mode failed: %d %s", genResp.StatusCode, string(genBody))
	}

	oaiReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/express/yes/v1/chat/completions",
		strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`))
	oaiReq.Header.Set("Authorization", "Bearer "+credToken)
	oaiReq.Header.Set("Content-Type", "application/json")
	oaiResp, err := http.DefaultClient.Do(oaiReq)
	if err != nil {
		t.Fatal(err)
	}
	oaiBody, _ := io.ReadAll(oaiResp.Body)
	oaiResp.Body.Close()
	if oaiResp.StatusCode != http.StatusOK || !strings.Contains(string(oaiBody), `"OK"`) {
		t.Fatalf("POST chat/completions in direct mode failed: %d %s", oaiResp.StatusCode, string(oaiBody))
	}

	streamReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	streamReq.Header.Set("Authorization", "Bearer "+credToken)
	streamReq.Header.Set("Content-Type", "application/json")
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	streamBody, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || !strings.Contains(string(streamBody), "direct-ok") {
		t.Fatalf("POST streamGenerateContent in direct mode failed: %d %s", streamResp.StatusCode, string(streamBody))
	}

	nickPayload, _ := json.Marshal(map[string]string{"bundle": credToken, "nickname": "直连选手"})
	nickResp, err := http.Post(srv.URL+"/credentials", "application/json", bytes.NewReader(nickPayload))
	if err != nil {
		t.Fatal(err)
	}
	nickBody, _ := io.ReadAll(nickResp.Body)
	nickResp.Body.Close()
	if nickResp.StatusCode != http.StatusOK || !strings.Contains(string(nickBody), `"ok":true`) {
		t.Fatalf("POST /credentials in direct mode failed: %d %s", nickResp.StatusCode, string(nickBody))
	}

	if badDialer.called.Load() != 0 {
		t.Fatalf("proxy dialer was called %d times during direct mode", badDialer.called.Load())
	}
	if upstreamHits.Load() < 3 {
		t.Fatalf("expected at least 3 direct upstream hits, got %d", upstreamHits.Load())
	}

	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	histPage, err := store.History(1, 10)
	if err != nil || len(histPage.Items) < 2 {
		t.Fatalf("history missing direct records: err=%v items=%d", err, len(histPage.Items))
	}
	if histPage.Items[0].NodeName != "[Express] 直连" || histPage.Items[0].NodeURI != express.DirectNodeURI {
		t.Fatalf("unexpected direct node record: name=%q uri=%q", histPage.Items[0].NodeName, histPage.Items[0].NodeURI)
	}

	// 4. 验证 /status/data 顶层与 policy.outbound_mode 均为 "direct"。
	statusResp, err := http.Get(srv.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	statusBytes, _ := io.ReadAll(statusResp.Body)
	statusResp.Body.Close()
	var statusDoc struct {
		OutboundMode string `json:"outbound_mode"`
		Policy       struct {
			OutboundMode string `json:"outbound_mode"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(statusBytes, &statusDoc); err != nil {
		t.Fatal(err)
	}
	if statusDoc.OutboundMode != "direct" || statusDoc.Policy.OutboundMode != "direct" {
		t.Fatalf("expected /status/data outbound_mode=direct, got top=%q policy=%q", statusDoc.OutboundMode, statusDoc.Policy.OutboundMode)
	}

	// 5. 在线热切换回 "proxy"（不重启进程），缓存立即刷新且零节点时立刻按代理池返回 503。
	wSwitchBack := httptest.NewRecorder()
	app.admin.adminPutSettings(wSwitchBack, httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"settings":{"public_service.mode":"proxy"}}`)))
	if wSwitchBack.Code != http.StatusOK {
		t.Fatalf("hot switch back to proxy failed: %d %s", wSwitchBack.Code, wSwitchBack.Body.String())
	}

	statusResp2, err := http.Get(srv.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	statusBytes2, _ := io.ReadAll(statusResp2.Body)
	statusResp2.Body.Close()
	var statusDoc2 struct {
		OutboundMode string `json:"outbound_mode"`
		Policy       struct {
			OutboundMode string `json:"outbound_mode"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(statusBytes2, &statusDoc2); err != nil {
		t.Fatal(err)
	}
	if statusDoc2.OutboundMode != "proxy" || statusDoc2.Policy.OutboundMode != "proxy" {
		t.Fatalf("expected /status/data cache invalidated to proxy immediately, got top=%q policy=%q", statusDoc2.OutboundMode, statusDoc2.Policy.OutboundMode)
	}

	proxyReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	proxyReq.Header.Set("Authorization", "Bearer "+credToken)
	proxyReq.Header.Set("Content-Type", "application/json")
	proxyResp, err := http.DefaultClient.Do(proxyReq)
	if err != nil {
		t.Fatal(err)
	}
	proxyBody, _ := io.ReadAll(proxyResp.Body)
	proxyResp.Body.Close()
	if proxyResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(proxyBody), "没有可用的出口代理节点") {
		t.Fatalf("expected 503 no proxy exits after hot switch to proxy, got %d %s", proxyResp.StatusCode, string(proxyBody))
	}

	nickResp2, err := http.Post(srv.URL+"/credentials", "application/json", bytes.NewReader(nickPayload))
	if err != nil {
		t.Fatal(err)
	}
	nickBody2, _ := io.ReadAll(nickResp2.Body)
	nickResp2.Body.Close()
	if !strings.Contains(string(nickBody2), `"ok":false`) {
		t.Fatalf("expected nickname probe ok=false without proxy exits in proxy mode, got %s", string(nickBody2))
	}
}

func TestPublicStatusSixteenExtendedOptionalColumnsActiveAndHistory(t *testing.T) {
	const missingSigBody = `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts."}}`
	thoughtSent := make(chan struct{})
	releaseAnswer := make(chan struct{})
	var releaseOnce atomic.Bool
	unblockAnswer := func() {
		if releaseOnce.CompareAndSwap(false, true) {
			close(releaseAnswer)
		}
	}
	var attemptNum atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attemptNum.Add(1)
		reqBytes, _ := io.ReadAll(r.Body)
		if n == 1 {
			// 第 1 次尝试返回缺 thought_signature 的 400，触发自动补签重试（同时产生 retry_wait_ms > 0）。
			time.Sleep(25 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, missingSigBody)
			return
		}
		time.Sleep(8 * time.Millisecond)
		if gotPrio := r.Header.Get("X-Vertex-AI-LLM-Shared-Request-Type"); gotPrio != "" {
			t.Errorf("priority-no should omit priority header, got %q", gotPrio)
		}
		if !strings.Contains(string(reqBytes), `"includeThoughts":true`) {
			t.Errorf("expected stream thought keepalive injection, body=%s", string(reqBytes))
		}
		if !strings.Contains(string(reqBytes), `"googleSearch"`) {
			t.Errorf("expected googleSearch grounding in body=%s", string(reqBytes))
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		// 先发送被保活剥离的纯 thought 帧：此时收到上游首包（UpstreamTTFBMs > 0），但下游尚未写出可见首帧（!OutputStarted）。
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"thinking...\",\"thought\":true}]}}],\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":25,\"candidatesTokenCount\":0,\"thoughtsTokenCount\":20,\"totalTokenCount\":120}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-thoughtSent:
		default:
			close(thoughtSent)
		}
		<-releaseAnswer
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"final answer\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":25,\"candidatesTokenCount\":30,\"thoughtsTokenCount\":20,\"totalTokenCount\":150}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	activeCols := []string{
		"id", "family", "api_protocol", "priority_headers", "search_grounding",
		"thought_keepalive", "signature_fallback", "queue_timeout_sec", "express_location",
		"credential_count", "outbound_mode", "node_protocol", "brewing_ms", "retry_wait_ms",
		"cache_hit_rate", "uncached_prompt_tokens", "thought_ratio",
	}
	historyCols := []string{
		"time", "started_at", "api_protocol", "priority_headers", "search_grounding",
		"thought_keepalive", "signature_fallback", "queue_timeout_sec", "express_location",
		"credential_count", "outbound_mode", "node_protocol", "brewing_ms", "retry_wait_ms",
		"cache_hit_rate", "uncached_prompt_tokens", "thought_ratio",
	}

	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.Mode = "proxy"
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
		c.Express.Enabled = true
		c.Express.Locations = []string{"us-central1"}
		c.Express.RetryIntervalSeconds = 1
		c.PublicActiveFields = &activeCols
		c.PublicHistoryFields = &historyCols
	})

	database, err := db.Open(filepath.Join(t.TempDir(), "sixteen-fields.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()
	stats.SetPublicTrackingEnabled(true)

	irCache := transport.NewIRCache()
	singNodeJSON := `{"type":"hysteria2","server":"203.0.113.88","server_port":8443,"password":"top-secret-singbox-pw","tls":{"enabled":true,"server_name":"hidden-node.example.com"}}`
	singNodeURI := "sing-box://" + base64.RawURLEncoding.EncodeToString([]byte(singNodeJSON)) + "#SG-Hy2"

	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
		Endpoint: upstream.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: singNodeURI, Name: "SG-Hy2"}} },
	}, "")
	defer pool.Close()

	app := NewServer(ServerDeps{
		VC:     fx.vc,
		Keys:   fx.keys,
		Cfg:    config.GetProvider(),
		Stats:  store,
		IR:     irCache,
		Public: pool,
	})
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	defer unblockAnswer()

	bundleToken := publicTestAccountsToken([]credentialAccount{
		{ProjectID: "player-proj-alpha", Key: "AIzaSecretAlphaKey0000000001"},
		{ProjectID: "player-proj-beta", Key: "AIzaSecretBetaKey00000000002"},
	})

	openAIBody := `{
		"model": "gemini-4-carbon-搜索",
		"stream": true,
		"messages": [
			{"role": "user", "content": "call tool"},
			{"role": "assistant", "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "noop", "arguments": "{}"}}]},
			{"role": "tool", "tool_call_id": "call_1", "content": "{\"ok\":true}"}
		]
	}`

	reqDone := make(chan error, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/express/yes/priority-no/cs90/v1/chat/completions", strings.NewReader(openAIBody))
		if err != nil {
			reqDone <- err
			return
		}
		req.Header.Set("Authorization", "Bearer "+bundleToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			reqDone <- err
			return
		}
		defer resp.Body.Close()
		rawResp, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawResp), "final answer") {
			reqDone <- fmt.Errorf("unexpected stream response: status=%d body=%s", resp.StatusCode, string(rawResp))
			return
		}
		reqDone <- nil
	}()

	select {
	case <-thoughtSent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upstream thought frame")
	}
	// 等待流式首字节回调同步到在途快照
	time.Sleep(40 * time.Millisecond)

	// 验证在途表（正在思考保活酝酿、尚未向客户端输出可见首帧）的全部 16 个字段。
	app.status.invalidateAll()
	activeBytes := app.publicStatusPageJSON(true, 1, 20)
	for _, secret := range []string{"203.0.113.88", "top-secret-singbox-pw", "hidden-node.example.com", "AIzaSecretAlphaKey", "AIzaSecretBetaKey"} {
		if strings.Contains(string(activeBytes), secret) {
			t.Fatalf("active status JSON leaked secret %q: %s", secret, string(activeBytes))
		}
	}
	var activeDoc struct {
		Active []map[string]any `json:"active"`
	}
	if err := json.Unmarshal(activeBytes, &activeDoc); err != nil || len(activeDoc.Active) == 0 {
		t.Fatalf("decode active status failed: err=%v raw=%s", err, string(activeBytes))
	}
	liveRow := activeDoc.Active[0]
	if liveRow["family"] != "text" ||
		liveRow["api_protocol"] != "OpenAI" ||
		liveRow["priority_headers"] != false ||
		liveRow["search_grounding"] != true ||
		liveRow["thought_keepalive"] != true ||
		liveRow["signature_fallback"] != true ||
		liveRow["queue_timeout_sec"] != "90 秒" ||
		liveRow["express_location"] != "us-central1" ||
		liveRow["credential_count"] != float64(2) ||
		liveRow["outbound_mode"] != "代理池" ||
		liveRow["node_protocol"] != "hysteria2" ||
		liveRow["cache_hit_rate"] != "25.0%" ||
		liveRow["uncached_prompt_tokens"] != float64(75) ||
		liveRow["thought_ratio"] != "100.0%" ||
		liveRow["brewing_ms"] == nil ||
		liveRow["retry_wait_ms"] == nil {
		t.Fatalf("unexpected live active row fields: %+v", liveRow)
	}
	// 验证 PeerBridge JSON 序列化往返不丢失新增 ActiveRequest 字段。
	activeSlice := stats.PublicRequests()
	peerWire, err := json.Marshal(activeSlice)
	if err != nil {
		t.Fatal(err)
	}
	var peerDecoded []stats.ActiveRequest
	if err := json.Unmarshal(peerWire, &peerDecoded); err != nil || len(peerDecoded) == 0 {
		t.Fatalf("peer bridge unmarshal failed: %v", err)
	}
	if peerDecoded[0].APIProtocol != "OpenAI" || peerDecoded[0].NodeProtocol != "hysteria2" ||
		peerDecoded[0].ExpressLocation != "us-central1" || !peerDecoded[0].ThoughtKeepalive || !peerDecoded[0].SignatureFallback {
		t.Fatalf("peer bridge lost ActiveRequest fields: %+v", peerDecoded[0])
	}

	// 放行可见回答帧，等待流正常结束并落库。
	unblockAnswer()
	if err := <-reqDone; err != nil {
		t.Fatal(err)
	}
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}

	dbHist, err := store.History(1, 5)
	if err != nil || len(dbHist.Items) != 1 {
		t.Fatalf("expected 1 persisted history record, err=%v count=%d", err, len(dbHist.Items))
	}
	item := dbHist.Items[0]
	wantStartedAt := max(int64(0), item.TS-(item.TotalMs+500)/1000)
	wantBrewingMs := max(int64(0), item.TTFBMs-item.UpstreamTTFBMs)
	wantRetryWaitMs := max(int64(0), item.UpstreamTTFBMs-item.AttemptTTFBMs)

	app.status.invalidateAll()
	fullBytes := app.publicStatusPageJSON(false, 1, 20)
	for _, secret := range []string{"203.0.113.88", "top-secret-singbox-pw", "hidden-node.example.com", "AIzaSecretAlphaKey", "AIzaSecretBetaKey"} {
		if strings.Contains(string(fullBytes), secret) {
			t.Fatalf("full status JSON leaked secret %q: %s", secret, string(fullBytes))
		}
	}
	var fullDoc struct {
		Active  []map[string]any `json:"active"`
		History []map[string]any `json:"history"`
	}
	if err := json.Unmarshal(fullBytes, &fullDoc); err != nil || len(fullDoc.History) != 1 {
		t.Fatalf("decode full status failed: err=%v raw=%s", err, string(fullBytes))
	}
	hRow := fullDoc.History[0]
	if hRow["started_at"] != float64(wantStartedAt) ||
		hRow["api_protocol"] != "OpenAI" ||
		hRow["priority_headers"] != false ||
		hRow["search_grounding"] != true ||
		hRow["thought_keepalive"] != true ||
		hRow["signature_fallback"] != true ||
		hRow["queue_timeout_sec"] != "90 秒" ||
		hRow["express_location"] != "us-central1" ||
		hRow["credential_count"] != float64(2) ||
		hRow["outbound_mode"] != "代理池" ||
		hRow["node_protocol"] != "hysteria2" ||
		hRow["brewing_ms"] != float64(wantBrewingMs) ||
		hRow["retry_wait_ms"] != float64(wantRetryWaitMs) ||
		hRow["cache_hit_rate"] != "25.0%" ||
		hRow["uncached_prompt_tokens"] != float64(75) ||
		hRow["thought_ratio"] != "40.0%" {
		t.Fatalf("unexpected history row 16 extended fields: %+v", hRow)
	}

	// 验证已完成留存行在在途表中同样精确输出全部衍生列。
	if len(fullDoc.Active) == 0 {
		t.Fatal("expected retained completed row in active list")
	}
	retained := fullDoc.Active[0]
	if retained["cache_hit_rate"] != "25.0%" ||
		retained["uncached_prompt_tokens"] != float64(75) ||
		retained["thought_ratio"] != "40.0%" ||
		retained["brewing_ms"] != float64(wantBrewingMs) ||
		retained["retry_wait_ms"] != float64(wantRetryWaitMs) {
		t.Fatalf("unexpected retained active row metrics: %+v", retained)
	}

	// 验证 /status/personal 个人查询历史行与在途行同样完整输出这 16 个字段。
	pReqBody := `{"queries":["player-proj-alpha"],"range":"all","page":1,"limit":10}`
	pResp, err := http.Post(srv.URL+"/status/personal", "application/json", strings.NewReader(pReqBody))
	if err != nil {
		t.Fatal(err)
	}
	pBytes, _ := io.ReadAll(pResp.Body)
	pResp.Body.Close()
	for _, secret := range []string{"203.0.113.88", "top-secret-singbox-pw", "hidden-node.example.com"} {
		if strings.Contains(string(pBytes), secret) {
			t.Fatalf("personal status leaked node secret %q: %s", secret, string(pBytes))
		}
	}
	var pDoc struct {
		History []map[string]any `json:"history"`
	}
	if err := json.Unmarshal(pBytes, &pDoc); err != nil || len(pDoc.History) != 1 {
		t.Fatalf("personal status history missing: err=%v body=%s", err, string(pBytes))
	}
	if pDoc.History[0]["node_protocol"] != "hysteria2" || pDoc.History[0]["cache_hit_rate"] != "25.0%" || pDoc.History[0]["thought_ratio"] != "40.0%" {
		t.Fatalf("personal status history mismatch: %+v", pDoc.History[0])
	}

	// 验证非流式请求 queue_timeout_sec == "-"，以及流式 /cs0/ 请求 queue_timeout_sec == "不限"，无 token 时比率为 "-"。
	if got := formatQueueTimeoutLabel(-1, true, false); got != "-" {
		t.Fatalf("unary queue_timeout_sec = %q, want '-'", got)
	}
	if got := formatQueueTimeoutLabel(0, true, true); got != "不限" {
		t.Fatalf("cs0 stream queue_timeout_sec = %q, want '不限'", got)
	}
	if got := formatCacheHitRate(0, 0); got != "-" {
		t.Fatalf("zero prompt cache_hit_rate = %q, want '-'", got)
	}
	if got := formatThoughtRatio(0, 0); got != "-" {
		t.Fatalf("zero output thought_ratio = %q, want '-'", got)
	}
}

func TestZeroLegacyIdentifiersAcrossAllGoFiles(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	// 用拼接构造待扫描旧标识，确保本测试文件自身不含违禁字面量。
	legacyPatterns := []*regexp.Regexp{
		regexp.MustCompile("(?i)" + "vp" + "roxy"),
		regexp.MustCompile("(?i)" + "bsfd" + "sagfadg"),
		regexp.MustCompile("Vertex Express " + "Arena"),
		regexp.MustCompile("vertex-" + "express"),
	}

	var goFilesChecked int
	err = filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(repoRoot, path)
		isExampleCfg := filepath.ToSlash(rel) == "config/config.example.json"
		if !strings.HasSuffix(d.Name(), ".go") && !isExampleCfg {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasSuffix(d.Name(), ".go") {
			goFilesChecked++
		}
		text := string(data)
		for _, re := range legacyPatterns {
			if loc := re.FindString(text); loc != "" {
				t.Errorf("legacy identifier %q found in %s", loc, rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if goFilesChecked < 100 {
		t.Fatalf("expected to scan >=100 .go files, only scanned %d", goFilesChecked)
	}
}
