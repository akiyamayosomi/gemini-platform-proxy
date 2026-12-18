package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

// runBatchNodeTests 是测试专用的指定并发度批量测速入口。
func (adm *AdminHandler) runBatchNodeTests(ctx context.Context, nodes []exitpool.Node, concurrency int) {
	settings := adm.batchTestSettings()
	settings.Concurrency = max(1, concurrency)
	adm.runBatchNodeTestsWithSettings(ctx, nodes, settings)
}

// testBatchNode 是测试专用的单节点批量探测封装。
func (adm *AdminHandler) testBatchNode(ctx context.Context, node exitpool.Node) {
	result, ok, err := adm.probeBatchNode(ctx, node, adm.batchTestSettings())
	if err != nil {
		adm.deps.Exit.SetTestError("本地测速组件异常，未修改节点状态")
		return
	}
	if ok {
		_ = adm.commitBatchNodeTests([]batchNodeTestResult{{node: node, result: result}})
	}
}

func TestAdminBatchSettingsRoundTrip(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }, func(cfg *config.AppConfig) { cfg.AdminPassword = "test-admin-pw" })
	cookie := adminLogin(t, fx.server.URL)
	settings := adminGetSettingsRaw(t, fx.server.URL, cookie)["settings"].(map[string]any)
	if settings["batch_test_concurrency"] != float64(16) || settings["batch_test_connect_timeout_seconds"] != float64(5) || settings["batch_test_timeout_seconds"] != float64(15) {
		t.Fatal(settings)
	}
	resp := adminRequest(t, fx.server.URL, "/settings", cookie, map[string]any{"settings": map[string]any{"batch_test_concurrency": 1024, "batch_test_connect_timeout_seconds": 6, "batch_test_timeout_seconds": 40}})
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	config.InvalidateCache()
	if got := config.Load().BatchTestSettings(); got != (config.BatchTestSettings{Concurrency: 1024, ConnectTimeoutSeconds: 6, TimeoutSeconds: 40}) {
		t.Fatal(got)
	}
}

func TestBatchConfiguredWorkersFlushAllCompletedResults(t *testing.T) {
	const width = 7
	cfg := config.DefaultConfig()
	cfg.BatchTestConcurrency = width
	entered := make(chan struct{}, width)
	release := make(chan struct{})
	var active, peak atomic.Int64
	deps := healthDeps(t, config.StaticProvider(cfg), func(ctx context.Context, sess *transport.Session) error {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
		}
		return errors.New("test upstream unavailable")
	})
	nodes := make([]exitpool.Node, 23)
	for i := range nodes {
		nodes[i] = exitpool.Node{RawURI: fmt.Sprintf("http://127.0.0.1:%d", 12000+i), Name: fmt.Sprint(i)}
	}
	deps.Exit.MergeNodes(nodes)
	deps.Exit.StartTestProgress(len(nodes))
	defer deps.Exit.FinishTestProgress()
	adm := &AdminHandler{handler: handler{deps: deps, vc: deps.VC}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); adm.runBatchNodeTestsWithSettings(ctx, nodes, adm.batchTestSettings()) }()
	for range width {
		waitHealthSignal(t, entered)
	}
	if active.Load() != width {
		t.Fatal("configured worker width ignored", active.Load())
	}
	close(release)
	waitHealthSignal(t, done)
	progress := deps.Exit.GetTestProgress()
	if peak.Load() > width || progress.Done != len(nodes) || progress.FailCount != len(nodes) {
		t.Fatal(peak.Load(), progress)
	}
	for _, node := range deps.Exit.LoadNodes() {
		if !node.Disabled {
			t.Fatal("completed failure not disabled")
		}
	}
	if len(deps.Exit.HealthAutoDisabledURIs()) != 0 {
		t.Fatal("batch failures entered auto recovery")
	}
}

func TestBatchFullValidationTimeoutCountsAsFailure(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.BatchTestTimeoutSeconds = 1
	deps := healthDeps(t, config.StaticProvider(cfg), func(ctx context.Context, _ *transport.Session) error { <-ctx.Done(); return ctx.Err() })
	node := exitpool.Node{RawURI: "http://127.0.0.1:12345", Name: "test"}
	deps.Exit.MergeNodes([]exitpool.Node{node})
	adm := &AdminHandler{handler: handler{deps: deps, vc: deps.VC}}
	start := time.Now()
	adm.testBatchNode(context.Background(), node)
	if time.Since(start) > 2500*time.Millisecond || !deps.Exit.IsDisabled(node.RawURI) {
		t.Fatal("full verification budget ignored")
	}
}

func TestBatchLocalSocketErrorAbortsWithoutMassDisabling(t *testing.T) {
	var calls atomic.Int64
	cfg := config.DefaultConfig()
	cfg.BatchTestConcurrency = 4
	deps := healthDeps(t, config.StaticProvider(cfg), func(context.Context, *transport.Session) error {
		calls.Add(1)
		return fmt.Errorf("GET anchor: %w", os.ErrInvalid)
	})
	nodes := make([]exitpool.Node, 100)
	for i := range nodes {
		nodes[i] = exitpool.Node{RawURI: fmt.Sprintf("http://127.0.0.1:%d", 13000+i)}
	}
	deps.Exit.MergeNodes(nodes)
	deps.Exit.StartTestProgress(len(nodes))
	adm := &AdminHandler{handler: handler{deps: deps, vc: deps.VC}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	adm.runBatchNodeTestsWithSettings(ctx, nodes, adm.batchTestSettings())
	deps.Exit.FinishTestProgress()
	progress := deps.Exit.GetTestProgress()
	if progress.Error == "" || !progress.Terminated || progress.FailCount != 0 || calls.Load() >= 100 {
		t.Fatal("local error did not stop safely", progress, calls.Load())
	}
	for _, node := range deps.Exit.LoadNodes() {
		if node.Disabled {
			t.Fatal("local failure disabled node")
		}
	}
}
