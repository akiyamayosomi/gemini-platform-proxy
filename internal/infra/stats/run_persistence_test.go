package stats

import (
	"bytes"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestRunSummarySurvivesDatabaseReopenAndManualReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(database)
	var first runCounter
	if err := first.initialize(store); err != nil {
		t.Fatal(err)
	}
	usd, cny := 1.25, 8.75
	first.record(db.UsageRecord{Success: true, PromptTokens: 20, CandidatesTokens: 40, TotalTokens: 60, TotalMs: 9000, UpstreamTTFBMs: 1000, AttemptTTFBMs: 500, UsageAccounting: db.UsageAccounting{CostUSD: &usd, CostCNY: &cny, CachedTokens: 10}})
	first.record(db.UsageRecord{StatusCode: 499, TotalMs: 2000})
	before := first.snapshot()
	if err := first.persist(); err != nil {
		t.Fatal(err)
	}
	database.Close()
	database, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store = db.NewUsageStore(database)
	var second runCounter
	if err := second.initialize(store); err != nil {
		t.Fatal(err)
	}
	after := second.snapshot()
	if after.Requests != 2 || after.Canceled != 1 || after.Since != before.Since || *after.CostUSD != usd || *after.CostCNY != cny || after.CachedTokens != 10 || *after.AvgTPS != 5 {
		t.Fatalf("lost state: %+v", after)
	}
	second.record(db.UsageRecord{Success: true, CandidatesTokens: 20, TotalMs: 5000, UpstreamTTFBMs: 1000, AttemptTTFBMs: 1500})
	after = second.snapshot()
	if math.Abs(*after.AvgTPS-5) > 1e-9 || after.AvgTotalMs != float64(16000)/3 || after.AvgUpstreamTTFBMs != 1000 || after.AvgAttemptTTFBMs != 1000 {
		t.Fatal("restored averages used wrong sample counts", after)
	}
	if _, err := second.resetChecked(false); err != nil {
		t.Fatal(err)
	}
	var third runCounter
	if err := third.initialize(store); err != nil {
		t.Fatal(err)
	}
	if got := third.snapshot(); got.Requests != 0 || got.AvgTPS != nil || got.CostUSD != nil {
		t.Fatal("reset did not survive restart", got)
	}
}

func TestPublicRunSnapshotExcludesPersonalAcrossPersistLegacyAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dual_ledger.db")
	dbA, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbA.Close() }()
	dbB, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := db.NewUsageStore(dbA)
	storeB := db.NewUsageStore(dbB)

	// 1. 不含 personal 字段的 run_summary 快照：加载后全部计入公开统计。
	legacyJSON := `{"version":1,"summary":{"since":1700000000000,"revision":3,"requests":1,"success":1,"prompt_tokens":10,"candidates_tokens":20,"total_tokens":30,"tps_samples":1,"tps_output_tokens":20,"tps_output_ms":2000,"priced_requests":1,"cny_requests":1},"total_ms":3000,"upstream_ms":1000,"upstream_count":1,"attempt_ms":800,"attempt_count":1,"cost_usd":1.0,"cost_cny":7.0}`
	if err := storeA.SaveRunSummary([]byte(legacyJSON)); err != nil {
		t.Fatal(err)
	}

	var procA, procB runCounter
	if err := procA.initialize(storeA); err != nil {
		t.Fatal(err)
	}
	if err := procB.initialize(storeB); err != nil {
		t.Fatal(err)
	}
	if pub := procA.publicSnapshot(); pub.Requests != 1 || pub.TotalTokens != 30 || pub.CostUSD == nil || *pub.CostUSD != 1.0 {
		t.Fatalf("legacy checkpoint public snapshot mismatch: %+v", pub)
	}

	// 2. procA 记录 2 条个人直连请求（1 成功 + 1 取消），procB 记录 1 条公开请求 + 1 条个人直连请求。
	pUSD, pCNY := 5.0, 35.0
	procA.record(db.UsageRecord{
		PersonalDirect:   true,
		Success:          true,
		PromptTokens:     100,
		CandidatesTokens: 300,
		TotalTokens:      400,
		TotalMs:          4000,
		UpstreamTTFBMs:   1000,
		AttemptTTFBMs:    900,
		UsageAccounting:  db.UsageAccounting{CostUSD: &pUSD, CostCNY: &pCNY, CachedTokens: 50},
	})
	procA.record(db.UsageRecord{
		PersonalDirect: true,
		Success:        false,
		StatusCode:     499,
		TotalMs:        1000,
	})
	pubUSD, pubCNY := 2.0, 14.0
	procB.record(db.UsageRecord{
		PersonalDirect:   false,
		Success:          true,
		PromptTokens:     30,
		CandidatesTokens: 60,
		TotalTokens:      90,
		TotalMs:          5000,
		UpstreamTTFBMs:   1000,
		AttemptTTFBMs:    1200,
		UsageAccounting:  db.UsageAccounting{CostUSD: &pubUSD, CostCNY: &pubCNY, CachedTokens: 15},
	})
	procB.record(db.UsageRecord{
		PersonalDirect:   true,
		Success:          true,
		PromptTokens:     50,
		CandidatesTokens: 50,
		TotalTokens:      100,
		TotalMs:          2000,
		UpstreamTTFBMs:   500,
		UsageAccounting:  db.UsageAccounting{CostUSD: &pUSD, CostCNY: &pCNY},
	})

	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	if err := procB.persist(); err != nil {
		t.Fatal(err)
	}

	// 3. 重新打开新计数实例验证持久化恢复后的总账 vs 公开账本。
	var verify runCounter
	if err := verify.initialize(storeA); err != nil {
		t.Fatal(err)
	}
	total := verify.snapshot()
	pub := verify.publicSnapshot()
	if total.Requests != 5 || total.Success != 4 || total.Errors != 1 || total.Canceled != 1 || total.TotalTokens != 620 {
		t.Fatalf("unexpected total snapshot: %+v", total)
	}
	// 公开账本应仅含 legacy(1) + procB公开(1) = 2 条成功请求，tokens=30+90=120，costUSD=1+2=3，costCNY=7+14=21
	if pub.Requests != 2 || pub.Success != 2 || pub.Errors != 0 || pub.Canceled != 0 || pub.TotalTokens != 120 || pub.CachedTokens != 15 {
		t.Fatalf("personal traffic leaked into public snapshot: %+v", pub)
	}
	if pub.CostUSD == nil || math.Abs(*pub.CostUSD-3.0) > 1e-9 || pub.CostCNY == nil || math.Abs(*pub.CostCNY-21.0) > 1e-9 {
		t.Fatalf("public cost mismatch: usd=%v cny=%v", pub.CostUSD, pub.CostCNY)
	}
	// 公开 TPS: tokens = 20 + 60 = 80, outputMs = 2000 + (5000-1000) = 6000 => 80*1000/6000 = 13.3333...
	if pub.AvgTPS == nil || math.Abs(*pub.AvgTPS-80000.0/6000.0) > 1e-6 || pub.AvgTotalMs != 4000 || pub.AvgUpstreamTTFBMs != 1000 || pub.AvgAttemptTTFBMs != 1000 {
		t.Fatalf("public averages mismatch: %+v", pub)
	}

	// 4. Reset 清零双账本后，仅写入个人直连请求时 PublicRunSnapshot 必须全零且无指针残留。
	if _, err := verify.resetChecked(false); err != nil {
		t.Fatal(err)
	}
	verify.record(db.UsageRecord{
		PersonalDirect:   true,
		Success:          true,
		PromptTokens:     10,
		CandidatesTokens: 20,
		TotalTokens:      30,
		TotalMs:          2000,
		UpstreamTTFBMs:   500,
		UsageAccounting:  db.UsageAccounting{CostUSD: &pUSD, CostCNY: &pCNY},
	})
	if verify.snapshot().Requests != 1 {
		t.Fatalf("admin total run should see personal request: %+v", verify.snapshot())
	}
	zeroPub := verify.publicSnapshot()
	if zeroPub.Requests != 0 || zeroPub.TotalTokens != 0 || zeroPub.AvgTPS != nil || zeroPub.CostUSD != nil || zeroPub.CostCNY != nil || zeroPub.AvgTotalMs != 0 {
		t.Fatalf("public run snapshot must remain zero when only personal requests ran: %+v", zeroPub)
	}
}

type testRunSummaryStore struct {
	mu      sync.Mutex
	data    []byte
	fail    bool
	entered chan struct{}
	release chan struct{}
}

func (s *testRunSummaryStore) LoadRunSummary() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.data...), nil
}
func (s *testRunSummaryStore) SaveRunSummary(data []byte) error {
	if s.entered != nil {
		s.entered <- struct{}{}
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("test storage failure")
	}
	s.data = append([]byte(nil), data...)
	return nil
}

func TestRunSummaryFailedResetAndCorruptLoadPreserveData(t *testing.T) {
	store := &testRunSummaryStore{}
	var c runCounter
	if err := c.initialize(store); err != nil {
		t.Fatal(err)
	}
	c.record(db.UsageRecord{Success: true})
	if err := c.persist(); err != nil {
		t.Fatal(err)
	}
	original, _ := store.LoadRunSummary()
	store.fail = true
	if _, err := c.resetChecked(false); err == nil {
		t.Fatal("failed reset accepted")
	}
	if c.snapshot().Requests != 1 {
		t.Fatal("failed reset erased memory")
	}
	preserved, _ := store.LoadRunSummary()
	if !bytes.Equal(original, preserved) {
		t.Fatal("failed reset changed stored state")
	}
	store.data = []byte("corrupt")
	if err := c.initialize(store); err == nil {
		t.Fatal("corrupt state silently replaced")
	}
	if c.snapshot().Requests != 1 || string(store.data) != "corrupt" {
		t.Fatal("corrupt load destroyed original state")
	}
}

func TestRunSummaryCheckpointCannotOverwriteConcurrentReset(t *testing.T) {
	store := &testRunSummaryStore{entered: make(chan struct{}), release: make(chan struct{})}
	var c runCounter
	if err := c.initialize(store); err != nil {
		t.Fatal(err)
	}
	c.record(db.UsageRecord{Success: true})
	saved := make(chan error, 1)
	go func() { saved <- c.persist() }()
	<-store.entered
	reset := make(chan error, 1)
	go func() { _, err := c.resetChecked(false); reset <- err }()
	store.release <- struct{}{}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	<-store.entered
	store.release <- struct{}{}
	if err := <-reset; err != nil {
		t.Fatal(err)
	}
	var restored runCounter
	if err := restored.initialize(store); err != nil {
		t.Fatal(err)
	}
	if restored.snapshot().Requests != 0 {
		t.Fatal("stale checkpoint resurrected pre-reset counts")
	}
}

func TestStatsCloseFlushesSummaryWithoutWaitingForTimer(t *testing.T) {
	Close()
	database, err := db.Open(filepath.Join(t.TempDir(), "close.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	if err := Init(store); err != nil {
		t.Fatal(err)
	}
	Record(db.UsageRecord{ReqID: "finished", Success: true, TotalMs: 12})
	since := RunSnapshot().Since
	Close()
	if err := Init(store); err != nil {
		t.Fatal(err)
	}
	defer Close()
	if got := RunSnapshot(); got.Requests != 1 || got.Since != since {
		t.Fatal("normal restart reset statistics", got)
	}
}

func TestRunSummaryMultiProcessDeltaMergeNoOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bluegreen_summary.db")
	dbA, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := db.NewUsageStore(dbA)
	storeB := db.NewUsageStore(dbB)

	var procA, procB runCounter
	if err := procA.initialize(storeA); err != nil {
		t.Fatal(err)
	}
	usd1, cny1 := 0.5, 3.5
	procA.record(db.UsageRecord{
		Success:          true,
		PromptTokens:     100,
		CandidatesTokens: 200,
		TotalTokens:      300,
		TotalMs:          5000,
		UpstreamTTFBMs:   1000,
		AttemptTTFBMs:    400,
		UsageAccounting: db.UsageAccounting{
			Channel:         "express",
			CostUSD:         &usd1,
			CostCNY:         &cny1,
			CachedTokens:    30,
			ThoughtTokens:   20,
			ToolInputTokens: 10,
		},
	})
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}

	// 进程 B 在切换窗口启动，载入同一周期快照
	if err := procB.initialize(storeB); err != nil {
		t.Fatal(err)
	}
	if procB.snapshot().Since != procA.snapshot().Since || procB.snapshot().Requests != 1 {
		t.Fatalf("procB init mismatch: A=%+v B=%+v", procA.snapshot(), procB.snapshot())
	}

	// 双进程并发写入不同请求并交错刷盘，绝不能互相覆盖
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		usdA, cnyA := 0.25, 1.75
		for i := 0; i < 4; i++ {
			procA.record(db.UsageRecord{
				Success:          true,
				PromptTokens:     10,
				CandidatesTokens: 50,
				TotalTokens:      60,
				TotalMs:          3000,
				UpstreamTTFBMs:   500,
				AttemptTTFBMs:    200,
				UsageAccounting: db.UsageAccounting{
					CostUSD:         &usdA,
					CostCNY:         &cnyA,
					CachedTokens:    5,
					ThoughtTokens:   2,
					ToolInputTokens: 1,
				},
			})
			if err := procA.persist(); err != nil {
				t.Errorf("procA persist: %v", err)
			}
		}
		// 1 条取消的 unpriced express 请求
		procA.record(db.UsageRecord{
			Success:         false,
			StatusCode:      499,
			TotalMs:         1000,
			UsageAccounting: db.UsageAccounting{Channel: "express"},
		})
		if err := procA.persist(); err != nil {
			t.Errorf("procA final persist: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		usdB, cnyB := 0.10, 0.70
		for i := 0; i < 5; i++ {
			procB.record(db.UsageRecord{
				Success:          true,
				PromptTokens:     20,
				CandidatesTokens: 100,
				TotalTokens:      120,
				TotalMs:          6000,
				UpstreamTTFBMs:   1000,
				AttemptTTFBMs:    600,
				UsageAccounting: db.UsageAccounting{
					CostUSD:         &usdB,
					CostCNY:         &cnyB,
					CachedTokens:    4,
					ThoughtTokens:   3,
					ToolInputTokens: 2,
				},
			})
			if err := procB.persist(); err != nil {
				t.Errorf("procB persist: %v", err)
			}
		}
		// 1 条普通失败
		procB.record(db.UsageRecord{
			Success:    false,
			StatusCode: 502,
			TotalMs:    2000,
		})
		if err := procB.persist(); err != nil {
			t.Errorf("procB final persist: %v", err)
		}
	}()
	wg.Wait()

	// 各自再执行一次空增量同步，确保两边内存均吸收对方最后一次刷盘结果
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	if err := procB.persist(); err != nil {
		t.Fatal(err)
	}

	var verifier runCounter
	if err := verifier.initialize(storeA); err != nil {
		t.Fatal(err)
	}

	// 预期汇总：
	// Requests: 1 + 5 + 6 = 12, Success: 1 + 4 + 5 = 10, Errors: 2, Canceled: 1
	// PromptTokens: 100 + 40 + 100 = 240
	// CandidatesTokens: 200 + 200 + 500 = 900
	// TotalTokens: 300 + 240 + 600 = 1140
	// CachedTokens: 30 + 20 + 20 = 70
	// ThoughtTokens: 20 + 8 + 15 = 43
	// ToolInputTokens: 10 + 4 + 10 = 24
	// CostUSD: 0.5 + 4*0.25 + 5*0.10 = 2.0, PricedRequests: 10, UnpricedExpressRequests: 1
	// CostCNY: 3.5 + 4*1.75 + 5*0.70 = 14.0, CNYRequests: 10
	// TotalMs: 5000 + 4*3000 + 1000 + 5*6000 + 2000 = 50000 -> avg = 50000/12
	// UpstreamTTFBMs: (1000 + 4*500 + 5*1000) / 10 = 8000 / 10 = 800
	// AttemptTTFBMs: (400 + 4*200 + 5*600) / 10 = 4200 / 10 = 420
	// TPS: samples=10, outputTokens=900, outputMs=4000 + 4*2500 + 5*5000 = 39000 -> avg = 900*1000/39000
	for name, got := range map[string]RunSummary{
		"verifier": verifier.snapshot(),
		"procA":    procA.snapshot(),
		"procB":    procB.snapshot(),
	} {
		if got.Requests != 12 || got.Success != 10 || got.Errors != 2 || got.Canceled != 1 {
			t.Fatalf("%s counts wrong: %+v", name, got)
		}
		if got.PromptTokens != 240 || got.CandidatesTokens != 900 || got.TotalTokens != 1140 {
			t.Fatalf("%s tokens wrong: %+v", name, got)
		}
		if got.CachedTokens != 70 || got.ThoughtTokens != 43 || got.ToolInputTokens != 24 {
			t.Fatalf("%s extra tokens wrong: %+v", name, got)
		}
		if got.PricedRequests != 10 || got.CNYRequests != 10 || got.UnpricedExpressRequests != 1 {
			t.Fatalf("%s pricing counts wrong: %+v", name, got)
		}
		if got.CostUSD == nil || math.Abs(*got.CostUSD-2.0) > 1e-9 || got.CostCNY == nil || math.Abs(*got.CostCNY-14.0) > 1e-9 {
			t.Fatalf("%s cost wrong: %+v", name, got)
		}
		if math.Abs(got.AvgTotalMs-50000.0/12) > 1e-9 || math.Abs(got.AvgUpstreamTTFBMs-800) > 1e-9 || math.Abs(got.AvgAttemptTTFBMs-420) > 1e-9 {
			t.Fatalf("%s latency avgs wrong: %+v", name, got)
		}
		if got.TPSSamples != 10 || got.TPSOutputTokens != 900 || got.TPSOutputMs != 39000 || got.AvgTPS == nil || math.Abs(*got.AvgTPS-900000.0/39000) > 1e-9 {
			t.Fatalf("%s TPS wrong: %+v", name, got)
		}
	}
}

func TestRunSummaryCrossProcessResetDiscardsStaleDelta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cross_reset.db")
	dbA, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := db.NewUsageStore(dbA)
	storeB := db.NewUsageStore(dbB)

	var procA, procB runCounter
	if err := procA.initialize(storeA); err != nil {
		t.Fatal(err)
	}
	procA.record(db.UsageRecord{Success: true, TotalTokens: 10})
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	if err := procB.initialize(storeB); err != nil {
		t.Fatal(err)
	}

	// 旧进程 A 产生未刷盘旧周期增量
	for i := 0; i < 5; i++ {
		procA.record(db.UsageRecord{Success: true, TotalTokens: 100})
	}

	// 管理员在新进程 B 点击重置，随后新周期记录 1 条并落盘
	resetSnap, err := procB.resetChecked(false)
	if err != nil {
		t.Fatal(err)
	}
	procB.record(db.UsageRecord{Success: true, TotalTokens: 7})
	if err := procB.persist(); err != nil {
		t.Fatal(err)
	}

	// 旧进程 A 刷盘时发现 DB Since 更新，必须丢弃旧周期 delta 并同步到新周期
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	gotA := procA.snapshot()
	if gotA.Since != resetSnap.Since || gotA.Requests != 1 || gotA.TotalTokens != 7 {
		t.Fatalf("procA did not adopt reset window: got %+v, want since=%d reqs=1 tokens=7", gotA, resetSnap.Since)
	}

	// 同步后进程 A 新完成的请求应计入新周期
	procA.record(db.UsageRecord{Success: true, TotalTokens: 3})
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	var verifier runCounter
	if err := verifier.initialize(storeB); err != nil {
		t.Fatal(err)
	}
	gotDB := verifier.snapshot()
	if gotDB.Since != resetSnap.Since || gotDB.Requests != 2 || gotDB.TotalTokens != 10 {
		t.Fatalf("DB after post-reset record wrong: %+v", gotDB)
	}
}

func TestStatsFlushNowActiveCountAndRetentionToggle(t *testing.T) {
	Close()
	t.Cleanup(func() {
		SetRetentionEnabled(true)
		Close()
	})

	// 默认启用，且 Init 前设为 false 不应被 Init 覆盖
	if retentionDisabled.Load() {
		t.Fatal("retention should be enabled by default")
	}
	SetRetentionEnabled(false)
	if !retentionDisabled.Load() {
		t.Fatal("SetRetentionEnabled(false) did not take effect")
	}

	path := filepath.Join(t.TempDir(), "flush_now.db")
	dbMain, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbMain.Close() }()

	dbPeer, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbPeer.Close() }()

	storeMain := db.NewUsageStore(dbMain)
	storePeer := db.NewUsageStore(dbPeer)
	if err := Init(storeMain); err != nil {
		t.Fatal(err)
	}
	if !retentionDisabled.Load() {
		t.Fatal("Init overwrote SetRetentionEnabled(false)")
	}
	SetRetentionEnabled(true)
	if retentionDisabled.Load() {
		t.Fatal("SetRetentionEnabled(true) did not take effect")
	}

	if got := ActiveCount(); got != 0 {
		t.Fatalf("initial ActiveCount = %d, want 0", got)
	}
	StartReq("r-1", "gemini-pro", "u1", "k1", true)
	StartReq("r-2", "gemini-pro", "u2", "k2", true)
	if got := ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount with 2 active = %d, want 2", got)
	}
	// 标记 FinishedAt != 0 的条目不应计入 ActiveCount
	UpdateReq("r-1", func(a *ActiveRequest) { a.FinishedAt = 123456 })
	if got := ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after FinishedAt set = %d, want 1", got)
	}
	StopReq("r-1")
	StopReq("r-2")
	if got := ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after stop = %d, want 0", got)
	}

	// Record 后不等待 3s 定时器和 Close，调用 FlushNow 必须立即落库并可被另一连接读取
	Record(db.UsageRecord{ReqID: "flush-1", Success: true, TotalTokens: 42, TotalMs: 120})
	if err := FlushNow(); err != nil {
		t.Fatalf("FlushNow: %v", err)
	}

	var peerCounter runCounter
	if err := peerCounter.initialize(storePeer); err != nil {
		t.Fatal(err)
	}
	if snap := peerCounter.snapshot(); snap.Requests != 1 || snap.TotalTokens != 42 {
		t.Fatalf("peer did not see FlushNow run_summary: %+v", snap)
	}
	agg, err := storePeer.Aggregate(0, 1<<60)
	if err != nil {
		t.Fatal(err)
	}
	if agg.Requests != 1 || agg.TotalTokens != 42 {
		t.Fatalf("peer did not see FlushNow usage_log: %+v", agg)
	}
}

func TestRunSummaryConcurrentEmptyBootstrapDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty_bootstrap.db")
	dbA, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbA.Close() }()

	dbB, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbB.Close() }()

	storeA := db.NewUsageStore(dbA)
	storeB := db.NewUsageStore(dbB)

	// 两个进程在空库时先后初始化（此时均未落盘），人为确保 B 的默认 Since 晚于 A
	var procA, procB runCounter
	if err := procA.initialize(storeA); err != nil {
		t.Fatal(err)
	}
	if err := procB.initialize(storeB); err != nil {
		t.Fatal(err)
	}
	procB.mu.Lock()
	procB.summary.Since = procA.summary.Since + 50
	procB.mu.Unlock()

	// A 先处理请求并落盘权威窗口
	procA.record(db.UsageRecord{Success: true, TotalTokens: 100})
	if err := procA.persist(); err != nil {
		t.Fatal(err)
	}
	// B（如 Standby 无请求）随后刷盘，绝不能用临时默认 Since 覆盖 A 的统计
	if err := procB.persist(); err != nil {
		t.Fatal(err)
	}
	gotB := procB.snapshot()
	if gotB.Since != procA.snapshot().Since || gotB.Requests != 1 || gotB.TotalTokens != 100 {
		t.Fatalf("late bootstrap overwrote authoritative window: got %+v, want since=%d reqs=1 tokens=100", gotB, procA.snapshot().Since)
	}
}
