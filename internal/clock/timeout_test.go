package clock

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWithTimeoutFollowsTheClock(t *testing.T) {
	f := NewFake(start())
	ctx, cancel := WithTimeout(context.Background(), f, time.Minute)
	defer cancel()
	f.Advance(59 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("cancelled before the timeout")
	}
	f.Advance(time.Second)
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		t.Fatalf("cause = %v, want deadline exceeded", context.Cause(ctx))
	}
}

func TestWithTimeoutCancelStopsTheTimer(t *testing.T) {
	f := NewFake(start())
	ctx, cancel := WithTimeout(context.Background(), f, time.Minute)
	cancel()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), context.Canceled) {
		t.Fatalf("cause = %v, want canceled", context.Cause(ctx))
	}
}
