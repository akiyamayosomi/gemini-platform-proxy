package vertex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestRaceWinnerIdentityAndBothTimings(t *testing.T) {
	base := time.Now()
	timing := NewUpstreamTiming()
	timing.MarkRaceStart(base)
	ctx := WithUpstreamTiming(context.Background(), timing)
	candidateCtx, observation := withRaceObservation(ctx)
	attempt := NewUpstreamTiming()
	attempt.StartAttempt(base.Add(5 * time.Second))
	attempt.MarkFirstByte(base.Add(7 * time.Second).UnixNano())
	observeCandidate(candidateCtx, attempt, "Los Angeles 2", "proxy-b")
	if timing.winnerNano() != 0 {
		t.Fatal("candidate published before scheduler selected it")
	}
	name, uri := observation.commit(ctx, nopNodePool{}, expressRaceProxyURI)
	if name != "[Express] Los Angeles 2" || uri != "proxy-b" {
		t.Fatal(name, uri)
	}
	if timing.UpstreamTTFB(base.Add(-time.Hour)) != 7*time.Second || timing.AttemptTTFB() != 2*time.Second {
		t.Fatal("retry wait mixed with winning attempt timing")
	}
}

func TestRunRacePublishesWinnerTimingAndDoesNotPublishOnFailure(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())

	// 失败路径不发布胜出首字节时序
	failTiming := NewUpstreamTiming()
	failCtx := WithUpstreamTiming(context.Background(), failTiming)
	_, err := RunRace(failCtx, nil, cfg, expressRaceProxyURI, func(candCtx context.Context) (string, error) {
		attempt := NewUpstreamTiming()
		attempt.MarkFirstByte(time.Now().UnixNano())
		observeCandidate(candCtx, attempt, "Bad Exit", "proxy-bad")
		return "", errors.New("stream broke")
	})
	if err == nil || failTiming.winnerNano() != 0 {
		t.Fatalf("failed attempt should not publish winner timing: err=%v winnerNano=%d", err, failTiming.winnerNano())
	}

	// 胜出路径精确发布胜出候选时序
	winTiming := NewUpstreamTiming()
	winCtx := WithUpstreamTiming(context.Background(), winTiming)
	winner := NewUpstreamTiming()
	winner.StartAttempt(time.Now().Add(time.Second))
	winner.MarkFirstByte(time.Now().Add(2 * time.Second).UnixNano())
	got, err := RunRace(winCtx, nil, cfg, expressRaceProxyURI, func(candCtx context.Context) (string, error) {
		observeCandidate(candCtx, winner, "B", "proxy-b")
		return "winner", nil
	})
	if err != nil || got != "winner" || winTiming.winnerNano() != winner.FirstByteNano() {
		t.Fatal(got, err, winTiming.winnerNano(), winner.FirstByteNano())
	}
}
