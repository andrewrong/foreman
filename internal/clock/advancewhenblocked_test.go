package clock

import (
	"testing"
	"time"
)

// test:clock-fake-advance-when-blocked (D-705): AdvanceWhenBlocked moves the
// clock only once n timers are pending, and fires the ones that are due, the
// last one included.
func TestClockFakeAdvanceWhenBlocked(t *testing.T) {
	f := NewFake(start())
	first := f.After(time.Minute)
	done := make(chan struct{})
	go func() {
		f.AdvanceWhenBlocked(2, time.Minute)
		close(done)
	}()
	select {
	case <-first:
		t.Fatal("advanced with one of two timers pending")
	case <-done:
		t.Fatal("returned with one of two timers pending")
	default:
	}
	second := f.After(time.Minute)
	<-done
	<-first
	<-second
	if got := f.Now(); !got.Equal(start().Add(time.Minute)) {
		t.Errorf("now = %v, want one minute after the start", got)
	}
}
