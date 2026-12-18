package express

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

var ErrIdleTimeout = errors.New("express: upstream returned no new data before idle timeout")
var ErrAttemptWaitTimeout = fmt.Errorf("express: waiting for upstream first byte timed out: %w", ErrIdleTimeout)

// idleWatch 使用单个可重置定时器监控单次上游尝试的首包等待超时与流式空闲超时。
type idleWatch struct {
	mu       sync.Mutex
	timer    *time.Timer
	cancel   context.CancelCauseFunc
	stopped  bool
	duration time.Duration
	bodyIdle time.Duration
	cause    error
}

func newIdleWatchWithCause(parent context.Context, d, bodyIdle time.Duration, initialCause error) (context.Context, *idleWatch) {
	if initialCause == nil {
		initialCause = ErrAttemptWaitTimeout
	}
	ctx, cancel := context.WithCancelCause(parent)
	w := &idleWatch{cancel: cancel, duration: d, bodyIdle: bodyIdle, cause: initialCause}
	if d > 0 {
		w.startTimer()
	}
	return ctx, w
}

func (w *idleWatch) startTimer() {
	w.timer = time.AfterFunc(w.duration, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.stopped {
			w.stopped = true
			w.cancel(w.cause)
		}
	})
}
func (w *idleWatch) progress() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.stopped {
		w.duration = w.bodyIdle
		w.cause = ErrIdleTimeout
		if w.timer == nil {
			w.startTimer()
		} else {
			w.timer.Reset(w.duration)
		}
	}
}
func (w *idleWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
	}
	w.cancel(context.Canceled)
}

type watchedBody struct {
	progress *stats.UpstreamAttempt
	io.ReadCloser
	ctx         context.Context
	watch       *idleWatch
	onError     func(error)
	onFirstByte func(time.Time)
	once        sync.Once
	closed      atomic.Bool
	firstByteAt time.Time
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		if b.firstByteAt.IsZero() {
			b.firstByteAt = time.Now()
			b.progress.MarkFirstData()
			if b.onFirstByte != nil {
				b.onFirstByte(b.firstByteAt)
			}
		}
		b.watch.progress()
	}
	if err != nil {
		b.progress.Close()
	}
	if err != nil && err != io.EOF && !b.closed.Load() {
		if cause := context.Cause(b.ctx); cause != nil {
			err = cause
		}
		b.once.Do(func() {
			if b.onError != nil {
				b.onError(err)
			}
		})
	}
	return n, err
}

func (b *watchedBody) Close() error {
	b.closed.Store(true)
	b.progress.Close()
	return b.ReadCloser.Close()
}
