package vertex

import (
	"context"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// TestSafetyFailFastRecordsNodeWithoutWin 验证安全拦截（safety）终局归属节点，
// 只记 error、不记 win。
func TestSafetyFailFastRecordsNodeWithoutWin(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	stats.Close()
	stats.Init(store)
	defer stats.Close()

	cfg := config.StaticProvider(config.DefaultConfig())
	ctx := context.WithValue(context.Background(), RequestIDKey{}, "safety-req")

	_, err = RunRace(ctx, nil, cfg, expressRaceProxyURI, func(candCtx context.Context) (string, error) {
		observeCandidate(candCtx, NewUpstreamTiming(), "SG 1", "proxy-sg")
		return "", NewSafetyError("blocked by safety filter", "SAFETY", nil)
	})
	if err == nil {
		t.Fatal("expected error from safety block")
	}
	if name, uri := stats.TakeNodeInfo("safety-req"); name != "[Express] SG 1" || uri != "proxy-sg" {
		t.Errorf("safety node attribution = (%q, %q), want ([Express] SG 1, proxy-sg)", name, uri)
	}

	stats.Close()
	byNode, err := store.RaceByNode(0, time.Now().Unix()+1)
	if err != nil {
		t.Fatalf("RaceByNode: %v", err)
	}
	if len(byNode) != 0 {
		t.Fatalf("safety 终局不应向已停用的 race_log 落盘, got %+v", byNode)
	}
}
