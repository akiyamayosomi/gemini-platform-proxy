package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// isolatedPeerStats 在单进程测试中为 Blue 与 Green 各自模拟完全独立的 stats 进程内存状态。
type isolatedPeerStats struct {
	mu      sync.Mutex
	active  map[string]stats.ActiveRequest
	cancels map[string]context.CancelFunc
	winners map[string]stats.RecentWinner
}

func newIsolatedPeerStats() *isolatedPeerStats {
	return &isolatedPeerStats{
		active:  make(map[string]stats.ActiveRequest),
		cancels: make(map[string]context.CancelFunc),
		winners: make(map[string]stats.RecentWinner),
	}
}

func (m *isolatedPeerStats) addActive(req stats.ActiveRequest, cancel context.CancelFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active[req.ReqID] = req
	if cancel != nil {
		m.cancels[req.ReqID] = cancel
	}
}

func (m *isolatedPeerStats) removeActive(reqID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, reqID)
	delete(m.cancels, reqID)
}

func (m *isolatedPeerStats) addWinner(w stats.RecentWinner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.winners[w.ReqID] = w
}

func (m *isolatedPeerStats) activeSlice() []stats.ActiveRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]stats.ActiveRequest, 0, len(m.active))
	for _, item := range m.active {
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b stats.ActiveRequest) int {
		if c := cmp.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

func (m *isolatedPeerStats) activeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, item := range m.active {
		if item.FinishedAt == 0 {
			n++
		}
	}
	return n
}

func (m *isolatedPeerStats) cancelReq(reqID string) bool {
	m.mu.Lock()
	cancel, ok := m.cancels[reqID]
	m.mu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	cancel()
	return true
}

func (m *isolatedPeerStats) winnerSlice() []stats.RecentWinner {
	m.mu.Lock()
	defer m.mu.Unlock()
	nowMs := time.Now().UnixMilli()
	out := make([]stats.RecentWinner, 0, len(m.winners))
	for _, w := range m.winners {
		if w.FinishedAt > 0 && nowMs-w.FinishedAt >= 60000 {
			continue
		}
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b stats.RecentWinner) int {
		if c := cmp.Compare(b.WonAt, a.WonAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

func (m *isolatedPeerStats) absorbWinners(items []stats.RecentWinner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nowMs := time.Now().UnixMilli()
	for _, item := range items {
		if item.ReqID == "" {
			continue
		}
		if item.FinishedAt > 0 && nowMs-item.FinishedAt >= 60000 {
			continue
		}
		m.winners[item.ReqID] = item
	}
}

func encodeTestCredentialBundle(projectID, key string) string {
	tok, err := sealCredentialBundle(config.GetProvider().PublicService().PublicKey, []credentialAccount{{ProjectID: projectID, Key: key}})
	if err != nil {
		panic(err)
	}
	return tok
}

func setupBlueGreenTestEnv(t *testing.T) (dir string, adminBase string, keys *APIKeyManager) {
	t.Helper()
	dir = t.TempDir()
	adminPath := "bluegreenAdmin01"
	cfg := config.DefaultConfig()
	cfg.AdminPath = adminPath
	cfg.AdminPassword = "bluegreen-admin-pw"
	cfg.Express.Enabled = true
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.MaxConcurrent = 0
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), cfgBytes, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("GPP_CONFIG", filepath.Join(dir, "config.json"))
	config.InvalidateCache()
	resetAdminSessions()

	keys = NewAPIKeyManager()
	keys.keys = map[string]string{"sk-bg-key": "bg-user"}
	return dir, "/" + adminPath, keys
}

func TestPeerBridge_EndToEndBlueGreenHandover(t *testing.T) {
	dir, adminBase, keys := setupBlueGreenTestEnv(t)

	bluePool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
	}, filepath.Join(dir, "state", "blue-routes.json"))
	defer bluePool.Close()

	greenPool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
	}, filepath.Join(dir, "state", "green-routes.json"))
	defer greenPool.Close()

	blueStats := newIsolatedPeerStats()
	greenStats := newIsolatedPeerStats()

	blueSrv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys, Public: bluePool})
	greenSrv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys, Public: greenPool})

	blueToken, err := blueSrv.EnsurePeerToken()
	if err != nil || len(blueToken) != 64 {
		t.Fatalf("EnsurePeerToken(blue) failed: len=%d err=%v", len(blueToken), err)
	}
	greenToken, err := greenSrv.EnsurePeerToken()
	if err != nil || greenToken != blueToken {
		t.Fatalf("双槽位应共享同一 .internal_peer_token: blue=%q green=%q err=%v", blueToken, greenToken, err)
	}

	var promoteCalls atomic.Int32
	blueExited := make(chan struct{})
	var blueExitOnce sync.Once
	var blueHTTP *httptest.Server

	// 模拟 cmd/gemini-platform-proxy/main.go 的蓝绿无损排干退出编排（短轮询 20ms 加速测试）。
	blueSrv.ConfigurePeer(PeerOptions{
		Slot:    "blue",
		Role:    RoleActive,
		Version: "v1.0.0",
		OnHandover: func(peerURL string, maxDrainSeconds int) {
			go func() {
				ticker := time.NewTicker(20 * time.Millisecond)
				defer ticker.Stop()
				deadline := time.Now().Add(time.Duration(maxDrainSeconds) * time.Second)
				for range ticker.C {
					if blueSrv.PeerBridge().InflightCount() == 0 || time.Now().After(deadline) {
						if peerURL != "" {
							_ = blueSrv.PeerBridge().TransferWinnersToPeer(context.Background(), peerURL)
						}
						blueExitOnce.Do(func() {
							go blueHTTP.Close()
							close(blueExited)
						})
						return
					}
				}
			}()
		},
		LocalActive:        blueStats.activeSlice,
		LocalPublic:        blueStats.activeSlice,
		LocalWinners:       blueStats.winnerSlice,
		LocalActiveCount:   blueStats.activeCount,
		LocalCancelReq:     blueStats.cancelReq,
		LocalAbsorbWinners: blueStats.absorbWinners,
	})

	greenSrv.ConfigurePeer(PeerOptions{
		Slot:    "green",
		Role:    RoleStandby,
		Version: "v1.0.0",
		OnPromote: func(string) error {
			promoteCalls.Add(1)
			return nil
		},
		LocalActive:        greenStats.activeSlice,
		LocalPublic:        greenStats.activeSlice,
		LocalWinners:       greenStats.winnerSlice,
		LocalActiveCount:   greenStats.activeCount,
		LocalCancelReq:     greenStats.cancelReq,
		LocalAbsorbWinners: greenStats.absorbWinners,
	})

	// 包装 Blue 的 HTTP Handler：增加一条模拟长流式业务请求端点（真实走 blueSrv.update.admit）。
	streamStarted := make(chan struct{})
	streamRelease := make(chan struct{})
	blueWrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test-long-stream" {
			ctx, release, admitted := blueSrv.update.admit(r.Context())
			if !admitted {
				writeJSON(w, http.StatusServiceUnavailable, updateDrainBody())
				return
			}
			defer release()
			claimUpdateOutput(ctx)

			reqCtx, reqCancel := context.WithCancel(ctx)
			defer reqCancel()
			now := time.Now()
			blueStats.addActive(stats.ActiveRequest{
				ID:            101,
				ReqID:         "req-blue-keep",
				Model:         "gemini-2.5-flash",
				UseID:         "proj-blue-keep",
				Status:        "Express 接收上游输出",
				OutputStarted: true,
				TTFBMs:        120,
				StartedAt:     now.Unix(),
			}, reqCancel)
			defer func() {
				blueStats.addWinner(stats.RecentWinner{
					ReqID:      "req-blue-keep",
					Username:   "proj-blue-keep",
					Model:      "gemini-2.5-flash",
					FirstMs:    120,
					WonAt:      now.UnixMilli(),
					FinishedAt: time.Now().UnixMilli(),
				})
				blueStats.removeActive("req-blue-keep")
			}()

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: chunk-1\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(streamStarted)

			select {
			case <-streamRelease:
				_, _ = w.Write([]byte("data: chunk-final\n\n"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			case <-reqCtx.Done():
				_, _ = w.Write([]byte("data: canceled\n\n"))
			}
			return
		}
		blueSrv.Handler().ServeHTTP(w, r)
	})

	blueHTTP = httptest.NewServer(blueWrapped)
	defer blueHTTP.Close()
	greenHTTP := httptest.NewServer(greenSrv.Handler())
	defer greenHTTP.Close()

	// 1. 管理员在 Blue 登录，拿到无状态共享 Cookie，直接访问 Green 认证通过！
	loginResp, err := http.Post(blueHTTP.URL+adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"bluegreen-admin-pw"}`))
	if err != nil {
		t.Fatalf("login blue: %v", err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d, want 200", loginResp.StatusCode)
	}
	var adminCookie string
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			adminCookie = c.Value
		}
	}
	if adminCookie == "" || len(strings.Split(adminCookie, ".")) != 3 {
		t.Fatalf("期望无状态三段式 admin_token Cookie，实际 %q", adminCookie)
	}

	checkReq, _ := http.NewRequest(http.MethodGet, greenHTTP.URL+adminBase+"/api/check-auth", nil)
	checkReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	checkResp, err := http.DefaultClient.Do(checkReq)
	if err != nil {
		t.Fatalf("green check-auth: %v", err)
	}
	var authBody struct {
		Authenticated bool `json:"authenticated"`
	}
	_ = json.NewDecoder(checkResp.Body).Decode(&authBody)
	_ = checkResp.Body.Close()
	if !authBody.Authenticated {
		t.Fatal("在 Blue 登录签发的 Cookie 应直接在 Green 认证通过")
	}

	// 2. Green 处于 standby 时应拒接后台写任务（批量测速/手动订阅/前置代理探测）。
	for _, p := range []string{"/api/nodes/test-all", "/api/subscriptions/run", "/api/proxy-nodes/test"} {
		req, _ := http.NewRequest(http.MethodPost, greenHTTP.URL+adminBase+p, strings.NewReader(`{}`))
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("standby %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("standby %s status=%d, want 409", p, resp.StatusCode)
		}
	}

	// 2b. 模拟 pre-switch 验收先访问一次完整 /status/data 填充 5s fullAt 缓存，
	// 验证后续 5s 内 Promote / Stop / 解绑后顶部 active_count 与 active 列表严格一致。
	preStatusResp, err := http.Get(greenHTTP.URL + "/status/data")
	if err != nil {
		t.Fatalf("pre-switch /status/data: %v", err)
	}
	_ = preStatusResp.Body.Close()

	// 3. 在 Blue 上启动模拟长流式请求 req-blue-keep，并登记待取消请求 req-blue-stop 与已胜出记录 win-blue-1。
	streamBodyCh := make(chan string, 1)
	go func() {
		resp, err := http.Get(blueHTTP.URL + "/test-long-stream")
		if err != nil {
			streamBodyCh <- "ERR:" + err.Error()
			return
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		streamBodyCh <- string(data)
	}()
	select {
	case <-streamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("blue 长流式请求未及时启动")
	}

	stopTargetCtx, stopTargetCancel := context.WithCancel(context.Background())
	defer stopTargetCancel()
	now := time.Now()
	blueStats.addActive(stats.ActiveRequest{
		ID:        102,
		ReqID:     "req-blue-stop",
		Model:     "gemini-2.5-pro",
		UseID:     "proj-blue-stop",
		Status:    "Express 等待上游响应",
		StartedAt: now.Unix(),
	}, stopTargetCancel)
	blueStats.addWinner(stats.RecentWinner{
		ReqID:      "win-blue-1",
		Username:   "proj-blue-winner",
		Model:      "gemini-2.5-flash",
		FirstMs:    88,
		WonAt:      now.UnixMilli() - 1000,
		FinishedAt: now.UnixMilli() - 500,
	})

	// Green 也登记一条自身在途请求与胜者记录。
	greenStats.addActive(stats.ActiveRequest{
		ID:            201,
		ReqID:         "req-green-1",
		Model:         "gemini-2.5-pro",
		UseID:         "proj-green-1",
		Status:        "Express 接收上游输出",
		OutputStarted: true,
		TTFBMs:        95,
		StartedAt:     now.Unix() + 1,
	}, nil)
	greenStats.addWinner(stats.RecentWinner{
		ReqID:      "win-green-1",
		Username:   "proj-green-winner",
		Model:      "gemini-2.5-pro",
		FirstMs:    95,
		WonAt:      now.UnixMilli(),
		FinishedAt: 0,
	})

	// 4. Promote Green 为 active 并关联 draining_peer = Blue。
	promoteBody, _ := json.Marshal(map[string]any{"draining_peer": blueHTTP.URL})
	promoteReq, _ := http.NewRequest(http.MethodPost, greenHTTP.URL+adminBase+internalPeerPromotePath, bytes.NewReader(promoteBody))
	promoteReq.Header.Set(internalPeerTokenHeader, greenToken)
	promoteResp, err := http.DefaultClient.Do(promoteReq)
	if err != nil {
		t.Fatalf("promote green: %v", err)
	}
	_ = promoteResp.Body.Close()
	if promoteResp.StatusCode != http.StatusOK || promoteCalls.Load() != 1 || greenSrv.PeerBridge().Role() != RoleActive {
		t.Fatalf("promote failed: status=%d calls=%d role=%s", promoteResp.StatusCode, promoteCalls.Load(), greenSrv.PeerBridge().Role())
	}

	// 5. Blue 进入 handover 排干模式！
	handoverBody, _ := json.Marshal(map[string]any{"peer_url": greenHTTP.URL, "max_drain_seconds": 30})
	handoverReq, _ := http.NewRequest(http.MethodPost, blueHTTP.URL+adminBase+internalPeerHandoverPath, bytes.NewReader(handoverBody))
	handoverReq.Header.Set(internalPeerTokenHeader, blueToken)
	handoverResp, err := http.DefaultClient.Do(handoverReq)
	if err != nil {
		t.Fatalf("handover blue: %v", err)
	}
	var hoRes peerHandoverResult
	_ = json.NewDecoder(handoverResp.Body).Decode(&hoRes)
	_ = handoverResp.Body.Close()
	if handoverResp.StatusCode != http.StatusOK || !hoRes.Draining || hoRes.Role != RoleDraining || hoRes.Active < 2 {
		t.Fatalf("handover response unexpected: status=%d res=%+v", handoverResp.StatusCode, hoRes)
	}

	// 5a. 验证 Blue 拒接新入站业务推理请求（真实 /express 路径与 /v1/chat/completions 均返回 503）。
	bundle := encodeTestCredentialBundle("proj-new-client", "AIza-fake-key")
	for _, path := range []string{
		"/express/yes/v1/publishers/google/models/gemini-2.5-flash:streamGenerateContent",
		"/express/yes/v1/chat/completions",
	} {
		req, _ := http.NewRequest(http.MethodPost, blueHTTP.URL+path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+bundle)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("new inference during handover (%s): %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("handover 后新请求 %s status=%d, want 503", path, resp.StatusCode)
		}
	}

	// 5b. 验证 Blue 处于 draining 时拒接管理写任务（批量测速/单节点探测/手动订阅/汇率刷新/前置代理探测）。
	for _, p := range []string{"/api/nodes/test-all", "/api/nodes/test", "/api/subscriptions/run", "/api/exchange-rate/refresh", "/api/proxy-nodes/test"} {
		req, _ := http.NewRequest(http.MethodPost, blueHTTP.URL+adminBase+p, strings.NewReader(`{}`))
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("draining %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("draining %s status=%d, want 409", p, resp.StatusCode)
		}
	}

	// 6. 验证 Green 汇总 Blue + Green 的公开状态（/status/data & ?part=active）和后台实时监控（/api/stats/live?monitor=1 & /api/stats/active）。
	statusResp, err := http.Get(greenHTTP.URL + "/status/data")
	if err != nil {
		t.Fatalf("green /status/data: %v", err)
	}
	var pubData struct {
		ActiveCount int              `json:"active_count"`
		OutputCount int              `json:"output_count"`
		RacingCount int              `json:"racing_count"`
		Active      []map[string]any `json:"active"`
		Winners     []map[string]any `json:"winners"`
	}
	_ = json.NewDecoder(statusResp.Body).Decode(&pubData)
	_ = statusResp.Body.Close()
	if pubData.ActiveCount != 3 || pubData.OutputCount != 2 || pubData.RacingCount != 1 {
		t.Fatalf("公开状态汇总计数异常: active=%d output=%d racing=%d (want 3/2/1)", pubData.ActiveCount, pubData.OutputCount, pubData.RacingCount)
	}
	if len(pubData.Winners) != 2 {
		t.Fatalf("公开胜者榜应合并 Blue+Green 共 2 条，实际 %d", len(pubData.Winners))
	}

	liveReq, _ := http.NewRequest(http.MethodGet, greenHTTP.URL+adminBase+"/api/stats/live?monitor=1", nil)
	liveReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	liveResp, err := http.DefaultClient.Do(liveReq)
	if err != nil {
		t.Fatalf("green stats/live: %v", err)
	}
	var liveData struct {
		Active []stats.ActiveRequest `json:"active"`
	}
	_ = json.NewDecoder(liveResp.Body).Decode(&liveData)
	_ = liveResp.Body.Close()
	if len(liveData.Active) != 3 {
		t.Fatalf("后台 live monitor 应合并 3 条在途请求，实际 %d", len(liveData.Active))
	}

	activeReq, _ := http.NewRequest(http.MethodGet, greenHTTP.URL+adminBase+"/api/stats/active", nil)
	activeReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	activeResp, err := http.DefaultClient.Do(activeReq)
	if err != nil {
		t.Fatalf("green stats/active: %v", err)
	}
	var activeData struct {
		Count  int                   `json:"count"`
		Active []stats.ActiveRequest `json:"active"`
	}
	_ = json.NewDecoder(activeResp.Body).Decode(&activeData)
	_ = activeResp.Body.Close()
	if activeData.Count != 3 || len(activeData.Active) != 3 {
		t.Fatalf("后台 /api/stats/active 应合并 3 条在途请求，实际 count=%d len=%d", activeData.Count, len(activeData.Active))
	}

	// 7. 向 Green 发送停止 Blue 上 req-blue-stop 的请求，验证精确转发并取消 Blue 的真实 context！
	stopReq, _ := http.NewRequest(http.MethodPost, greenHTTP.URL+adminBase+"/api/requests/stop", strings.NewReader(`{"req_id":"req-blue-stop"}`))
	stopReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatalf("green stop blue req: %v", err)
	}
	var stopRes struct {
		OK      bool `json:"ok"`
		Stopped bool `json:"stopped"`
	}
	_ = json.NewDecoder(stopResp.Body).Decode(&stopRes)
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusOK || !stopRes.Stopped {
		t.Fatalf("跨进程停止转发失败: status=%d res=%+v", stopResp.StatusCode, stopRes)
	}
	select {
	case <-stopTargetCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("Blue 上的 req-blue-stop 上下文未被取消")
	}
	// 模拟被取消请求完成清理。
	blueStats.removeActive("req-blue-stop")

	// 此时 req-blue-keep 仍在途，Blue 绝不能提前退出！
	select {
	case <-blueExited:
		t.Fatal("仍有在途长流式请求 req-blue-keep 时，Blue 不应提前退出")
	case <-time.After(100 * time.Millisecond):
	}

	// 8. 放行 Blue 的长流式请求正常完成 -> 验证输出零中断 -> Blue 自动移交胜者给 Green 并优雅退出！
	close(streamRelease)
	gotStream := <-streamBodyCh
	if !strings.Contains(gotStream, "chunk-1") || !strings.Contains(gotStream, "chunk-final") || strings.Contains(gotStream, "canceled") {
		t.Fatalf("handover 期间在途长请求应完整无损输出结束，实际收到: %q", gotStream)
	}

	select {
	case <-blueExited:
	case <-time.After(3 * time.Second):
		t.Fatal("Blue 在途归零后未自动触发优雅退出")
	}

	// 验证 Green 已吸收 Blue 移交的未过期胜者（含 win-blue-1 与 req-blue-keep）。
	absorbed := greenStats.winnerSlice()
	found := map[string]bool{}
	for _, w := range absorbed {
		found[w.ReqID] = true
	}
	if !found["win-blue-1"] || !found["req-blue-keep"] || !found["win-green-1"] {
		t.Fatalf("Green 未完整吸收 Blue 移交的胜者: %+v", absorbed)
	}

	// 9. 验证 Blue 关闭后，Green 连续拉取失败自动解绑 draining_peer 且零报错继续服务！
	greenSrv.PeerBridge().resetPeerCache()
	for range peerUnreachableLimit + 1 {
		greenSrv.PeerBridge().CachedPeerState()
	}
	if greenSrv.PeerBridge().HasDrainingPeer() {
		t.Fatalf("Blue 关闭不可达后，Green 应自动清理 draining_peer，当前=%q", greenSrv.PeerBridge().DrainingPeer())
	}
	// 解绑后继续查询完整 /status/data（5s fullAt 缓存窗口内）零报错，且顶部 active_count 与列表严格一致、保留 3 条胜者。
	afterStatusResp, err := http.Get(greenHTTP.URL + "/status/data")
	if err != nil {
		t.Fatalf("after unbind /status/data: %v", err)
	}
	var afterPub struct {
		ActiveCount int              `json:"active_count"`
		OutputCount int              `json:"output_count"`
		Active      []map[string]any `json:"active"`
		Winners     []map[string]any `json:"winners"`
	}
	_ = json.NewDecoder(afterStatusResp.Body).Decode(&afterPub)
	_ = afterStatusResp.Body.Close()
	if afterStatusResp.StatusCode != http.StatusOK || afterPub.ActiveCount != 1 || afterPub.OutputCount != 1 || len(afterPub.Winners) != 3 {
		t.Fatalf("解绑后 Green 应保留自身 1 条在途 + 3 条胜者，实际 status=%d active=%d output=%d winners=%d", afterStatusResp.StatusCode, afterPub.ActiveCount, afterPub.OutputCount, len(afterPub.Winners))
	}
}

func TestPeerBridge_TransferWinnersFillsFinishedAtAndDynamicPeerURL(t *testing.T) {
	_, adminBase, keys := setupBlueGreenTestEnv(t)

	blueStats := newIsolatedPeerStats()
	greenStats := newIsolatedPeerStats()

	blueSrv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys})
	greenSrv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys})
	tok, err := blueSrv.EnsurePeerToken()
	if err != nil {
		t.Fatalf("EnsurePeerToken: %v", err)
	}

	blueSrv.ConfigurePeer(PeerOptions{
		Slot:               "blue",
		Role:               RoleActive,
		LocalActive:        blueStats.activeSlice,
		LocalPublic:        blueStats.activeSlice,
		LocalWinners:       blueStats.winnerSlice,
		LocalActiveCount:   blueStats.activeCount,
		LocalCancelReq:     blueStats.cancelReq,
		LocalAbsorbWinners: blueStats.absorbWinners,
	})
	greenSrv.ConfigurePeer(PeerOptions{
		Slot:               "green",
		Role:               RoleActive,
		LocalActive:        greenStats.activeSlice,
		LocalPublic:        greenStats.activeSlice,
		LocalWinners:       greenStats.winnerSlice,
		LocalActiveCount:   greenStats.activeCount,
		LocalCancelReq:     greenStats.cancelReq,
		LocalAbsorbWinners: greenStats.absorbWinners,
	})

	blueHTTP := httptest.NewServer(blueSrv.Handler())
	defer blueHTTP.Close()
	greenHTTP := httptest.NewServer(greenSrv.Handler())
	defer greenHTTP.Close()

	// 1. 模拟先收到 SIGUSR2（空 peerURL），再收到 HTTP handover 补传 peer_url -> PeerURL() 应动态返回最新地址。
	if _, err := blueSrv.PeerBridge().TriggerHandover("", 60); err != nil {
		t.Fatalf("TriggerHandover empty peer: %v", err)
	}
	if got := blueSrv.PeerBridge().PeerURL(); got != "" {
		t.Fatalf("初次空 peerURL 触发后应为空，实际 %q", got)
	}
	hoBody, _ := json.Marshal(map[string]any{"peer_url": greenHTTP.URL, "max_drain_seconds": 60})
	hoReq, _ := http.NewRequest(http.MethodPost, blueHTTP.URL+adminBase+internalPeerHandoverPath, bytes.NewReader(hoBody))
	hoReq.Header.Set(internalPeerTokenHeader, tok)
	hoResp, err := http.DefaultClient.Do(hoReq)
	if err != nil {
		t.Fatalf("second handover with peer_url: %v", err)
	}
	_ = hoResp.Body.Close()
	if hoResp.StatusCode != http.StatusOK || blueSrv.PeerBridge().PeerURL() != greenHTTP.URL {
		t.Fatalf("补传 peer_url 未动态更新: status=%d peerURL=%q want=%q", hoResp.StatusCode, blueSrv.PeerBridge().PeerURL(), greenHTTP.URL)
	}

	// 2. 模拟排干超时退出时仍有一条 FinishedAt==0 的未结束胜者 -> 移交前必须补填 FinishedAt>0 且保留原 WonAt。
	origWonAt := time.Now().UnixMilli() - 5000
	blueStats.addWinner(stats.RecentWinner{
		ReqID:      "win-unfinished-timeout",
		Username:   "proj-timeout",
		Model:      "gemini-2.5-pro",
		FirstMs:    210,
		WonAt:      origWonAt,
		FinishedAt: 0,
	})
	if err := blueSrv.PeerBridge().TransferWinnersToPeer(context.Background(), blueSrv.PeerBridge().PeerURL()); err != nil {
		t.Fatalf("TransferWinnersToPeer: %v", err)
	}
	gotWinners := greenStats.winnerSlice()
	if len(gotWinners) != 1 || gotWinners[0].ReqID != "win-unfinished-timeout" {
		t.Fatalf("Green 未吸收移交的胜者: %+v", gotWinners)
	}
	if gotWinners[0].WonAt != origWonAt {
		t.Fatalf("移交胜者应保留原 WonAt=%d，实际 %d", origWonAt, gotWinners[0].WonAt)
	}
	if gotWinners[0].FinishedAt <= 0 {
		t.Fatalf("未结束胜者移交前应补填 FinishedAt>0 以防永久钉死在榜，实际 %d", gotWinners[0].FinishedAt)
	}
}

func TestPeerBridge_SecurityAndValidation(t *testing.T) {
	_, adminBase, keys := setupBlueGreenTestEnv(t)
	srv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys})
	tok, err := srv.EnsurePeerToken()
	if err != nil {
		t.Fatalf("EnsurePeerToken: %v", err)
	}
	srv.ConfigurePeer(PeerOptions{Slot: "blue", Role: RoleStandby, Version: "v1.0.0"})
	adminCookie := issueAdminToken()
	defer dropAdminToken(adminCookie)

	call := func(method, path, remoteAddr, token, cookie string, extraHeaders map[string]string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, adminBase+path, strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		if token != "" {
			req.Header.Set(internalPeerTokenHeader, token)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}

	// 非 loopback 来源即使带正确 token 必返 403。
	if w := call(http.MethodGet, internalPeerHealthPath, "203.0.113.10:54321", tok, "", nil, ""); w.Code != http.StatusForbidden {
		t.Fatalf("非 loopback 应返 403，实际 %d", w.Code)
	}
	// 携带代理转发头（模拟经 Nginx 转发）即使 RemoteAddr 为 127.0.0.1 也必返 403。
	for _, hdr := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded"} {
		if w := call(http.MethodGet, internalPeerHealthPath, "127.0.0.1:12345", tok, adminCookie, map[string]string{hdr: "1.2.3.4"}, ""); w.Code != http.StatusForbidden {
			t.Fatalf("携带 %s 头应返 403，实际 %d", hdr, w.Code)
		}
	}
	// 空 token 或错 token 必返 403。
	if w := call(http.MethodGet, internalPeerStatePath, "127.0.0.1:12345", "", "", nil, ""); w.Code != http.StatusForbidden {
		t.Fatalf("空 token 应返 403，实际 %d", w.Code)
	}
	if w := call(http.MethodGet, internalPeerStatePath, "127.0.0.1:12345", "wrong-token", "", nil, ""); w.Code != http.StatusForbidden {
		t.Fatalf("错误 token 应返 403，实际 %d", w.Code)
	}
	// 仅限内部 token 的接口只带管理员 cookie 必返 403。
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, internalPeerStatePath},
		{http.MethodPost, internalPeerStopPath},
		{http.MethodPost, internalPeerAbsorbWinnersPath},
	} {
		if w := call(tc.method, tc.path, "127.0.0.1:12345", "", adminCookie, nil, `{}`); w.Code != http.StatusForbidden {
			t.Fatalf("%s 仅管理员 cookie 应返 403，实际 %d", tc.path, w.Code)
		}
	}
	// 直连 loopback + 正确 token 访问 health（支持 IPv6 ::1）。
	if w := call(http.MethodGet, internalPeerHealthPath, "[::1]:12345", tok, "", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("IPv6 loopback + token health 应返 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// SSRF 防护：promote / handover 拒绝非 loopback URL。
	for _, badURL := range []string{
		"http://169.254.169.254/latest",
		"https://127.0.0.1:2156",
		"http://user:pass@127.0.0.1:2156",
		"http://evil.example.com:2156",
	} {
		if w := call(http.MethodPost, internalPeerPromotePath, "127.0.0.1:12345", tok, "", nil, `{"draining_peer":"`+badURL+`"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("promote 非法 URL %q 应返 400，实际 %d", badURL, w.Code)
		}
		if w := call(http.MethodPost, internalPeerHandoverPath, "127.0.0.1:12345", tok, "", nil, `{"peer_url":"`+badURL+`"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("handover 非法 URL %q 应返 400，实际 %d", badURL, w.Code)
		}
	}
	// promote 传空 draining_peer 合法（首版从旧单实例升级场景）。
	if w := call(http.MethodPost, internalPeerPromotePath, "127.0.0.1:12345", tok, "", nil, `{"draining_peer":""}`); w.Code != http.StatusOK {
		t.Fatalf("promote 空 draining_peer 应返 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// handover 后不可再反向 promote（返回 409）。
	if w := call(http.MethodPost, internalPeerHandoverPath, "127.0.0.1:12345", tok, "", nil, `{}`); w.Code != http.StatusOK {
		t.Fatalf("handover 应返 200，实际 %d", w.Code)
	}
	if w := call(http.MethodPost, internalPeerPromotePath, "127.0.0.1:12345", tok, "", nil, `{}`); w.Code != http.StatusConflict {
		t.Fatalf("draining 状态下 promote 应返 409，实际 %d", w.Code)
	}
}

func TestAdminStatelessSession_CrossSlotAndPasswordChange(t *testing.T) {
	dir, adminBase, keys := setupBlueGreenTestEnv(t)
	srv := NewServer(ServerDeps{Cfg: config.GetProvider(), Keys: keys})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 登录拿到 Cookie，验证 .session_secret 文件已落盘。
	resp, err := http.Post(ts.URL+adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"bluegreen-admin-pw"}`))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d", resp.StatusCode)
	}
	var tok string
	for _, c := range resp.Cookies() {
		if c.Name == adminCookieName {
			tok = c.Value
		}
	}
	if tok == "" {
		t.Fatal("missing admin_token cookie")
	}
	if _, err := os.Stat(filepath.Join(dir, "state", sessionSecretFile)); err != nil {
		t.Fatalf("未生成共享 .session_secret 文件: %v", err)
	}

	// 清空内存缓存模拟另一槽位全新进程读取同一 .session_secret 文件 -> Cookie 依然有效！
	sessionSecretMu.Lock()
	sessionSecretPath = ""
	sessionSecretMtime = time.Time{}
	sessionSecretBytes = nil
	sessionSecretMu.Unlock()
	if !checkAdminToken(tok) {
		t.Fatal("清空内存缓存模拟另一槽位进程后，共享 .session_secret 应使旧 Cookie 依然有效")
	}

	// 另签一个 token 用于测登出吊销，保留 tok 用于测改密码全局失效。
	tokForLogout := issueAdminToken()
	if !checkAdminToken(tokForLogout) {
		t.Fatal("tokForLogout 应有效")
	}
	logoutReq, _ := http.NewRequest(http.MethodPost, ts.URL+adminBase+"/api/logout", nil)
	logoutReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: tokForLogout})
	logoutResp, err := http.DefaultClient.Do(logoutReq)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	_ = logoutResp.Body.Close()
	if checkAdminToken(tokForLogout) {
		t.Fatal("显式登出后该 token 应立即失效")
	}
	if !checkAdminToken(tok) {
		t.Fatal("其他未登出 token 仍应有效")
	}

	// 修改管理员密码后，先前签发的所有旧 token 必须立即全部失效！
	pwReq, _ := http.NewRequest(http.MethodPost, ts.URL+adminBase+"/api/password", strings.NewReader(`{"old_password":"bluegreen-admin-pw","new_password":"new-strong-password"}`))
	pwReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: tok})
	pwResp, err := http.DefaultClient.Do(pwReq)
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	_ = pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		t.Fatalf("change password status=%d, want 200", pwResp.StatusCode)
	}
	if checkAdminToken(tok) {
		t.Fatal("修改管理员密码后，旧 Cookie Token 必须立即全部失效")
	}

	// 用新密码重新登录应成功且新 Cookie 有效。
	login2, err := http.Post(ts.URL+adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"new-strong-password"}`))
	if err != nil {
		t.Fatalf("relogin: %v", err)
	}
	_ = login2.Body.Close()
	if login2.StatusCode != http.StatusOK {
		t.Fatalf("新密码登录失败: %d", login2.StatusCode)
	}
	var newTok string
	for _, c := range login2.Cookies() {
		if c.Name == adminCookieName {
			newTok = c.Value
		}
	}
	if !checkAdminToken(newTok) {
		t.Fatal("新密码签发的 token 应有效")
	}
}

func TestUpdateDrain_HandoverNeverCancelsInflight(t *testing.T) {
	drain := &updateDrain{}
	queued, finishQueued, ok1 := drain.admit(context.Background())
	outputting, finishOutputting, ok2 := drain.admit(context.Background())
	if !ok1 || !ok2 || !claimUpdateOutput(outputting) {
		t.Fatal("admit/claim failed")
	}

	st := drain.enterHandover()
	if !st.Draining || st.Active != 2 || st.Output != 1 {
		t.Fatalf("enterHandover status=%+v, want draining=true active=2 output=1", st)
	}
	if queued.Err() != nil || outputting.Err() != nil {
		t.Fatal("handover 绝不能取消任何已在途请求（含排队中与输出中）")
	}
	if _, _, admitted := drain.admit(context.Background()); admitted {
		t.Fatal("handover 后新请求必须被拒绝")
	}
	// 旧 update-drain 接口的 POST/DELETE 不应破坏 handover 语义。
	drain.control(http.MethodPost)
	if queued.Err() != nil || outputting.Err() != nil {
		t.Fatal("handover 期间调用旧 update-drain POST 不应取消在途请求")
	}
	if stAfterDel := drain.control(http.MethodDelete); !stAfterDel.Draining {
		t.Fatal("旧 update-drain DELETE 不应解除 handover 停单状态")
	}
	if !claimUpdateOutput(queued) {
		t.Fatal("handover 期间已有排队请求应可正常转入输出")
	}

	finishOutputting()
	finishQueued()
	if finalSt := drain.status(); finalSt.Active != 0 || finalSt.Output != 0 || !finalSt.Draining {
		t.Fatalf("归零后状态异常: %+v", finalSt)
	}
}
