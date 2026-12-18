package vertex

import (
	"context"
	"fmt"
	"sync"
	"time"
)

var (
	errCandidateRaceTimeout = fmt.Errorf("candidate race timeout: %w", context.DeadlineExceeded)  //nolint:gochecknoglobals
	errWinnerTimeout        = fmt.Errorf("winner transfer timeout: %w", context.DeadlineExceeded) //nolint:gochecknoglobals
)

type candidateLifetimeKey struct{}

// candidateLifetime 在不替换底层 HTTP 响应上下文的前提下切换首包等待定时器与流式传输超时定时器。
type candidateLifetime struct {
	mu         sync.Mutex
	ctx        context.Context
	cancel     context.CancelCauseFunc
	timer      *time.Timer
	deadline   time.Time
	winTimeout time.Duration
	lastRenew  time.Time
	generation uint64
	won        bool
}

func candidateLifetimeFrom(ctx context.Context) *candidateLifetime {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(candidateLifetimeKey{}).(*candidateLifetime)
	return c
}

func newCandidateLifetime(parent context.Context, raceTimeout time.Duration) *candidateLifetime {
	ctx, cancel := context.WithCancelCause(parent)
	c := &candidateLifetime{cancel: cancel} //nolint:exhaustruct
	c.ctx = context.WithValue(ctx, candidateLifetimeKey{}, c)
	c.mu.Lock()
	c.armLocked(raceTimeout, errCandidateRaceTimeout)
	c.mu.Unlock()
	context.AfterFunc(ctx, func() {
		c.mu.Lock()
		if c.timer != nil {
			c.timer.Stop()
		}
		c.mu.Unlock()
	})
	return c
}

func (c *candidateLifetime) armLocked(timeout time.Duration, cause error) {
	c.generation++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.deadline = time.Time{}
	if timeout <= 0 {
		return
	}
	c.deadline = time.Now().Add(timeout)
	generation := c.generation
	c.timer = time.AfterFunc(timeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if generation == c.generation {
			c.cancel(cause)
		}
	})
}

func (c *candidateLifetime) win(timeout time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.won || c.ctx.Err() != nil {
		return false
	}
	// 已过截止时间但定时器回调尚未触发时，直接判定为超时。
	if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
		c.cancel(errCandidateRaceTimeout)
		return false
	}
	c.won = true
	c.winTimeout = timeout
	c.lastRenew = time.Now()
	c.armLocked(timeout, errWinnerTimeout)
	return true
}

func (c *candidateLifetime) renewWinner(force bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.won || c.winTimeout <= 0 || c.ctx.Err() != nil {
		return
	}
	now := time.Now()
	if !force {
		minInterval := min(5*time.Second, c.winTimeout/4)
		if minInterval > 0 && now.Sub(c.lastRenew) < minInterval {
			return
		}
	}
	c.lastRenew = now
	c.armLocked(c.winTimeout, errWinnerTimeout)
}

func (c *candidateLifetime) disarm() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.ctx.Err() == nil {
		c.armLocked(0, errCandidateRaceTimeout)
	}
	c.mu.Unlock()
}

func (c *candidateLifetime) close() {
	c.mu.Lock()
	c.generation++
	if c.timer != nil {
		c.timer.Stop()
	}
	c.cancel(context.Canceled)
	c.mu.Unlock()
}
