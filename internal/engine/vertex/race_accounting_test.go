package vertex

import (
	"context"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// withStats 初始化统计收集器（绑定独立内存库），返回清理函数。
func withStats(t *testing.T) func() {
	t.Helper()
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	// stats.Init 幂等（仅首次生效）：先 Close 释放可能被前序用例占用的单例，
	// 保证每个用例都绑定到自己的 store。
	stats.Close()
	stats.Init(store)
	return func() {
		stats.Close()
		_ = store.Close()
	}
}

// TestRunRace_WinAndFailureAccounting 验证纯 Express RunRace 记账口径：
// 胜出写入 win 与节点归属；429 记 ratelimit 且不误记服务归属；普通错误记 error 与节点归属。
func TestRunRace_WinAndFailureAccounting(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	stats.Close()
	stats.Init(store)
	defer stats.Close()

	cfg := config.StaticProvider(config.DefaultConfig())

	// 1. 胜出场景
	winCtx := context.WithValue(context.Background(), RequestIDKey{}, "express-win-req")
	got, err := RunRace(winCtx, nil, cfg, expressRaceProxyURI, func(candCtx context.Context) (string, error) {
		timing := NewUpstreamTiming()
		timing.MarkFirstByte(time.Now().UnixNano())
		observeCandidate(candCtx, timing, "Tokyo 1", "proxy-tokyo")
		return "winner", nil
	})
	if err != nil || got != "winner" {
		t.Fatalf("win run failed: got=%q err=%v", got, err)
	}
	if name, uri := stats.TakeNodeInfo("express-win-req"); name != "[Express] Tokyo 1" || uri != "proxy-tokyo" {
		t.Fatalf("winner node attribution = (%q, %q)", name, uri)
	}

	// 2. 429 限流场景
	rlCtx := context.WithValue(context.Background(), RequestIDKey{}, "express-429-req")
	if _, err := RunRace(rlCtx, nil, cfg, expressRaceProxyURI, func(context.Context) (string, error) {
		return "", NewRateLimitError("quota", 0, nil)
	}); err == nil {
		t.Fatal("expected 429 error")
	}

	// 3. 普通错误场景
	errCtx := context.WithValue(context.Background(), RequestIDKey{}, "express-err-req")
	if _, err := RunRace(errCtx, nil, cfg, expressRaceDirectURI, func(context.Context) (string, error) {
		return "", NewUnavailableError("upstream down", nil)
	}); err == nil {
		t.Fatal("expected 503 error")
	}
	if name, uri := stats.TakeNodeInfo("express-err-req"); name != "[Express] 直连" || uri != expressRaceDirectURI {
		t.Fatalf("error node attribution = (%q, %q)", name, uri)
	}

	stats.Close()
	byNode, err := store.RaceByNode(0, time.Now().Unix()+1)
	if err != nil {
		t.Fatalf("RaceByNode: %v", err)
	}
	if len(byNode) != 0 {
		t.Fatalf("expected race_log writes to be disabled, got %+v", byNode)
	}
}
