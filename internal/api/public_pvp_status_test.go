package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicCancelAfterDeliveredSSE(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()
	srv := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"delivered frame\"}]}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(8 * time.Second):
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req := publicTestRequest("POST", srv.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent",
		"cancel-output-project", "fixture-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	resp, err := srv.Client().Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	found := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "delivered frame") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("model output was not delivered: %v", scanner.Err())
	}
	cancel()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, a := range stats.PublicRequests() {
			if a.ReqID == resp.Header.Get("X-Request-Id") && a.FinishedAt > 0 {
				if got := publicPVPStatus(a); got != "出字取消 Σ(ﾟДﾟ)!!" {
					t.Fatalf("post-output cancellation displayed as %q", got)
				}
				return
			}
		}
	}
	t.Fatal("canceled request did not finish")
}

func TestPublicPVPStatusLabelsAndOutputPrecedence(t *testing.T) {
	for _, tc := range []struct {
		a    stats.ActiveRequest
		want string
	}{
		{stats.ActiveRequest{Status: "处理中"}, "准备请求 (･ω･)ﾉ"},
		{stats.ActiveRequest{Status: "处理中", ExpressAttempts: 1}, "PVP中 (ง •̀_•́)ง"},
		{stats.ActiveRequest{Status: "Express 等待上游响应", ExpressHTTPStatus: 429}, "PVP中 (ง •̀_•́)ง"},
		{stats.ActiveRequest{Status: "Express 接收上游输出"}, "PVP中 (ง •̀_•́)ง"},
		{stats.ActiveRequest{Status: "Express 接收上游输出", UpstreamTTFBMs: 420}, "酝酿中 (･ω･?)"},
		{stats.ActiveRequest{Status: "Express HTTP 429，等待重试", UpstreamTTFBMs: 420}, "P输了 (´;ω;`)"},
		{stats.ActiveRequest{Status: "Express HTTP 403，等待重试", UpstreamTTFBMs: 420}, "出错了 (; ´Д｀)"},
		{stats.ActiveRequest{Status: "未知异常状态"}, "出错了 (; ´Д｀)"},
		{stats.ActiveRequest{Status: "成功", OutputStarted: true, FinishedAt: 1}, "成功结束 (๑•̀ㅂ•́)و"},
		{stats.ActiveRequest{Status: "失败", OutputStarted: true, FinishedAt: 1}, "失败收场 (つд⊂)"},
		{stats.ActiveRequest{Status: "已取消", OutputStarted: true, FinishedAt: 1}, "请求取消 (´-ω-`)"},
		{stats.ActiveRequest{Status: "取消出字", ModelOutputWritten: true, FinishedAt: 1}, "出字取消 Σ(ﾟДﾟ)!!"},
		{stats.ActiveRequest{Status: "Express 接收上游输出", UpstreamTTFBMs: 200, OutputStarted: true}, "输出中 (ﾉ>ω<)ﾉ"},
		{stats.ActiveRequest{Status: "Express HTTP 429，等待重试", TTFBMs: 120}, "输出中 (ﾉ>ω<)ﾉ"},
	} {
		if got := publicPVPStatus(tc.a); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.a, got, tc.want)
		}
		if publicActiveExtras(tc.a)["raw_status"] != tc.want {
			t.Fatal("raw status differs")
		}
	}
	for _, tc := range []struct {
		a          stats.ActiveRequest
		wantLabel  string
		wantDetail string
	}{
		{stats.ActiveRequest{Status: "取消出字", ModelOutputWritten: true, FinishedAt: 1, FinalStatus: 499, ErrorReason: "client canceled request"}, "出字取消", "client canceled request"},
		{stats.ActiveRequest{Status: "取消出字", ModelOutputWritten: true, FinishedAt: 1, FinalStatus: 499, ErrorReason: upstreamCanceledDetailPrefix + "upstream aborted"}, "出字取消", "upstream aborted"},
		{stats.ActiveRequest{Status: "取消出字", ModelOutputWritten: true, FinishedAt: 1, FinalStatus: 499, ErrorReason: errStoppedByAdmin.Error()}, "出字取消", errStoppedByAdmin.Error()},
		{stats.ActiveRequest{Status: "已取消", FinishedAt: 1, FinalStatus: 499, ErrorReason: "client canceled request"}, "用户取消", "client canceled request"},
		{stats.ActiveRequest{Status: "失败", FinishedAt: 1, FinalStatus: 200, ErrorReason: "stream ended without finish reason"}, "意外中断", "HTTP 502 | 上游流式连接意外中断（内容已截断） | 请重新发起请求"},
		{stats.ActiveRequest{Status: "超时收尾", FinishedAt: 1, FinalStatus: 200, FinishReason: "TIMEOUT_STOP", ErrorReason: "已达到服务端设定的最大处理时长（595 秒），已主动结束并附加提示"}, "超时收尾", "已达到服务端设定的最大处理时长（595 秒），已主动结束并附加提示"},
		{stats.ActiveRequest{Status: "请求非法", FinishedAt: 1, FinalStatus: 403, ErrorReason: "HTTP 403 | 请求触发拦截规则，已终止处理 | 请调整输入内容后重新发起请求"}, "请求非法", "HTTP 403 | 请求触发拦截规则，已终止处理 | 请调整输入内容后重新发起请求"},
		{stats.ActiveRequest{Status: "成功", FinishedAt: 1, FinalStatus: 200, ErrorReason: "safety block: Express prompt blocked"}, "安全拦截", "safety block: Express prompt blocked"},
		{stats.ActiveRequest{Status: "成功", FinishedAt: 1, FinalStatus: 200, FinishReason: "OTHER"}, "其它原因结束", "OTHER"},
		{stats.ActiveRequest{Status: "成功", FinishedAt: 1, FinalStatus: 200, FinishReason: "RECITATION"}, "版权拦截", "RECITATION"},
		{stats.ActiveRequest{Status: "失败", FinishedAt: 1, FinalStatus: 200, FinishReason: "MALFORMED_RESPONSE"}, "响应格式错误", "MALFORMED_RESPONSE"},
	} {
		got := publicActiveExtras(tc.a)["finish_reason"].(map[string]any)
		if got["label"] != tc.wantLabel || got["detail"] != tc.wantDetail {
			t.Fatalf("%+v: got %#v, want label=%q detail=%q", tc.a, got, tc.wantLabel, tc.wantDetail)
		}
	}
}

func TestPublicHistoryPVPStatusField(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) { fields := []string{"raw_status", "finish_reason"}; c.PublicHistoryFields = &fields })
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().Unix()
	for _, r := range []db.UsageRecord{{TS: now - 3, ReqID: "success", Success: true, StatusCode: 200, FinishReason: "STOP"}, {TS: now - 2, ReqID: "failed", StatusCode: 502}, {TS: now - 1, ReqID: "cancelled", StatusCode: 499, ErrorReason: "client canceled request"}, {TS: now, ReqID: "cancelled-after-output", StatusCode: 499, ErrorReason: "client canceled request", ToolTransportAudit: `{"canceled_after_output":true}`}} {
		if err := store.Insert(r); err != nil {
			t.Fatal(err)
		}
	}
	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	var result struct{ History []map[string]any }
	if err := json.Unmarshal(app.publicStatusJSON(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.History) != 4 {
		t.Fatal(result.History)
	}
	for i, want := range []string{"出字取消 Σ(ﾟДﾟ)!!", "请求取消 (´-ω-`)", "失败收场 (つд⊂)", "成功结束 (๑•̀ㅂ•́)و"} {
		if result.History[i]["raw_status"] != want {
			t.Fatal(result.History)
		}
	}
	for i, want := range []string{"出字取消", "用户取消", "HTTP 502", "正常完成"} {
		got, ok := result.History[i]["finish_reason"].(map[string]any)
		if !ok || got["label"] != want {
			t.Fatalf("row %d finish_reason=%#v, want label=%q", i, result.History[i]["finish_reason"], want)
		}
	}
}

func TestBrewingStatusCountsAsOutputtingInPublicStatusAndPersonal(t *testing.T) {
	clearActiveRequestsForPersonalTest()
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	defer stats.Close()
	stats.SetPublicTrackingEnabled(true)

	// 构造 3 条在途请求：1 条酝酿中、1 条输出中、1 条 PVP 等待中
	stats.StartReq("req-brewing", "gemini-4-carbon", "proj-brew", "", true)
	stats.UpdateReq("req-brewing", func(a *stats.ActiveRequest) {
		a.Status = "Express 接收上游输出"
		a.UpstreamTTFBMs = 550
	})
	defer stats.StopReq("req-brewing")

	stats.StartReq("req-output", "gemini-4-carbon", "proj-brew", "", true)
	stats.UpdateReq("req-output", func(a *stats.ActiveRequest) {
		a.Status = "Express 接收上游输出"
		a.UpstreamTTFBMs = 200
		a.OutputStarted = true
		a.TTFBMs = 210
	})
	defer stats.StopReq("req-output")

	stats.StartReq("req-racing", "gemini-4-carbon", "proj-brew", "", true)
	stats.UpdateReq("req-racing", func(a *stats.ActiveRequest) {
		a.Status = "Express 等待上游响应"
	})
	defer stats.StopReq("req-racing")

	app := NewServer(ServerDeps{VC: fx.vc, Cfg: config.GetProvider(), Keys: fx.keys, Stats: store})
	var statusData map[string]any
	if err := json.Unmarshal(app.publicStatusPageJSON(false, 1, 20), &statusData); err != nil {
		t.Fatal(err)
	}
	if statusData["active_count"] != float64(3) || statusData["output_count"] != float64(2) || statusData["racing_count"] != float64(1) {
		t.Fatalf("/status/data counts mismatch: active=%v output=%v racing=%v",
			statusData["active_count"], statusData["output_count"], statusData["racing_count"])
	}

	// 验证 /status/personal 同样将酝酿中计入 output_count
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()
	resp, postErr := http.Post(ts.URL+"/status/personal", "application/json", strings.NewReader(`{"queries":["proj-brew"],"range":"today"}`))
	if postErr != nil {
		t.Fatal(postErr)
	}
	defer resp.Body.Close()
	var personalData map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&personalData); err != nil {
		t.Fatal(err)
	}
	if personalData["active_count"] != float64(3) || personalData["output_count"] != float64(2) {
		t.Fatalf("/status/personal counts mismatch: active=%v output=%v", personalData["active_count"], personalData["output_count"])
	}
}
