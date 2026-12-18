package express

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestIdleWatchWithoutQueueTimeoutStartsAtFirstByte(t *testing.T) {
	ctx, watch := newIdleWatchWithCause(t.Context(), 0, 20*time.Millisecond, ErrAttemptWaitTimeout)
	defer watch.close()
	select {
	case <-ctx.Done():
		t.Fatalf("canceled while waiting for first byte: %v", context.Cause(ctx))
	case <-time.After(40 * time.Millisecond):
	}
	watch.progress()
	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), ErrIdleTimeout) || errors.Is(context.Cause(ctx), ErrAttemptWaitTimeout) {
			t.Fatalf("incorrect cause: %v", context.Cause(ctx))
		}
	case <-time.After(time.Second):
		t.Fatal("body idle timer did not start after first byte")
	}
}

func TestWatchedBodyCloseInterruptsBlockedReadWithoutOnError(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, watch := newIdleWatchWithCause(t.Context(), time.Second, time.Second, ErrAttemptWaitTimeout)
	defer watch.close()
	var errorCalled bool
	b := &watchedBody{
		ReadCloser: pr,
		ctx:        ctx,
		watch:      watch,
		onError:    func(error) { errorCalled = true },
	}
	errCh := make(chan error, 1)
	go func() {
		var buf [8]byte
		_, err := b.Read(buf[:])
		errCh <- err
	}()
	time.Sleep(15 * time.Millisecond)
	_ = b.Close()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected read error on closed pipe")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked read did not unblock on Close")
	}
	if errorCalled {
		t.Fatal("onError must not trigger when body was closed by caller")
	}
}
