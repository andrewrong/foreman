package kit

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
)

type SyncBuf struct {
	Mu sync.Mutex
	B  bytes.Buffer
}

func (s *SyncBuf) Write(p []byte) (int, error) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.B.Write(p)
}

func (s *SyncBuf) String() string {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.B.String()
}

// Serving is a running Serve. The loop reports every tick and heartbeat on a
// channel, so a test advances the fake clock and then waits for exactly the
// event it caused: nothing sleeps.
type Serving struct {
	t      *testing.T
	Clk    *clock.Fake
	cancel context.CancelFunc
	done   chan error
	Ticks  chan bool
	Beats  chan struct{}
	Out    *SyncBuf
}

// Step moves the clock by d and waits for the tick that causes.
func (sv *Serving) Step(d time.Duration) bool {
	sv.t.Helper()
	sv.Clk.Advance(d)
	return <-sv.Ticks
}

// Stop shuts the loop down and waits for Serve to return.
func (sv *Serving) Stop() {
	sv.t.Helper()
	sv.cancel()
	if err := <-sv.done; err != nil {
		sv.t.Fatalf("Serve = %v, want nil on shutdown", err)
	}
}

// Serve runs a.Serve in the background on the fake clock.
func Serve(t *testing.T, a *app.App, cfg app.Config, clk *clock.Fake, tick time.Duration, afterTick func()) *Serving {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	sv := &Serving{t: t, Clk: clk, cancel: cancel, done: make(chan error, 1),
		Ticks: make(chan bool, 1000), Beats: make(chan struct{}, 1000), Out: &SyncBuf{}}
	t.Cleanup(cancel)
	go func() {
		sv.done <- a.Serve(ctx, cfg, app.LoopOptions{Tick: tick, Out: sv.Out,
			OnTick: func(progressed bool, err error) {
				if err != nil {
					t.Errorf("tick error: %v", err)
				}
				a.WaitBackground() // the test moves the clock only once the tick's background checks are over
				a.WaitRewarm()     // and its re-warm (D-687)
				if afterTick != nil {
					afterTick()
				}
				sv.Ticks <- progressed
			},
			OnBeat: func() { sv.Beats <- struct{}{} }})
	}()
	return sv
}
