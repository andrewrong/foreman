package waits

import (
	"context"
	"testing"
	"time"
	. "time"
)

func TestWaits(t *testing.T) {
	<-time.After(1)                                                       // want `time\.After waits on the real clock`
	ctx, cancel := context.WithDeadline(context.Background(), time.Now()) // want `context\.WithDeadline waits on the real clock`
	_, _ = ctx, cancel
	_ = NewTicker     // want `time\.NewTicker waits on the real clock`
	tick := time.Tick // want `time\.Tick waits on the real clock`
	_ = tick
	_ = time.Now() // reading the clock is not a wait; forbidigo owns it in tests
	_ = time.Now().After(time.Now())
	context.WithTimeout(context.Background(), time.Minute) // hang-guard: never elapses
}
