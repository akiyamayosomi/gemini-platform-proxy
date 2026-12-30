package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
	"log"
	"slices"
	"sync"
	"time"
)

type subscriptionCoordinator struct {
	mu              sync.Mutex
	sourceMu        sync.Mutex
	ctx             context.Context
	closed          bool
	started         bool
	autoCancel      context.CancelFunc
	wakeCh          chan struct{}
	scheduleTZ      string
	scheduleNextRun time.Time
	wg              sync.WaitGroup
}

func newSubscriptionCoordinator() *subscriptionCoordinator {
	return &subscriptionCoordinator{
		ctx:    context.Background(),
		wakeCh: make(chan struct{}, 1),
	}
}

// notifySubscriptionSchedule 在时区或配置热更新生效后主动唤醒订阅调度协程，避免与 WriteSettings 先广播产生竞态窗口。
func (adm *AdminHandler) notifySubscriptionSchedule() {
	if adm == nil || adm.subscriptions == nil {
		return
	}
	c := adm.subscriptions
	c.mu.Lock()
	ch := c.wakeCh
	c.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (adm *AdminHandler) subscriptionContext() context.Context {
	if adm.subscriptions == nil {
		return context.Background()
	}
	adm.subscriptions.mu.Lock()
	defer adm.subscriptions.mu.Unlock()
	return adm.subscriptions.ctx
}
func (adm *AdminHandler) beginNodeTestTask(parent context.Context, total int) (context.Context, func(), bool) {
	if !adm.deps.Exit.StartTestProgress(total) {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	unblock := context.AfterFunc(ctx, adm.deps.Exit.ResumeTestProgress)
	testAllMu.Lock()
	testAllGen++
	generation := testAllGen
	testAllCancel = cancel
	testAllMu.Unlock()
	var once sync.Once
	finish := func() {
		once.Do(func() {
			cancel()
			unblock()
			testAllMu.Lock()
			if testAllGen == generation {
				testAllCancel = nil
			}
			testAllMu.Unlock()
			adm.deps.Exit.FinishTestProgress()
		})
	}
	return ctx, finish, true
}
func batchTestBudget(count int, s config.BatchTestSettings) time.Duration {
	width := max(1, min(s.Concurrency, nodeSpeedParallel))
	rounds := count / width
	if count%width != 0 {
		rounds++
	}
	stageBudget := max(config.Duration(s.TimeoutSeconds, time.Second), 2*nodeSpeedSampleTimeout)
	budget := config.Duration(config.Multiply(rounds, 2), stageBudget)
	if budget < time.Duration(1<<63-1)-2*time.Minute {
		budget += 2 * time.Minute
	}
	if budget < 5*time.Minute {
		budget = 5 * time.Minute
	}
	return budget
}

func nextSubscriptionRun(now time.Time, dailyTimes []string) time.Time {
	normalized := config.NormalizeSubscriptionDailyTimes(dailyTimes, "")
	loc := tz.Location()
	local := now.In(loc)
	for _, slot := range normalized {
		hm, _ := time.Parse("15:04", slot)
		candidate := time.Date(local.Year(), local.Month(), local.Day(),
			hm.Hour(), hm.Minute(), 0, 0, loc)
		if candidate.After(local) {
			return candidate
		}
	}
	firstHM, _ := time.Parse("15:04", normalized[0])
	return time.Date(local.Year(), local.Month(), local.Day(),
		firstHM.Hour(), firstHM.Minute(), 0, 0, loc).AddDate(0, 0, 1)
}

type subscriptionSchedule struct {
	dailyTimes []string
	timezone   string
	nextRun    time.Time
	pending    []db.SubscriptionSource
}

func (schedule *subscriptionSchedule) update(now time.Time, settings config.SubscriptionSettings) {
	if !settings.AutoRefresh {
		*schedule = subscriptionSchedule{}
		return
	}
	times := config.NormalizeSubscriptionDailyTimes(settings.DailyTimes, settings.DailyTime)
	curTZ := tz.Name()
	if !slices.Equal(schedule.dailyTimes, times) || schedule.timezone != curTZ || schedule.nextRun.IsZero() {
		*schedule = subscriptionSchedule{
			dailyTimes: slices.Clone(times),
			timezone:   curTZ,
			nextRun:    nextSubscriptionRun(now, times),
		}
	}
}

func (schedule *subscriptionSchedule) runDue(adm *AdminHandler, now time.Time) {
	if schedule.nextRun.IsZero() || now.Before(schedule.nextRun) {
		return
	}
	if schedule.pending == nil {
		sources, err := adm.deps.Stats.Subscriptions()
		if err != nil {
			log.Printf("[Subscriptions] 读取订阅源失败: %v", err)
			return
		}
		schedule.pending = sources[:0]
		for _, source := range sources {
			if source.Enabled {
				schedule.pending = append(schedule.pending, source)
			}
		}
	}
	if len(schedule.pending) == 0 || adm.startSubscriptionJob(schedule.pending, true) {
		schedule.pending = nil
		schedule.nextRun = nextSubscriptionRun(now, schedule.dailyTimes)
	}
}

func configChangeSignal(cfg config.ConfigProvider) <-chan struct{} {
	if notifier, ok := cfg.(interface{ ConfigChanges() <-chan struct{} }); ok {
		return notifier.ConfigChanges()
	}
	return nil
}

// StartSubscriptionWorker 启动定时订阅刷新任务协程。
func (s *Server) StartSubscriptionWorker(parent context.Context) func() {
	if s.admin.deps.Stats == nil || s.admin.deps.Exit == nil {
		return func() {}
	}
	c := s.admin.subscriptions
	ctx, cancel := context.WithCancel(parent)
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		cancel()
		return func() {}
	}
	c.started = true
	c.ctx = ctx
	c.closed = false
	if c.wakeCh == nil {
		c.wakeCh = make(chan struct{}, 1)
	}
	wakeCh := c.wakeCh
	c.mu.Unlock()
	recordSchedule := func(sc subscriptionSchedule) {
		c.mu.Lock()
		c.scheduleTZ = sc.timezone
		c.scheduleNextRun = sc.nextRun
		c.mu.Unlock()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		var schedule subscriptionSchedule
		changes := configChangeSignal(s.admin.cfg)
		schedule.update(time.Now(), config.Subscription(s.admin.cfg))
		recordSchedule(schedule)
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
				changes = configChangeSignal(s.admin.cfg)
			case <-wakeCh:
			case <-ticker.C:
			}
			settings := config.Subscription(s.admin.cfg)
			now := time.Now()
			schedule.update(now, settings)
			recordSchedule(schedule)
			if !settings.AutoRefresh {
				s.admin.cancelAutomaticSubscription()
				continue
			}
			schedule.runDue(s.admin, now)
			recordSchedule(schedule)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			c.closed = true
			cancel()
			c.mu.Unlock()
			<-done
			c.wg.Wait()
		})
	}
}
func (adm *AdminHandler) startSubscriptionJob(sources []db.SubscriptionSource, automatic ...bool) bool {
	if len(sources) == 0 || adm.deps.Stats == nil || adm.subscriptions == nil {
		return false
	}
	c := adm.subscriptions
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil {
		return false
	}
	isAuto := len(automatic) > 0 && automatic[0]
	if isAuto && !config.Subscription(adm.cfg).AutoRefresh {
		return false
	}
	parent, cancelJob := context.WithCancel(c.ctx)
	ctx, finish, ok := adm.beginNodeTestTask(parent, 0)
	if !ok {
		cancelJob()
		return false
	}
	if isAuto {
		c.autoCancel = cancelJob
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if isAuto {
				c.mu.Lock()
				c.autoCancel = nil
				c.mu.Unlock()
			}
			cancelJob()
			finish()
		}()
		defer func() {
			for _, row := range sources {
				_ = adm.deps.Stats.FinishSubscriptionSchedule(row)
			}
		}()
		if err := adm.runSubscriptionRefresh(ctx, sources); err != nil && ctx.Err() == nil {
			adm.deps.Exit.SetTestError("订阅任务失败：" + err.Error())
			log.Printf("[Subscriptions] 任务失败: %v", err)
		}
	}()
	return true
}
func (adm *AdminHandler) runSubscriptionRefresh(ctx context.Context, sources []db.SubscriptionSource) error {
	settings := config.Subscription(adm.cfg)
	counts, err := adm.deps.Stats.ProbeCounts()
	if err != nil {
		return err
	}
	succeeded := 0
	for _, source := range sources {
		if ctx.Err() != nil || adm.deps.Exit.CheckTestControl() {
			return ctx.Err()
		}
		if !adm.deps.Stats.SubscriptionCurrent(source) {
			continue
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		parsed, err := adm.fetchSubscriptionNodes(fetchCtx, source.URL)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if adm.deps.Exit.CheckTestControl() {
			return ctx.Err()
		}
		if err != nil {
			msg := safeSubscriptionError(err, source.URL)
			_ = adm.deps.Stats.RecordSubscriptionFetch(source, 0, msg)
			log.Printf("[Subscriptions] source=%d 拉取失败", source.ID)
			continue
		}
		nodes := make([]exitpool.Node, 0, len(parsed))
		for _, n := range parsed {
			if settings.DeleteThreshold > 0 && counts[adm.probeIdentity(n.RawURI)].Retired {
				continue
			}
			if settings.EnableAndTest {
				n.Disabled = true
			}
			nodes = append(nodes, n)
		}
		c := adm.subscriptions
		c.sourceMu.Lock()
		if !adm.deps.Stats.SubscriptionCurrent(source) {
			c.sourceMu.Unlock()
			continue
		}
		if _, err := adm.deps.Exit.MergeSubscriptionNodes(nodes); err != nil {
			c.sourceMu.Unlock()
			_ = adm.deps.Stats.RecordSubscriptionFetch(source, 0, "节点入库失败，原节点保留")
			return err
		}
		adm.markUnsupportedImports(nodes)
		if err := adm.deps.Stats.RecordSubscriptionFetch(source, len(nodes), ""); err != nil {
			c.sourceMu.Unlock()
			return err
		}
		c.sourceMu.Unlock()
		succeeded++
		log.Printf("[Subscriptions] source=%d 拉取完成，解析 %d，导入 %d", source.ID, len(parsed), len(nodes))
	}
	if succeeded == 0 || !settings.EnableAndTest || ctx.Err() != nil {
		return nil
	}
	if adm.deps.Exit.CheckTestControl() {
		return ctx.Err()
	}
	removed, err := adm.deps.Exit.DedupNodesChecked()
	if err != nil {
		return fmt.Errorf("启用测速前去重失败: %w", err)
	}
	log.Printf("[Subscriptions] 启用测速前去重完成，移除 %d 个重复节点", removed)
	if ctx.Err() != nil || adm.deps.Exit.CheckTestControl() {
		return ctx.Err()
	}
	nodes := adm.deps.Exit.LoadNodes()
	adm.deps.Exit.SetTestProgressTotal(len(nodes))
	probeCtx, cancel := context.WithTimeout(ctx, batchTestBudget(len(nodes), adm.batchTestSettings()))
	defer cancel()
	adm.runBatchNodeProbes(probeCtx, nodes, adm.batchTestSettings(), true)
	return nil
}

type probeResult struct {
	URI   string
	OK    bool
	Claim exitpool.NodeProbe
}

func (adm *AdminHandler) probeIdentity(uri string) string {
	if adm.deps.IR != nil {
		if key, ok := transport.NewIdentityResolver(adm.deps.IR).Identity(uri); ok {
			return key
		}
	}
	digest := sha256.Sum256([]byte(uri))
	return "raw:" + hex.EncodeToString(digest[:])
}
func (adm *AdminHandler) recordProbeResults(results []probeResult) error {
	if adm.deps.Stats == nil || len(results) == 0 {
		return nil
	}
	settings := config.Subscription(adm.cfg)
	measurements := make([]db.ProbeMeasurement, 0, len(results))
	keys := make(map[string]string, len(results))
	for _, r := range results {
		key := adm.probeIdentity(r.URI)
		keys[r.URI] = key
		measurements = append(measurements, db.ProbeMeasurement{Identity: key, OK: r.OK})
	}
	candidates, err := adm.deps.Stats.RecordProbeMeasurements(measurements, settings.DeleteThreshold, settings.DeleteMode)
	if err != nil {
		return err
	}
	claims := []exitpool.NodeProbe{}
	for _, result := range results {
		if !result.OK && candidates[keys[result.URI]] {
			claims = append(claims, result.Claim)
		}
	}
	removed := adm.deps.Exit.DeleteFailedProbes(claims)
	retired := make([]string, 0, len(removed))
	for _, uri := range removed {
		retired = append(retired, keys[uri])
	}
	if err := adm.deps.Stats.RetireProbeIdentities(retired); err != nil {
		return fmt.Errorf("测速计数已保存，清理记录保存失败: %w", err)
	}
	if len(removed) > 0 {
		log.Printf("[Probe] 测速失败达到 %s 阈值 %d，删除 %d 个未锁定节点", settings.DeleteMode, settings.DeleteThreshold, len(removed))
	}
	return nil
}

func (adm *AdminHandler) cancelAutomaticSubscription() {
	if adm.subscriptions == nil {
		return
	}
	c := adm.subscriptions
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.autoCancel != nil {
		c.autoCancel()
	}
}
