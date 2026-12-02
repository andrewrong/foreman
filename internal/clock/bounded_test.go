package clock

import (
	"context"
	"testing"
	"time"
)

// test:loop-steps-bounded (D-202): a step that waits without end (a hung request, a
// stuck disk) is cut off at its limit on the injected clock, not a second before, so
// the loop that runs it goes on and its pulse stays fresh.
func TestLoopStepsBounded(t *testing.T) {
	f := NewFake(start())
	started, done := make(chan struct{}), make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		Bounded(context.Background(), f, 2*time.Minute, func(ctx context.Context) {
			close(started)
			<-ctx.Done() // a step that never returns on its own
			done <- context.Cause(ctx)
		})
	}()
	<-started
	f.Advance(2*time.Minute - time.Second)
	select {
	case err := <-done:
		t.Fatalf("the step was cut off a second early: %v", err)
	default:
	}
	f.Advance(time.Second)
	if err := <-done; err != context.DeadlineExceeded {
		t.Fatalf("step ended with %v, want the deadline", err)
	}
	<-returned // Bounded itself returned: the loop goes on
}
