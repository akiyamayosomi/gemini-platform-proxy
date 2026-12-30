package main

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/api"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/exchange"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/logger"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
)

var (
	//nolint:gochecknoglobals // Injected by build script
	version = "v0.1.0"
	//nolint:gochecknoglobals // Injected by build script
	buildCommit = "unknown"
	//nolint:gochecknoglobals // Injected by build script
	buildTime = "unknown"
)

const (
	shutdownGrace         = 25 * time.Second
	handoverShutdownGrace = 15 * time.Second
	handoverPollInterval  = 500 * time.Millisecond
)

type runtimeSlotConfig struct {
	ListenAddr string
	Slot       string
	Role       api.PeerRole
}

func resolveRuntimeSlotConfig(cfg config.ConfigProvider) runtimeSlotConfig {
	listenAddr := strings.TrimSpace(os.Getenv("GPP_LISTEN_ADDR"))
	if listenAddr == "" {
		if rawPort := os.Getenv("PORT"); strings.TrimSpace(rawPort) != "" {
			if p, err := strconv.Atoi(strings.TrimSpace(rawPort)); err == nil && p >= 1 && p <= 65535 {
				listenAddr = "0.0.0.0:" + strconv.Itoa(p)
			} else {
				log.Printf("[GPP] 警告: 无效 PORT=%q，已回退使用配置端口 %d", rawPort, cfg.PortAPI())
			}
		}
	}
	if listenAddr == "" {
		listenAddr = "0.0.0.0:" + strconv.Itoa(cfg.PortAPI())
	}
	slot := strings.TrimSpace(os.Getenv("GPP_SLOT"))
	rawRole := strings.ToLower(strings.TrimSpace(os.Getenv("GPP_ROLE")))
	role := api.RoleActive
	switch rawRole {
	case "", string(api.RoleActive):
		role = api.RoleActive
	case string(api.RoleStandby):
		role = api.RoleStandby
	default:
		log.Printf("[GPP] 警告: 未知 GPP_ROLE=%q，已回退为 active", rawRole)
		role = api.RoleActive
	}
	return runtimeSlotConfig{
		ListenAddr: listenAddr,
		Slot:       slot,
		Role:       role,
	}
}

func buildCoordinatorOwner(slot string) string {
	prefix := strings.TrimSpace(slot)
	if prefix == "" {
		prefix = "default"
	}
	var rnd [6]byte
	if _, err := cryptorand.Read(rnd[:]); err == nil {
		return fmt.Sprintf("%s-%d-%s", prefix, os.Getpid(), hex.EncodeToString(rnd[:]))
	}
	return fmt.Sprintf("%s-%d-%d", prefix, os.Getpid(), time.Now().UnixNano())
}

// lifecycleController 管理后台周期任务与持久化开关：
// standby 模式不启动后台任务；promote 时先重载持久化状态再启动；交接排空时停止写入并等待后台任务退出。
type lifecycleController struct {
	opMu       sync.Mutex
	mu         sync.Mutex
	running    bool
	stopped    bool
	bgCancel   context.CancelFunc
	stopSub    func()
	stopDone   chan struct{}
	srv        *api.Server
	publicPool *express.PublicPool
	deps       api.ServerDeps
}

func newLifecycleController(srv *api.Server, publicPool *express.PublicPool, deps api.ServerDeps) *lifecycleController {
	return &lifecycleController{
		srv:        srv,
		publicPool: publicPool,
		deps:       deps,
	}
}

func (lc *lifecycleController) Start(reloadPool bool) {
	lc.opMu.Lock()
	defer lc.opMu.Unlock()

	lc.mu.Lock()
	if lc.running || lc.stopped {
		lc.mu.Unlock()
		return
	}
	lc.mu.Unlock()

	if reloadPool {
		if lc.deps.Exit != nil {
			if err := lc.deps.Exit.ReloadFromDB(); err != nil {
				log.Printf("[GPP] promote 重载出口节点池失败: %v", err)
			}
		}
		if lc.deps.Entry != nil {
			if err := lc.deps.Entry.ReloadFromDB(); err != nil {
				log.Printf("[GPP] promote 重载前置节点池失败: %v", err)
			} else if lc.deps.Dialer != nil {
				if syncErr := lc.deps.Dialer.SyncEntryPool(); syncErr != nil {
					log.Printf("[GPP] promote 同步前置代理池失败: %v", syncErr)
				}
			}
		}
		if lc.publicPool != nil {
			if err := lc.publicPool.ReloadPersistedState(); err != nil {
				log.Printf("[GPP] promote 重载持久路由快照失败（继续启用持久化）: %v", err)
			}
		}
	}

	lc.mu.Lock()
	if lc.stopped {
		lc.mu.Unlock()
		stats.SetRetentionEnabled(false)
		if lc.publicPool != nil {
			lc.publicPool.SetPersistenceEnabled(false)
		}
		return
	}
	lc.running = true
	lc.mu.Unlock()

	if lc.publicPool != nil {
		lc.publicPool.SetPersistenceEnabled(true)
	}
	stats.SetRetentionEnabled(true)

	bgCtx, bgCancel := context.WithCancel(context.Background())
	exchange.Start(bgCtx)
	stopSub := lc.srv.StartSubscriptionWorker(bgCtx)

	lc.mu.Lock()
	if !lc.running || lc.stopped {
		lc.running = false
		lc.mu.Unlock()
		stats.SetRetentionEnabled(false)
		if lc.publicPool != nil {
			lc.publicPool.SetPersistenceEnabled(false)
		}
		bgCancel()
		stopSub()
		return
	}
	lc.bgCancel = bgCancel
	lc.stopSub = stopSub
	lc.mu.Unlock()
	log.Printf("[GPP] 后台周期任务已启动（汇率更新 / 订阅调度 / 保留期清理 / 路由持久化）")
}

func (lc *lifecycleController) StopAsync() {
	lc.opMu.Lock()
	lc.mu.Lock()
	lc.stopped = true
	lc.running = false
	bgCancel := lc.bgCancel
	stopSub := lc.stopSub
	lc.bgCancel = nil
	lc.stopSub = nil
	var done chan struct{}
	var prevDone chan struct{}
	if bgCancel != nil || stopSub != nil {
		done = make(chan struct{})
		prevDone = lc.stopDone
		lc.stopDone = done
	}
	lc.mu.Unlock()

	stats.SetRetentionEnabled(false)
	if lc.publicPool != nil {
		lc.publicPool.SetPersistenceEnabled(false)
	}
	if lc.srv != nil {
		lc.srv.CancelActiveNodeTests()
	}
	lc.opMu.Unlock()

	if done == nil {
		return
	}
	if bgCancel != nil {
		bgCancel()
	}
	go func() {
		defer close(done)
		if prevDone != nil {
			<-prevDone
		}
		if stopSub != nil {
			stopSub()
		}
		log.Printf("[GPP] 后台周期任务已全部停止")
	}()
}

func (lc *lifecycleController) WaitStopped() {
	lc.mu.Lock()
	done := lc.stopDone
	lc.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (lc *lifecycleController) StopAndWait() {
	lc.StopAsync()
	lc.WaitStopped()
}

func main() {
	setupTermuxCerts()

	cfg := config.GetProvider()
	if _, _, tzErr := tz.Set(cfg.Timezone()); tzErr != nil {
		_, _, _ = tz.Set(tz.DefaultTimezone)
	}

	logDir := filepath.Join(filepath.Dir(config.ConfigDir()), "logs")
	dailyLogger := logger.NewDailyLogger(logDir)
	dailyLogger.SetRetentionDays(cfg.RuntimeLogRetentionDays())
	log.SetFlags(0)
	log.SetOutput(tz.NewLogWriter(io.MultiWriter(os.Stderr, dailyLogger)))

	adminPath, adminPathCreated, err := config.EnsureAdminPathTracked()
	if err != nil {
		log.Fatalf("[GPP] 初始化管理后台路径失败: %v", err)
	}
	slotCfg := resolveRuntimeSlotConfig(cfg)
	stats.SetRetentionEnabled(slotCfg.Role == api.RoleActive)

	database, err := db.Open(filepath.Join(config.ConfigDir(), "data.db"))
	if err != nil {
		log.Fatalf("[GPP] 初始化数据库失败: %v", err)
	}
	defer func() { _ = database.Close() }()

	reader, err := db.OpenReader(filepath.Join(config.ConfigDir(), "data.db"))
	if err != nil {
		log.Fatalf("[GPP] 初始化只读数据库连接失败: %v", err)
	}
	defer func() { _ = reader.Close() }()
	usageStore := db.NewUsageStoreWithReader(database, reader)
	if err := stats.Init(usageStore); err != nil {
		log.Fatalf("[GPP] 读取运行统计失败，中止启动: %v", err)
	}
	stats.SetRetentionDays(cfg.HistoryRetentionDays())
	stats.SetPublicTrackingEnabled(cfg.PublicService().StatusPageEnabled)
	defer stats.Close()

	httpLogStore := db.NewHTTPLogStoreWithReader(database, reader)
	stats.InitHTTPLog(httpLogStore)
	stats.SetHTTPLogEnabled(cfg.HTTPLogEnabled())
	stats.SetHTTPLogIncludeProbe(cfg.HTTPLogIncludeProbe())
	stats.SetHTTPLogRedactSensitive(cfg.HTTPLogRedactSensitive())
	stats.SetHTTPLogRetentionDays(cfg.HTTPLogRetentionDays())
	stats.SetFailureDiagnosticRetentionDays(cfg.FailureDiagnosticRetentionDays())
	stats.SetFailureDiagnosticMaxKB(cfg.FailureDiagnosticMaxKB())
	stats.SetHTTPLogBodyCapBytes(config.Multiply(cfg.HTTPLogBodyCapKB(), 1024))
	defer stats.CloseHTTPLog()

	// 启动时按配置加载浏览器指纹；关闭或配置无效时置空。
	if _, fpErr := fingerprint.Apply(api.FingerprintSelection(cfg)); fpErr != nil {
		log.Printf("[GPP] 浏览器指纹未生效: %v", fpErr)
	}

	irCache := transport.NewIRCache()
	resolver := transport.NewIdentityResolver(irCache)

	healthThreshold := func() int { return config.GetProvider().HealthDisableThreshold() }

	exitMgr := exitpool.NewManager(database, resolver, exitpool.Hooks{
		InvalidateParsed: irCache.InvalidateBatch,
	}, healthThreshold)
	entryMgr := entrypool.NewEntryManager(database, resolver, entrypool.EntryHooks{
		InvalidateParsed: irCache.InvalidateOne,
	}, healthThreshold)
	exitMgr.StartHealthWorker()

	dialer := transport.NewSingDialer(cfg, transport.DialerDeps{
		Cache:   irCache,
		Namer:   exitMgr,
		Entries: entryMgr,
	})
	netClient := transport.NewNetworkClient(dialer)
	netClient.SetHTTPLogRecorder(stats.HTTPLogRecorder())
	stats.SetHTTPLogNodeNamer(exitMgr.NodeName)

	// 异步预热出口节点池与节点解析缓存。
	go func() {
		exitMgr.EnsureLoaded()
		irCache.Prewarm(exitMgr.AllRawURIs())
	}()

	spool.SetMaxSpillBytes(config.BytesMB(cfg.MaxSpillMB()))

	if err := dialer.SyncEntryPool(); err != nil {
		log.Printf("[GPP] 警告: 前置代理池初始化失败 (%v)，回退为直连模式", err)
	}

	keys := api.NewAPIKeyManager()
	keys.LoadKeys()

	initialAdminPW, _ := api.EnsureAdminPasswordTracked()
	if err := api.EnsureAdminSessionSecret(); err != nil {
		log.Printf("[GPP] 警告: 初始化共享会话密钥失败: %v", err)
	}
	stopAdminCleanup := api.StartAdminSessionCleanup(time.Hour)

	vc := vertex.NewVertexAIClient(cfg, netClient, exitMgr)

	expressNodes := func() []express.Node {
		nodes := exitMgr.LoadNodes()
		out := make([]express.Node, 0, len(nodes))
		for _, n := range nodes {
			if n.Disabled {
				continue
			}
			parsed, err := irCache.GetOrParse(n.RawURI)
			if err != nil || parsed == nil || !parsed.Supported {
				continue
			}
			out = append(out, express.Node{URI: n.RawURI, Name: n.Name})
		}
		return out
	}
	expressOptions := express.Options{
		Settings:           cfg.ExpressSettings,
		Dialer:             dialer,
		Nodes:              expressNodes,
		ExitAllowed:        exitMgr.HasEnabledNode,
		BlockExit:          exitMgr.BlockGoogleExit,
		DisableExit:        exitMgr.QuarantineExpressExit,
		RecordTLSHandshake: exitMgr.RecordExpressTLSHandshake,
	}
	exitCoordStore := db.NewExitCoordStore(database)
	coordOwner := buildCoordinatorOwner(slotCfg.Slot)
	directOpts := expressOptions
	directOpts.Direct = true
	directOpts.Dialer = nil
	directOpts.Nodes = nil
	directOpts.Settings = func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(cfg) }
	directService := express.New(directOpts)
	proxyOpts := expressOptions
	proxyOpts.Settings = func() config.ExpressSettings { return config.ExpressRaceUpstreamSettings(cfg) }
	proxyService := express.New(proxyOpts)
	vc.SetExpressRaceOpeners(directService, proxyService)
	publicOptions := expressOptions
	publicOptions.Settings = func() config.ExpressSettings { return config.PublicExpressSettings(cfg) }
	publicOptions.Coordinator = exitCoordStore
	publicOptions.CoordinatorOwner = coordOwner
	publicPool := express.NewPublicPool(publicOptions, filepath.Join(cfg.ConfigDir(), "state", "public-project-routes.json"))
	publicPool.SetPersistenceEnabled(slotCfg.Role == api.RoleActive)
	exitHistory, err := usageStore.RecentExpressExitSuccesses(time.Now().Add(-express.ExitSuccessWindow).Unix())
	if err != nil {
		log.Printf("[GPP] 加载 Express 出口成功记录失败: %v", err)
	} else {
		publicPool.SeedExitSuccesses(exitHistory)
	}
	serverDeps := api.ServerDeps{
		Public:  publicPool,
		VC:      vc,
		Keys:    keys,
		Cfg:     cfg,
		Exit:    exitMgr,
		Entry:   entryMgr,
		Dialer:  dialer,
		Imports: importer.NewService(),
		IR:      irCache,
		Stats:   usageStore,
		HTTPLog: httpLogStore,
		Log:     dailyLogger,
	}
	srv := api.NewServer(serverDeps)
	if _, err := srv.EnsurePeerToken(); err != nil {
		log.Printf("[GPP] 警告: 初始化内部对等密钥失败: %v", err)
	}
	lifecycle := newLifecycleController(srv, publicPool, serverDeps)
	// srvBaseCtx 作为连接请求的根上下文：常规停机立即取消以快速退出；
	// 蓝绿交接期间保持存活，待在途请求自然结束后再关闭服务。
	srvBaseCtx, cancelSrvBase := context.WithCancel(context.Background())
	//nolint:exhaustruct
	httpServer := &http.Server{
		Addr:              slotCfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return srvBaseCtx
		},
	}

	shutdownStarted := make(chan struct{})
	shutdownCh := make(chan struct{})
	var shutdownOnce sync.Once
	var handoverOnce sync.Once

	teardownResources := func() {
		exitMgr.StopHealthWorker() // 先排空健康写队列，再由 defer 关闭数据库
		publicPool.Close()         // 停止后台续期与保存协程，释放 SQLite 节点租约
		directService.Close()
		proxyService.Close()
		dialer.StopAll()
		stopAdminCleanup()
		if err := stats.FlushNow(); err != nil {
			log.Printf("[GPP] 退出时刷新统计增量失败: %v", err)
		}
		_ = dailyLogger.Close()
	}

	shutdownFn := func(signalName string) {
		if signalName != "" {
			log.Printf("[GPP] 收到 %s，等待在途请求结束（最长 %s）", signalName, shutdownGrace)
		} else {
			log.Printf("[GPP] 等待在途请求结束（最长 %s）", shutdownGrace)
		}
		cancelSrvBase()
		lifecycle.StopAsync()
		ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		if err := httpServer.Shutdown(ctx); err != nil {
			log.Printf("[GPP] 关闭 HTTP 服务超时或出错: %v", err)
		}
		cancel()
		lifecycle.WaitStopped()
		teardownResources()
	}

	shutdownHandoverFn := func(forceCancel bool) {
		if forceCancel {
			cancelSrvBase()
		}
		lifecycle.StopAndWait()
		if err := stats.FlushNow(); err != nil {
			log.Printf("[GPP] 交接结束前刷新统计增量失败: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), handoverShutdownGrace)
		if err := httpServer.Shutdown(ctx); err != nil {
			log.Printf("[GPP] 蓝绿交接关闭 HTTP 服务超时或出错: %v", err)
		}
		cancel()
		cancelSrvBase()
		teardownResources()
	}

	startHandoverDrain := func(initialPeerURL string, maxDrainSeconds int) {
		lifecycle.StopAsync()
		handoverOnce.Do(func() {
			go func() {
				deadline := time.Now().Add(time.Duration(maxDrainSeconds) * time.Second)
				ticker := time.NewTicker(handoverPollInterval)
				defer ticker.Stop()
				resolvePeerURL := func() string {
					if dynamic := srv.PeerBridge().PeerURL(); dynamic != "" {
						return dynamic
					}
					return initialPeerURL
				}
				for {
					select {
					case <-shutdownStarted:
						return
					case <-ticker.C:
						active := srv.PeerBridge().InflightCount()
						if active == 0 {
							log.Printf("[GPP] 在途请求已归零（slot=%q），同步运行记录并退出", slotCfg.Slot)
							if targetPeer := resolvePeerURL(); targetPeer != "" {
								if err := srv.PeerBridge().TransferWinnersToPeer(context.Background(), targetPeer); err != nil {
									log.Printf("[GPP] 同步运行记录至 %s 失败: %v", targetPeer, err)
								}
							}
							shutdownOnce.Do(func() {
								close(shutdownStarted)
								shutdownHandoverFn(false)
								close(shutdownCh)
							})
							return
						}
						if time.Now().After(deadline) {
							log.Printf("[GPP] 蓝绿交接等待达到上限 %ds（剩余在途 %d），强制退出", maxDrainSeconds, active)
							if targetPeer := resolvePeerURL(); targetPeer != "" {
								if err := srv.PeerBridge().TransferWinnersToPeer(context.Background(), targetPeer); err != nil {
									log.Printf("[GPP] 超时退出前同步运行记录至 %s 失败: %v", targetPeer, err)
								}
							}
							shutdownOnce.Do(func() {
								close(shutdownStarted)
								shutdownHandoverFn(true)
								close(shutdownCh)
							})
							return
						}
					}
				}
			}()
		})
	}

	srv.ConfigurePeer(api.PeerOptions{
		Slot:    slotCfg.Slot,
		Role:    slotCfg.Role,
		Version: version,
		OnPromote: func(string) error {
			lifecycle.Start(true)
			return nil
		},
		OnHandover: startHandoverDrain,
	})

	if slotCfg.Role == api.RoleActive {
		lifecycle.Start(false)
	} else {
		log.Printf("[GPP] 以 standby 模式启动（slot=%q），暂停后台周期任务与持久化写入，等待 promote", slotCfg.Slot)
	}

	go func() {
		sig := make(chan os.Signal, 2)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		handoverSig := make(chan os.Signal, 1)
		notifyHandoverSignal(handoverSig)
		for {
			select {
			case s := <-sig:
				if s == syscall.SIGHUP {
					config.InvalidateCache()
					config.InvalidateModelsCache()
					_, _, _ = tz.Set(cfg.Timezone())
					dailyLogger.SetRetentionDays(cfg.RuntimeLogRetentionDays())
					api.ApplyRuntimeHotSettings(cfg)
					log.Printf("[GPP] 收到 SIGHUP，已重载配置与模型缓存")
					if err := dialer.SyncEntryPool(); err != nil {
						log.Printf("[GPP] SIGHUP 前置代理池同步失败: %v", err)
					}
					continue
				}
				shutdownOnce.Do(func() { close(shutdownStarted); shutdownFn(s.String()); close(shutdownCh) })
				return
			case s := <-handoverSig:
				log.Printf("[GPP] 收到 %s，开始蓝绿交接排空", s.String())
				if _, err := srv.PeerBridge().TriggerHandover("", 0); err != nil {
					log.Printf("[GPP] 信号触发蓝绿交接失败: %v", err)
				}
			}
		}
	}()

	shutdownDone := make(chan struct{})
	go func() {
		<-shutdownCh
		close(shutdownDone)
	}()

	log.Printf("[GPP] 监听 %s（version=%s, build=%s/%s, slot=%q, role=%s, owner=%s, API 密钥 %d 个）",
		httpServer.Addr, version, buildCommit, buildTime, slotCfg.Slot, slotCfg.Role, coordOwner, keys.Count())
	api.EmitAdminStartupBanner(os.Stderr, httpServer.Addr, adminPath, initialAdminPW, adminPathCreated)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("[GPP] HTTP 服务异常退出: %v", err)
	}
	<-shutdownDone
	log.Printf("[GPP] 服务已停止")
}
