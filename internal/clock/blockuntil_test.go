package clock

import (
	"testing"
	"time"
)

// test:clock-fake-block-until (D-267): BlockUntil returns once n timers are
// pending, so a test advances the clock only after the code under test is
// really waiting on it.
func TestClockFakeBlockUntil(t *testing.T) {
	f := NewFake(start())
	done := make(chan struct{})
	go func() {
		f.BlockUntil(2)
		close(done)
	}()
	f.After(time.Minute)
	select {
	case <-done:
		t.Fatal("returned with one waiter")
	default:
	}
	f.After(time.Hour)
	<-done
	f.Advance(time.Minute) // sync-advance: one timer is pending and due; it fires and is gone
	f.BlockUntil(1)
	f.BlockUntil(0)
}
