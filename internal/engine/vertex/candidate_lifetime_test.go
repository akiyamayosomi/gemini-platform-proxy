package vertex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestCandidateLifetimeWinnerResetsTimer(t *testing.T) {
	c := newCandidateLifetime(context.Background(), 120*time.Millisecond)
	defer c.close()
	time.Sleep(70 * time.Millisecond)
	if !c.win(180 * time.Millisecond) {
		t.Fatal("candidate should win")
	}
	select {
	case <-c.ctx.Done():
		t.Fatalf("original timer canceled winner: %v", context.Cause(c.ctx))
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case <-c.ctx.Done():
		if !errors.Is(context.Cause(c.ctx), errWinnerTimeout) {
			t.Fatal(context.Cause(c.ctx))
		}
	case <-time.After(time.Second):
		t.Fatal("winner timer did not fire")
	}
}

func TestCandidateLifetimeUnlimitedAndParentCancel(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	c := newCandidateLifetime(parent, 50*time.Millisecond)
	defer c.close()
	if !c.win(0) {
		t.Fatal("candidate should win")
	}
	select {
	case <-c.ctx.Done():
		t.Fatal("unlimited winner timed out")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-c.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("parent cancel lost")
	}
}

func TestCandidateLifetimeExpiredCannotWin(t *testing.T) {
	c := newCandidateLifetime(context.Background(), time.Millisecond)
	defer c.close()
	<-c.ctx.Done()
	if c.win(time.Second) || !errors.Is(context.Cause(c.ctx), context.DeadlineExceeded) {
		t.Fatal("expired candidate revived")
	}
}

func TestStreamWinnerTimeoutReportsErrorWithoutReplay(t *testing.T) {
	cfg := config.StaticProvider(config.AppConfig{WinnerTimeoutSeconds: 1})
	var attempts, texts, failures int
	StreamParallel(context.Background(), nil, cfg, "gemini-2.5-flash", expressRaceDirectURI, func(ctx context.Context) <-chan StreamChunk {
		attempts++
		ch := make(chan StreamChunk, 1)
		ch <- StreamChunk{Data: &transform.GeminiChunk{Candidates: []*transform.Candidate{{Content: &transform.Content{Parts: []transform.Part{{Text: "first"}}}}}}}
		// Deliberately leave the channel open on cancellation: the relay
		// must notice its timer independently of the producer's behavior.
		return ch
	}, func(chunk StreamChunk) bool {
		if chunk.Err != nil {
			failures++
			if !chunk.Err.Truncated {
				t.Error("timeout must be marked truncated")
			}
		} else {
			texts++
		}
		return true
	}, nil)
	if attempts != 1 || texts != 1 || failures != 1 {
		t.Fatalf("attempts=%d texts=%d errors=%d", attempts, texts, failures)
	}
}
