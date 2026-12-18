package vertex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// TestRunRace_ParentContextCanceled_ReturnsContextError 验证父 ctx 取消时立即终止并返回 ContextError。
func TestRunRace_ParentContextCanceled_ReturnsContextError(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())

	started := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		_, err := RunRace(ctx, nil, cfg, expressRaceDirectURI, func(candCtx context.Context) (string, error) {
			close(started)
			<-candCtx.Done()
			return "", candCtx.Err()
		})
		errCh <- err
	}()

	<-started
	cancel()

	select {
	case err := <-errCh:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunRace did not return after parent context canceled")
	}
}

// TestRunRace_CandidatePanic_HandledGracefully 验证候选内部 panic 被安全 recover 为 *VertexError。
func TestRunRace_CandidatePanic_HandledGracefully(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	_, err := RunRace(context.Background(), nil, cfg, expressRaceDirectURI, func(context.Context) (string, error) {
		panic("simulated express panic")
	})
	ve := asVertexError(err)
	if ve == nil || ve.Code != 500 || ve.Kind != "internal" {
		t.Fatalf("expected 500 internal *VertexError from panic, got %#v", err)
	}
}

// TestRunRace_FailuresAlwaysNormalizedToVertexError 验证普通 error 与未满足 WithWinningCheck 时均归一化为 *VertexError。
func TestRunRace_FailuresAlwaysNormalizedToVertexError(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())

	t.Run("RawErrorNormalized", func(t *testing.T) {
		rawErr := errors.New("raw socket broken")
		_, err := RunRace(context.Background(), nil, cfg, expressRaceDirectURI, func(context.Context) (string, error) {
			return "", rawErr
		})
		var ve *VertexError
		if !errors.As(err, &ve) {
			t.Fatalf("expected *VertexError, got %T", err)
		}
		if !errors.Is(err, rawErr) {
			t.Errorf("expected cause unwrap to match rawErr")
		}
	})

	t.Run("NonWinningResultBecomesEmptyError", func(t *testing.T) {
		_, err := RunRace(context.Background(), nil, cfg, expressRaceDirectURI, func(context.Context) (string, error) {
			return "incomplete", nil
		}, WithWinningCheck(func(val string) bool { return val == "STOP" }))
		ve := asVertexError(err)
		if ve == nil || ve.Code != 502 {
			t.Fatalf("expected 502 empty response error, got %#v", err)
		}
	})
}
