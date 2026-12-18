package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
)

const (
	singleNodeTestTimeoutSec = 15
)

func (adm *AdminHandler) batchTestSettings() config.BatchTestSettings {
	if adm.cfg != nil {
		return adm.cfg.BatchTestSettings()
	}
	if adm.deps.Cfg != nil {
		return adm.deps.Cfg.BatchTestSettings()
	}
	return config.DefaultConfig().BatchTestSettings()
}

var (
	testAllCancel context.CancelFunc
	testAllMu     sync.Mutex
	testAllGen    uint64
)

func (adm *AdminHandler) adminGetTestProgress(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, adm.deps.Exit.GetTestProgress())
}

// markUnsupportedImports 为导入列表中协议不受支持的节点记录失败原因。
func (adm *AdminHandler) markUnsupportedImports(newNodes []exitpool.Node) {
	for _, n := range newNodes {
		if !n.Disabled {
			continue
		}
		pn, err := adm.deps.IR.GetOrParse(n.RawURI)
		if err != nil || pn == nil || pn.Supported {
			continue
		}
		adm.deps.Exit.RecordTest(n.RawURI, false, 0, "unsupported: "+pn.UnsupportedReason)
	}
}

func (adm *AdminHandler) adminTestAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	if adm.rejectNonActiveTask(w, "批量测速任务") {
		return
	}
	list := adm.deps.Exit.LoadNodes()
	autoDisabled := adm.deps.Exit.HealthAutoDisabledURIs()
	enabledNodes := make([]exitpool.Node, 0, len(list))
	for _, n := range list {
		if !n.Disabled || autoDisabled[n.RawURI] {
			enabledNodes = append(enabledNodes, n)
		}
	}

	ctx, finish, claimed := adm.beginNodeTestTask(adm.subscriptionContext(), len(enabledNodes))
	if !claimed {
		writeJSON(w, http.StatusConflict, adminErr("已有批量测试正在进行中，请先等待其结束或终止"))
		return
	}
	settings := adm.batchTestSettings()
	concurrency := settings.Concurrency
	go func() {
		defer finish()
		probeCtx, cancel := context.WithTimeout(ctx, batchTestBudget(len(enabledNodes), settings))
		defer cancel()

		log.Printf("[Admin] [TestAll] 开始批量测速：%d 个节点，%d 路并发，连接超时 %ds，完整验证超时 %ds；失败标记为人工禁用", len(enabledNodes), concurrency, settings.ConnectTimeoutSeconds, settings.TimeoutSeconds)
		adm.runBatchNodeTestsWithSettings(probeCtx, enabledNodes, settings)
		log.Printf("[Admin] [TestAll] 批量测速结束")
	}()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type batchNodeTestResult struct {
	node   exitpool.Node
	result exitpool.NodeProbeResult
}

func (adm *AdminHandler) runBatchNodeTestsWithSettings(ctx context.Context, nodes []exitpool.Node, settings config.BatchTestSettings) {
	adm.runBatchNodeProbes(ctx, nodes, settings, false)
}

func (adm *AdminHandler) runBatchNodeProbes(ctx context.Context, nodes []exitpool.Node, settings config.BatchTestSettings, enableOnSuccess bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var abortOnce sync.Once
	abort := func(err error) {
		abortOnce.Do(func() {
			adm.deps.Exit.SetTestError("本地测速组件或结果保存异常，任务已停止；异常结果未用于禁用节点")
			log.Printf("[Admin] [TestAll] 本地异常，停止批量测速: %v", err)
			cancel()
		})
	}
	unblock := context.AfterFunc(ctx, adm.deps.Exit.ResumeTestProgress)
	defer unblock()
	jobs := make(chan exitpool.Node)
	results := make(chan batchNodeTestResult, min(settings.Concurrency, len(nodes)))
	committed := make(chan struct{})
	go func() {
		defer close(committed)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		batch := make([]batchNodeTestResult, 0, 64)
		flush := func() {
			if ctx.Err() == nil {
				if err := adm.commitBatchNodeTests(batch); err != nil {
					abort(err)
				}
			}
			clear(batch)
			batch = batch[:0]
		}
		for {
			select {
			case result, ok := <-results:
				if !ok {
					flush()
					return
				}
				batch = append(batch, result)
				if len(batch) == cap(batch) {
					flush()
				}
			case <-ticker.C:
				flush()
			}
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < min(settings.Concurrency, len(nodes)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for node := range jobs {
				if ctx.Err() != nil || adm.deps.Exit.CheckTestControl() {
					return
				}
				result, ok, fatalErr := adm.probeBatchNode(ctx, node, settings)
				if fatalErr != nil {
					abort(fatalErr)
					return
				}
				if ok {
					result.EnableOnSuccess = enableOnSuccess
					results <- batchNodeTestResult{node: node, result: result}
				}
			}
		}()
	}
feed:
	for _, node := range nodes {
		if ctx.Err() != nil || adm.deps.Exit.CheckTestControl() {
			break
		}
		select {
		case <-ctx.Done():
			break feed
		case jobs <- node:
		}
	}
	close(jobs)
	wg.Wait()
	close(results)
	<-committed
}

func (adm *AdminHandler) probeBatchNode(ctx context.Context, node exitpool.Node, settings config.BatchTestSettings) (exitpool.NodeProbeResult, bool, error) {
	probe, exists := adm.deps.Exit.BeginNodeProbe(node.RawURI)
	if !exists || ctx.Err() != nil {
		return exitpool.NodeProbeResult{}, false, nil
	}
	start := time.Now()
	var testErr error
	var speed float64
	if supported, reason, _ := adm.checkNodeSupport(node.RawURI); !supported {
		testErr = errors.New(reason)
	} else {
		sess, err := adm.vc.Net().CreateProbeSession(max(settings.TimeoutSeconds, int(nodeSpeedSampleTimeout/time.Second)), config.Duration(settings.ConnectTimeoutSeconds, time.Second), node.RawURI, "admin-test-all")
		testErr = err
		if err == nil {
			speed, testErr = verifyNode(ctx, adm.deps, sess, config.Duration(settings.TimeoutSeconds, time.Second))
		}
	}
	// 任务取消或全局超时不计为节点自身探测失败。
	if ctx.Err() != nil {
		return exitpool.NodeProbeResult{}, false, nil
	}
	if errors.Is(testErr, errNodeSpeedSource) {
		adm.deps.Exit.SkipTestProgress(node.Name)
		return exitpool.NodeProbeResult{}, false, nil
	}
	if errors.Is(testErr, os.ErrInvalid) || errors.Is(testErr, syscall.EINVAL) {
		return exitpool.NodeProbeResult{}, false, testErr
	}
	elapsed := float64(time.Since(start).Milliseconds())
	return exitpool.NodeProbeResult{Probe: probe, OK: testErr == nil, ElapsedMS: elapsed, DownloadMBps: speed, Error: importer.ErrToStr(testErr)}, true, nil
}

func (adm *AdminHandler) commitBatchNodeTests(batch []batchNodeTestResult) error {
	if len(batch) == 0 {
		return nil
	}
	results := make([]exitpool.NodeProbeResult, len(batch))
	for i, item := range batch {
		results[i] = item.result
	}
	outcomes, err := adm.deps.Exit.FinishBatchNodeProbes(results)
	if err != nil {
		log.Printf("[Admin] [TestAll] 保存测速结果失败（%d 个），节点状态未提交: %v", len(batch), err)
		return err
	}
	accepted := make([]probeResult, 0, len(batch))
	for i, outcome := range outcomes {
		if outcome.Applied {
			accepted = append(accepted, probeResult{URI: batch[i].node.RawURI, OK: batch[i].result.OK, Claim: batch[i].result.Probe})
		}
	}
	if err := adm.recordProbeResults(accepted); err != nil {
		return err
	}
	for i, outcome := range outcomes {
		if !outcome.Applied {
			continue
		}
		item := batch[i]
		adm.deps.Exit.UpdateTestProgress(item.node.Name, item.result.OK)
		log.Printf("[Admin] [TestAll] 节点 %s 测速完成: ok=%v elapsed=%.0fms download=%.2fMB/s error=%q", item.node.Name, item.result.OK, item.result.ElapsedMS, item.result.DownloadMBps, item.result.Error)
	}
	return nil
}

func (adm *AdminHandler) adminTestPause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	adm.deps.Exit.PauseTestProgress()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminTestResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	adm.deps.Exit.ResumeTestProgress()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) cancelActiveNodeTests() {
	if adm.deps.Exit != nil {
		adm.deps.Exit.TerminateTestProgress()
	}
	testAllMu.Lock()
	if testAllCancel != nil {
		testAllCancel()
	}
	testAllMu.Unlock()
}

func (adm *AdminHandler) adminTestTerminate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	adm.cancelActiveNodeTests()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminTestNode(w http.ResponseWriter, r *http.Request) {
	if adm.rejectNonActiveTask(w, "节点探测任务") {
		return
	}
	var body struct {
		RawURI         string  `json:"raw_uri"`
		AutoDisable    bool    `json:"auto_disable"`
		TimeoutSeconds float64 `json:"timeout_seconds"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if body.TimeoutSeconds <= 0 {
		body.TimeoutSeconds = 25
	}
	timeout := time.Duration(body.TimeoutSeconds * float64(time.Second))
	ctx := r.Context()

	// 预先检查协议支持情况：不支持或解析失败的节点直接记为失败并按需禁用。
	if supported, reason, _ := adm.checkNodeSupport(body.RawURI); !supported {
		log.Printf("[Admin] [TestNode] 节点 %s 协议不支持或解析失败: %s", adm.deps.Exit.NodeName(body.RawURI), reason)
		if body.AutoDisable && r.Context().Err() == nil {
			claim, exists := adm.deps.Exit.BeginNodeProbe(body.RawURI)
			if exists {
				applied, _, _ := adm.deps.Exit.FinishNodeProbe(claim, false, 0, reason, true)
				if applied {
					_ = adm.recordProbeResults([]probeResult{{URI: body.RawURI, OK: false, Claim: claim}})
				}
			} else {
				// 尚未导入的节点也记录测试失败原因，便于排查无效链接。
				adm.deps.Exit.RecordTest(body.RawURI, false, 0, reason)
				adm.deps.Exit.BatchUpdateNodesDisabled([]string{body.RawURI}, true)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false, "elapsed_ms": 0, "error": reason, "disabled": body.AutoDisable,
		})
		return
	}

	probe, exists := adm.deps.Exit.BeginNodeProbe(body.RawURI)
	start := time.Now()
	sess, err := adm.vc.Net().CreateSession(15, body.RawURI, "admin-test-node")
	var testErr error
	var speed float64
	if err == nil {
		speed, testErr = verifyNode(ctx, adm.deps, sess, timeout)
	} else {
		testErr = err
	}
	elapsed := float64(time.Since(start).Milliseconds())

	errStr := ""
	ok := testErr == nil
	skipped := errors.Is(testErr, errNodeSpeedSource)
	if testErr != nil {
		if ctx.Err() != nil || errors.Is(testErr, context.DeadlineExceeded) {
			errStr = "timeout"
		} else {
			errStr = testErr.Error()
		}
	}

	disabled := false
	if body.AutoDisable && exists && !skipped && r.Context().Err() == nil {
		applied, _, _ := adm.deps.Exit.FinishNodeProbe(probe, ok, elapsed, errStr, true)
		if applied {
			if err := adm.recordProbeResults([]probeResult{{URI: body.RawURI, OK: ok, Claim: probe}}); err != nil {
				log.Printf("[Probe] 保存测速计数失败: %v", err)
			}
		}
		disabled = adm.deps.Exit.IsDisabled(body.RawURI)
	}

	log.Printf("[Admin] [TestNode] 节点测试 %s: ok=%v elapsed=%.0fms error=%q disabled=%v", adm.deps.Exit.NodeName(body.RawURI), ok, elapsed, errStr, disabled)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            ok,
		"elapsed_ms":    elapsed,
		"download_mbps": speed,
		"skipped":       skipped,
		"error":         errStr,
		"disabled":      disabled,
	})
}
