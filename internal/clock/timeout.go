package clock

import (
	"context"
	"time"
)

// Bounded runs step with a context that ends after d on clk (cause
// context.DeadlineExceeded). It does not return before step does: the step is cut
// off through its context, as a request to a remote service is (D-202).
func Bounded(ctx context.Context, clk Clock, d time.Duration, step func(context.Context)) {
	c, cancel := WithTimeout(ctx, clk, d)
	defer cancel()
	step(c)
}

// WithTimeout is context.WithTimeout on clk: the returned context is cancelled
// (with context.DeadlineExceeded as its cause) once clk has advanced by d, so
// tests drive it with a fake clock (C-05). The timer is created before the
// function returns, so a fake clock sees it before any Advance.
func WithTimeout(parent context.Context, clk Clock, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	t := clk.NewTimer(d)
	go func() {
		defer t.Stop()
		select {
		case <-t.C():
			cancel(context.DeadlineExceeded)
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(context.Canceled) }
}
