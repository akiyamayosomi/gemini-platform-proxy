package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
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
)

type subscriptionFixture struct {
	server *Server
	store  *db.UsageStore
	cancel context.CancelFunc
}

func newSubscriptionFixture(t *testing.T, c config.AppConfig, probe healthTestProbe) subscriptionFixture {
	t.Helper()
	allowLoopbackSubscriptionForTest = true
	t.Cleanup(func() { allowLoopbackSubscriptionForTest = false })
	dir := t.TempDir()
	c.AdminPassword = "test-admin-pw"
	b, _ := json.Marshal(c)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", filepath.Join(dir, "config.json"))
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)
	provider := config.GetProvider()
	database, err := db.Open(filepath.Join(dir, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, entry, ir := assembleDomainManagers(database)
	dialer := transport.NewSingDialer(provider, transport.DialerDeps{Cache: ir, Namer: mgr, Entries: entry})
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(dialer), mgr)
	if probe == nil {
		probe = func(context.Context, *transport.Session) error { return nil }
	}
	store := db.NewUsageStore(database)
	s := NewServer(ServerDeps{VC: vc, Cfg: provider, Exit: mgr, Entry: entry, IR: ir, Stats: store, Imports: importer.NewService(), ConnectivityProbe: probe, NodeDownload: testFastNodeDownload})
	ctx, cancel := context.WithCancel(context.Background())
	s.admin.subscriptions.ctx = ctx
	mgr.StartHealthWorker()
	t.Cleanup(func() {
		cancel()
		s.admin.subscriptions.wg.Wait()
		mgr.StopHealthWorker()
		dialer.StopAll()
		database.Close()
	})
	return subscriptionFixture{s, store, cancel}
}
func savedSubscription(t *testing.T, fx subscriptionFixture, url string) db.SubscriptionSource {
	t.Helper()
	id, err := fx.store.SaveSubscription(db.SubscriptionSource{Name: "test source", URL: url, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	sources, err := fx.store.Subscriptions()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources {
		if s.ID == id {
			return s
		}
	}
	t.Fatal("source missing")
	return db.SubscriptionSource{}
}
func runSubscriptionRound(t *testing.T, fx subscriptionFixture, sources []db.SubscriptionSource) {
	t.Helper()
	ctx, finish, ok := fx.server.admin.beginNodeTestTask(fx.server.admin.subscriptionContext(), 0)
	if !ok {
		t.Fatal("task claim failed")
	}
	defer finish()
	if err := fx.server.admin.runSubscriptionRefresh(ctx, sources); err != nil {
		t.Fatal(err)
	}
}
func waitSubscriptionJob(t *testing.T, fx subscriptionFixture) {
	t.Helper()
	done := make(chan struct{})
	go func() { fx.server.admin.subscriptions.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		fx.cancel()
		t.Fatal("subscription task stuck")
	}
}
func TestSubscriptionRefreshEnableAllProbeDeleteAndPreventReimport(t *testing.T) {
	c := config.DefaultConfig()
	c.ProbeDeleteThreshold = 2
	c.ProbeDeleteMode = "consecutive"
	c.BatchTestConcurrency = 2
	fx := newSubscriptionFixture(t, c, func(context.Context, *transport.Session) error { return errors.New("test probe failure") })
	var content atomic.Value
	content.Store("http://127.0.0.1:23451#new-one\nhttp://127.0.0.1:23452#new-two")
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(content.Load().(string))) }))
	defer sub.Close()
	source := savedSubscription(t, fx, sub.URL)
	fx.server.admin.deps.Exit.MergeNodes([]exitpool.Node{{RawURI: "http://127.0.0.1:23450#old", Disabled: true}, {RawURI: "http://127.0.0.1:23453#locked", Locked: true}})
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 4 {
		t.Fatal("import lost existing nodes")
	}
	counts, _ := fx.store.ProbeCounts()
	if len(counts) != 4 {
		t.Fatal("enable-all did not test old disabled node", counts)
	}
	for _, count := range counts {
		if count.Failures != 1 || count.Total != 1 {
			t.Fatal(count)
		}
	}
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	nodes := fx.server.admin.deps.Exit.LoadNodes()
	if len(nodes) != 1 || !nodes[0].Locked {
		t.Fatal("threshold deletion ignored protection", nodes)
	}
	content.Store("http://127.0.0.1:23451#renamed-one\nhttp://127.0.0.1:23452#renamed-two")
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 1 {
		t.Fatal("retired identities reimported under new names")
	}
	if err := fx.store.ResetProbeCounts(); err != nil {
		t.Fatal(err)
	}
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 3 {
		t.Fatal("reset did not allow reimport")
	}
}
func TestSubscriptionRefreshDoesNotEnableOrTestWhenDisabled(t *testing.T) {
	c := config.DefaultConfig()
	disabled := false
	c.SubscriptionEnableAndTest = &disabled
	var probes atomic.Int64
	fx := newSubscriptionFixture(t, c, func(context.Context, *transport.Session) error { probes.Add(1); return nil })
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("http://127.0.0.1:23451#new")) }))
	defer sub.Close()
	source := savedSubscription(t, fx, sub.URL)
	fx.server.admin.deps.Exit.MergeNodes([]exitpool.Node{{RawURI: "http://127.0.0.1:23450#disabled", Disabled: true}})
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	if probes.Load() != 0 || !fx.server.admin.deps.Exit.IsDisabled("http://127.0.0.1:23450#disabled") {
		t.Fatal("disabled strategy still enabled/tested nodes")
	}
}

func TestSubscriptionRefreshCombinesClientFormats(t *testing.T) {
	c := config.DefaultConfig()
	off := false
	c.SubscriptionEnableAndTest = &off
	fx := newSubscriptionFixture(t, c, nil)
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "token=test&format=auto" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.UserAgent() {
		case "v2rayN":
			_, _ = w.Write([]byte("http://192.0.2.1:8080#generic"))
		case "mihomo (Clash.Meta)":
			_, _ = w.Write([]byte("proxies:\n  - {name: mihomo, type: socks5, server: 192.0.2.2, port: 1080}"))
		case "Xray":
			_, _ = w.Write([]byte(`{"outbounds":[
				{"type":"http","tag":"duplicate","server":"192.0.2.1","server_port":8080},
				{"type":"anytls","tag":"native","server":"192.0.2.3","server_port":443,
				 "password":"test","tls":{"enabled":true}}
			]}`))
		default:
			_, _ = w.Write([]byte("<html>No subscription here</html>"))
		}
	}))
	defer sub.Close()
	source := savedSubscription(t, fx, sub.URL+"?token=test&format=auto")
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	nodes := fx.server.admin.deps.Exit.LoadNodes()
	names := map[string]bool{}
	for _, node := range nodes {
		names[node.Name] = true
	}
	if len(nodes) != 3 || !names["generic"] || !names["mihomo"] || !names["native"] {
		t.Fatalf("unexpected merged nodes: %v", names)
	}
}

func TestSubscriptionBrowserFallbackAndPartialFailure(t *testing.T) {
	fx := newSubscriptionFixture(t, config.DefaultConfig(), nil)
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.UserAgent() {
		case subscriptionBrowserAgent:
			_, _ = w.Write([]byte("http://192.0.2.1:8080#fallback"))
		case "v2rayN":
			if r.URL.Path == "/partial" {
				_, _ = w.Write([]byte("http://192.0.2.1:8080#partial"))
				return
			}
			fallthrough
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sub.Close()
	for _, want := range []string{"partial", "fallback"} {
		nodes, err := fx.server.admin.fetchSubscriptionNodes(t.Context(), sub.URL+"/"+want)
		if err != nil || len(nodes) != 1 || nodes[0].Name != want {
			t.Fatalf("expected %s node, got %d nodes, %v", want, len(nodes), err)
		}
	}
}
func TestSubscriptionCancellationDoesNotCountFailuresAndDoesNotOverlap(t *testing.T) {
	c := config.DefaultConfig()
	c.ProbeDeleteThreshold = 1
	entered := make(chan struct{})
	var once sync.Once
	fx := newSubscriptionFixture(t, c, func(ctx context.Context, _ *transport.Session) error {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return ctx.Err()
	})
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("http://127.0.0.1:23451#new")) }))
	defer sub.Close()
	source := savedSubscription(t, fx, sub.URL)
	if !fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}) {
		t.Fatal("not started")
	}
	waitHealthSignal(t, entered)
	if fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}) {
		t.Fatal("duplicate task started")
	}
	w := httptest.NewRecorder()
	fx.server.admin.adminTestTerminate(w, httptest.NewRequest("POST", "/nodes/test-terminate", nil))
	waitSubscriptionJob(t, fx)
	counts, err := fx.store.ProbeCounts()
	if err != nil || len(counts) != 0 {
		t.Fatal("cancel counted as failure", counts, err)
	}
	nodes := fx.server.admin.deps.Exit.LoadNodes()
	if len(nodes) != 1 || !nodes[0].Disabled {
		t.Fatal("canceled probe must leave newly imported node pending validation", nodes)
	}
}
func TestSubscriptionEditDuringFetchPreventsStaleImport(t *testing.T) {
	c := config.DefaultConfig()
	off := false
	c.SubscriptionEnableAndTest = &off
	fx := newSubscriptionFixture(t, c, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			w.Write([]byte("http://127.0.0.1:23451#stale"))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { fx.cancel(); sub.Close() })
	source := savedSubscription(t, fx, sub.URL)
	if !fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}) {
		t.Fatal("not started")
	}
	waitHealthSignal(t, entered)
	source.Enabled = false
	if _, err := fx.store.SaveSubscription(source); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitSubscriptionJob(t, fx)
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 0 {
		t.Fatal("stale disabled source still imported")
	}
}
func TestSubscriptionDailyScheduleGroupsSourcesAndWaitsUntilDue(t *testing.T) {
	c := config.DefaultConfig()
	c.SubscriptionAutoRefresh = true
	c.SubscriptionDailyTime = "04:00"
	c.SubscriptionDailyTimes = []string{"04:00"}
	off := false
	c.SubscriptionEnableAndTest = &off
	fx := newSubscriptionFixture(t, c, nil)
	var requests atomic.Int64
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("http://192.0.2.1:8080#test"))
	}))
	defer sub.Close()
	settings := config.Subscription(fx.server.admin.cfg)
	before := time.Date(2026, 11, 19, 19, 59, 55, 0, time.UTC)
	slot := before.Add(5 * time.Second)
	var schedule subscriptionSchedule
	schedule.update(before, settings)
	savedSubscription(t, fx, sub.URL+"/old")
	schedule.runDue(fx.server.admin, before)
	savedSubscription(t, fx, sub.URL+"/new")
	schedule.runDue(fx.server.admin, before.Add(time.Second))
	if fx.server.admin.deps.Exit.IsTestRunning() || requests.Load() != 0 || !schedule.nextRun.Equal(slot) {
		t.Fatal("saving a source must wait for the scheduled Beijing time")
	}
	schedule.runDue(fx.server.admin, slot)
	waitSubscriptionJob(t, fx)
	rows, err := fx.store.Subscriptions()
	if err != nil || len(rows) != 2 || rows[0].LastSuccess == 0 || rows[1].LastSuccess == 0 ||
		!schedule.nextRun.Equal(slot.Add(24*time.Hour)) {
		t.Fatalf("both enabled sources should be refreshed in one job, err=%v", err)
	}
	schedule.runDue(fx.server.admin, slot.Add(time.Second))
	if requests.Load() != 6 || fx.server.admin.deps.Exit.IsTestRunning() {
		t.Fatalf("schedule started twice, got %d upstream requests", requests.Load())
	}
}

func TestSubscriptionAutomaticDisableCancellation(t *testing.T) {
	c := config.DefaultConfig()
	c.SubscriptionAutoRefresh = true
	fx := newSubscriptionFixture(t, c, nil)
	entered := make(chan struct{})
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	t.Cleanup(func() { fx.cancel(); sub.Close() })
	source := savedSubscription(t, fx, sub.URL)
	if !fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}, true) {
		t.Fatal("automatic job not started")
	}
	waitHealthSignal(t, entered)
	w := httptest.NewRecorder()
	fx.server.admin.adminPutSettings(w, httptest.NewRequest("PUT", "/settings", strings.NewReader(`{"settings":{"subscription_auto_refresh":false}}`)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitSubscriptionJob(t, fx)
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 0 {
		t.Fatal("automatic job continued after disabling")
	}
}
func TestSubscriptionWorkerStopsPausedJobs(t *testing.T) {
	c := config.DefaultConfig()
	fx := newSubscriptionFixture(t, c, nil)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := fx.server.StartSubscriptionWorker(parent)
	entered := make(chan struct{})
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	t.Cleanup(func() { cancel(); sub.Close() })
	source := savedSubscription(t, fx, sub.URL)
	if !fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}) {
		t.Fatal("not started")
	}
	waitHealthSignal(t, entered)
	fx.server.admin.deps.Exit.PauseTestProgress()
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	waitHealthSignal(t, done)
	if fx.server.admin.startSubscriptionJob([]db.SubscriptionSource{source}) {
		t.Fatal("closed worker accepted new work")
	}
}
func TestSubscriptionAdminEndpointsRequireAuthAndPersistSources(t *testing.T) {
	fx := newSubscriptionFixture(t, config.DefaultConfig(), nil)
	resetAdminSessions()
	ts := httptest.NewServer(fx.server.pipelineTestHandler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/admin/subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	cookie := adminLogin(t, ts.URL)
	response := adminRequest(t, ts.URL, "/subscriptions", cookie, map[string]any{"name": "source", "url": "https://example.test/sub", "enabled": true})
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	rows, err := fx.store.Subscriptions()
	if err != nil || len(rows) != 1 || !rows[0].Enabled {
		t.Fatal(rows, err)
	}
	bad := adminRequest(t, ts.URL, "/subscriptions", cookie, map[string]any{"url": "file:///etc/passwd", "enabled": true})
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatal("non-HTTP source accepted")
	}
}
func TestSubscriptionRefreshDeduplicatesPoolBeforeEnableAndProbe(t *testing.T) {
	c := config.DefaultConfig()
	var calls atomic.Int32
	fx := newSubscriptionFixture(t, c, func(_ context.Context, session *transport.Session) error {
		calls.Add(1)
		return nil
	})
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("http://127.0.0.1:23551#subscription"))
	}))
	defer sub.Close()
	source := savedSubscription(t, fx, sub.URL)
	old := "http://127.0.0.1:23550#old-disabled"
	best := "http://127.0.0.1:23550#enabled-representative"
	fx.server.admin.deps.Exit.MergeNodes([]exitpool.Node{{RawURI: old, Disabled: true}, {RawURI: best}})
	if len(fx.server.admin.deps.Exit.LoadNodes()) != 2 {
		t.Fatal("fixture did not retain preexisting duplicates")
	}
	runSubscriptionRound(t, fx, []db.SubscriptionSource{source})
	nodes := fx.server.admin.deps.Exit.LoadNodes()
	if len(nodes) != 2 || calls.Load() != 2 {
		t.Fatalf("duplicate nodes were probed: nodes=%d probes=%d", len(nodes), calls.Load())
	}
	for _, n := range nodes {
		if n.RawURI == old {
			t.Fatal("dedup ran after enabling: kept old disabled duplicate")
		}
	}
	counts, err := fx.store.ProbeCounts()
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range counts {
		if count.Total != 1 {
			t.Fatalf("same connection probed more than once: %+v", count)
		}
	}
}

func TestFetchSubscriptionNodes_EntryPool(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	allowLoopbackSubscriptionForTest = true
	t.Cleanup(func() { allowLoopbackSubscriptionForTest = false })

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("http://192.0.2.1:8080#sub-a\nhttp://192.0.2.2:8080#sub-b"))
	}))
	defer subSrv.Close()

	newAdm := func(t *testing.T, td *trackingDialer) *AdminHandler {
		t.Helper()
		fx := newSubscriptionFixture(t, config.DefaultConfig(), nil)
		fx.server.admin.deps.Dialer = td
		fx.server.admin.vc = vertex.NewVertexAIClient(fx.server.admin.cfg, transport.NewNetworkClient(td), fx.server.admin.deps.Exit)
		return fx.server.admin
	}

	t.Run("entry_pool_available", func(t *testing.T) {
		td := &trackingDialer{}
		td.entryAddr.Store("127.0.0.1:10000")
		adm := newAdm(t, td)
		nodes, err := adm.fetchSubscriptionNodes(t.Context(), subSrv.URL+"/sub")
		if err != nil {
			t.Fatalf("fetchSubscriptionNodes failed: %v", err)
		}
		if len(nodes) != 2 {
			t.Fatalf("expected 2 nodes, got %d", len(nodes))
		}
	})

	t.Run("empty_pool_direct_fallback", func(t *testing.T) {
		td := &trackingDialer{}
		adm := newAdm(t, td)
		nodes, err := adm.fetchSubscriptionNodes(t.Context(), subSrv.URL+"/sub")
		if err != nil {
			t.Fatalf("fetchSubscriptionNodes failed: %v", err)
		}
		if len(nodes) != 2 {
			t.Fatalf("expected 2 nodes, got %d", len(nodes))
		}
	})
}

func TestSubscriptionMultiDailyTimesScheduleAndAPIRoundTrip(t *testing.T) {
	bj := time.FixedZone("UTC+8", 8*60*60)
	slots := []string{"18:30", "04:00", "12:00", "04:00"}

	// 1. 早于最早时间点 -> 当日 04:00
	t1 := nextSubscriptionRun(time.Date(2026, 12, 17, 3, 59, 59, 0, bj), slots)
	if !t1.Equal(time.Date(2026, 12, 17, 4, 0, 0, 0, bj)) {
		t.Fatalf("before first slot got %v", t1)
	}
	// 2. 恰好等于 04:00 -> 严格晚于 now 的下一个时间点 12:00
	t2 := nextSubscriptionRun(time.Date(2026, 12, 17, 4, 0, 0, 0, bj), slots)
	if !t2.Equal(time.Date(2026, 12, 17, 12, 0, 0, 0, bj)) {
		t.Fatalf("at 04:00 got %v, want 12:00", t2)
	}
	// 3. 介于 12:00 与 18:30 之间 -> 当日 18:30
	t3 := nextSubscriptionRun(time.Date(2026, 12, 17, 15, 20, 0, 0, bj), slots)
	if !t3.Equal(time.Date(2026, 12, 17, 18, 30, 0, 0, bj)) {
		t.Fatalf("between 12:00 and 18:30 got %v, want 18:30", t3)
	}
	// 4. 等于或晚于当日最后一个时间点 18:30 -> 跨午夜返回次日最早 04:00
	for _, hm := range [][2]int{{18, 30}, {23, 59}} {
		got := nextSubscriptionRun(time.Date(2026, 12, 17, hm[0], hm[1], 0, 0, bj), slots)
		want := time.Date(2026, 12, 18, 4, 0, 0, 0, bj)
		if !got.Equal(want) {
			t.Fatalf("after last slot (%02d:%02d) got %v, want %v", hm[0], hm[1], got, want)
		}
	}

	// 5. 验证 subscriptionSchedule.update 按 slices.Equal 重算 nextRun
	now := time.Date(2026, 12, 17, 5, 0, 0, 0, bj)
	var sched subscriptionSchedule
	sched.update(now, config.SubscriptionSettings{AutoRefresh: true, DailyTimes: []string{"04:00", "12:00"}})
	if !sched.nextRun.Equal(time.Date(2026, 12, 17, 12, 0, 0, 0, bj)) {
		t.Fatalf("initial schedule nextRun=%v", sched.nextRun)
	}
	// 相同时间点列表更新不应改动已有 nextRun（即使传入更晚的 now）
	sched.update(now.Add(8*time.Hour), config.SubscriptionSettings{AutoRefresh: true, DailyTimes: []string{"12:00", "04:00"}})
	if !sched.nextRun.Equal(time.Date(2026, 12, 17, 12, 0, 0, 0, bj)) {
		t.Fatalf("unchanged dailyTimes should not recompute nextRun: %v", sched.nextRun)
	}
	// 修改时间点列表立即重算 nextRun
	sched.update(now, config.SubscriptionSettings{AutoRefresh: true, DailyTimes: []string{"04:00", "08:30", "20:00"}})
	if !sched.nextRun.Equal(time.Date(2026, 12, 17, 8, 30, 0, 0, bj)) {
		t.Fatalf("updated dailyTimes did not recompute nextRun: %v", sched.nextRun)
	}

	// 6. 验证 GET/PUT /api/admin/subscriptions 与 PUT /api/admin/settings 多时间点读写及非法 400 拦截
	fx := newSubscriptionFixture(t, config.DefaultConfig(), nil)
	resetAdminSessions()
	ts := httptest.NewServer(fx.server.pipelineTestHandler())
	defer ts.Close()
	cookie := adminLogin(t, ts.URL)

	putSub := func(body map[string]any) *http.Response {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/admin/subscriptions", strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 空数组与非法时间必须返回 400
	for _, bad := range []map[string]any{
		{"daily_times": []string{}},
		{"daily_times": []string{"04:00", "24:00"}},
		{"daily_times": []string{"4:00"}},
		{"daily_time": "99:99"},
	} {
		r := putSub(bad)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %v, got %d", bad, r.StatusCode)
		}
	}

	// 保存乱序含重复的多时间点 -> 自动去重升序并同步 daily_time = daily_times[0]
	okResp := putSub(map[string]any{"auto_refresh": true, "daily_times": []string{"20:00", "06:30", "12:15", "06:30"}})
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/admin/subscriptions daily_times got %d", okResp.StatusCode)
	}

	getReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/admin/subscriptions", nil)
	getReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	var subView struct {
		Settings struct {
			AutoRefresh bool     `json:"auto_refresh"`
			DailyTime   string   `json:"daily_time"`
			DailyTimes  []string `json:"daily_times"`
		} `json:"settings"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&subView); err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if !subView.Settings.AutoRefresh || subView.Settings.DailyTime != "06:30" ||
		!slices.Equal(subView.Settings.DailyTimes, []string{"06:30", "12:15", "20:00"}) {
		t.Fatalf("GET /api/admin/subscriptions settings mismatch: %+v", subView.Settings)
	}

	// 向后兼容只传 daily_time 时同步更新 daily_times 为单元素数组
	compatResp := putSub(map[string]any{"daily_time": "09:45"})
	compatResp.Body.Close()
	if compatResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/admin/subscriptions single daily_time got %d", compatResp.StatusCode)
	}
	effSub := config.Subscription(fx.server.admin.cfg)
	if effSub.DailyTime != "09:45" || !slices.Equal(effSub.DailyTimes, []string{"09:45"}) {
		t.Fatalf("backward-compat single daily_time mismatch: %+v", effSub)
	}
}

func TestSubscriptionScheduleRecomputesOnTimezoneChange(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	shLoc, _, err := tz.Set("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC) // 上海 09:00，UTC 01:00
	settings := config.SubscriptionSettings{AutoRefresh: true, DailyTimes: []string{"08:00"}}

	var sched subscriptionSchedule
	sched.update(now, settings)
	wantSH := time.Date(2026, 12, 18, 8, 0, 0, 0, shLoc)
	if sched.timezone != "Asia/Shanghai" || !sched.nextRun.Equal(wantSH) {
		t.Fatalf("Shanghai schedule mismatch: tz=%q nextRun=%v want=%v", sched.timezone, sched.nextRun, wantSH)
	}

	// 热切到 UTC，即使 dailyTimes 未变，update 也必须立即重算为当日 UTC 08:00
	if _, _, err := tz.Set("UTC"); err != nil {
		t.Fatal(err)
	}
	sched.update(now, settings)
	wantUTC := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	if sched.timezone != "UTC" || !sched.nextRun.Equal(wantUTC) {
		t.Fatalf("UTC schedule did not recompute on tz change: tz=%q nextRun=%v want=%v", sched.timezone, sched.nextRun, wantUTC)
	}
}

func TestSubscriptionWorkerHotTimezoneChangeRecomputesImmediately(t *testing.T) {
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })
	if _, _, err := tz.Set("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.SubscriptionAutoRefresh = true
	cfg.SubscriptionDailyTimes = []string{"09:30"}
	cfg.SubscriptionDailyTime = "09:30"
	fx := newSubscriptionFixture(t, cfg, nil)

	stopWorker := fx.server.StartSubscriptionWorker(t.Context())
	defer stopWorker()

	waitForScheduleTZ := func(wantTZ string) time.Time {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			fx.server.admin.subscriptions.mu.Lock()
			gotTZ := fx.server.admin.subscriptions.scheduleTZ
			gotNext := fx.server.admin.subscriptions.scheduleNextRun
			fx.server.admin.subscriptions.mu.Unlock()
			if gotTZ == wantTZ && !gotNext.IsZero() {
				return gotNext
			}
			time.Sleep(15 * time.Millisecond)
		}
		fx.server.admin.subscriptions.mu.Lock()
		defer fx.server.admin.subscriptions.mu.Unlock()
		t.Fatalf("subscription worker did not switch schedule timezone to %q within 2s (got %q, nextRun=%v)",
			wantTZ, fx.server.admin.subscriptions.scheduleTZ, fx.server.admin.subscriptions.scheduleNextRun)
		return time.Time{}
	}

	shNext := waitForScheduleTZ("Asia/Shanghai")
	if shNext.Location().String() != "Asia/Shanghai" {
		t.Fatalf("initial nextRun location=%q, want Asia/Shanghai", shNext.Location().String())
	}

	// 通过 adminPutSettings 热切时区到 UTC，必须在远小于 10s ticker 内零竞态立即重算。
	w := httptest.NewRecorder()
	fx.server.admin.adminPutSettings(w, httptest.NewRequest(http.MethodPut, "/api/admin/settings",
		strings.NewReader(`{"settings":{"timezone":"UTC"}}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT timezone=UTC status=%d body=%s", w.Code, w.Body.String())
	}
	utcNext := waitForScheduleTZ("UTC")
	if utcNext.Location().String() != "UTC" || utcNext.Hour() != 9 || utcNext.Minute() != 30 {
		t.Fatalf("UTC nextRun mismatch: %v (loc=%s)", utcNext, utcNext.Location())
	}

	// 连续热切至 America/New_York，确认再次零竞态重算。
	w2 := httptest.NewRecorder()
	fx.server.admin.adminPutSettings(w2, httptest.NewRequest(http.MethodPut, "/api/admin/settings",
		strings.NewReader(`{"settings":{"timezone":"America/New_York"}}`)))
	if w2.Code != http.StatusOK {
		t.Fatalf("PUT timezone=America/New_York status=%d body=%s", w2.Code, w2.Body.String())
	}
	nyNext := waitForScheduleTZ("America/New_York")
	if nyNext.Location().String() != "America/New_York" || nyNext.Hour() != 9 || nyNext.Minute() != 30 {
		t.Fatalf("America/New_York nextRun mismatch: %v (loc=%s)", nyNext, nyNext.Location())
	}
}
