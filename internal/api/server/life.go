package server

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Health windows of foremand (keeper.yaml foreman_self.health, D-140).
const (
	// TickStale is how long the scheduler loop may go without starting or
	// finishing a tick before /health says 503; the heartbeat's own limit.
	TickStale = HeartbeatStale
	// LaunchFailWindow is how long a failed session launch counts, when no
	// launch has succeeded since.
	LaunchFailWindow = 10 * time.Minute
)

// Life is the state behind the loopback /health and /lifecycle/* endpoints
// (D-140): what the scheduler loop and the session launches report, and the
// drain keeper asks for before it replaces the daemon.
type Life struct {
	clk clock.Clock
	// Grace is how long a drain lets a running session go on (0: not known).
	Grace time.Duration
	// running lists the Runs that are executing; the drain is ready when it is
	// empty. It reads the work database.
	running func(ctx context.Context) ([]string, error)

	mu            sync.Mutex
	drainUntil    time.Time // zero: not draining
	lastTick      time.Time
	seq           int // orders launch outcomes
	okSeq, errSeq int
	errAt         time.Time
	lastErr       string
}

// NewLife is the state of a daemon that has just started: its loop counts as
// fresh, as the heartbeat does.
func NewLife(clk clock.Clock, running func(ctx context.Context) ([]string, error)) *Life {
	return &Life{clk: clk, lastTick: clk.Now(), running: running}
}

// Ticked records that the scheduler loop is alive.
func (l *Life) Ticked() {
	l.mu.Lock()
	l.lastTick = l.clk.Now()
	l.mu.Unlock()
}

// Launched records the outcome of one session launch: the sandboxed process
// start, not the preparation before it.
func (l *Life) Launched(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	if err == nil {
		l.okSeq = l.seq
		return
	}
	l.errSeq, l.errAt, l.lastErr = l.seq, l.clk.Now(), err.Error()
}

// Health is foremand's own rule: the loop ticked recently, and session
// launches are not failing (a failure inside the window with no success after
// it). Draining, an open breaker and failing project health checks are states,
// not a broken daemon, so they do not count.
func (l *Life) Health() HealthInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clk.Now()
	if age := now.Sub(l.lastTick); age > TickStale {
		return HealthInfo{Stalled: true, Reason: fmt.Sprintf("the scheduler loop has not ticked for %s", age.Round(time.Second))}
	}
	if l.errSeq > l.okSeq && now.Sub(l.errAt) < LaunchFailWindow {
		msg := l.lastErr
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return HealthInfo{Reason: fmt.Sprintf("session launch failed at %s and none has succeeded since: %s", l.errAt.UTC().Format(time.RFC3339), msg)}
	}
	return HealthInfo{OK: true}
}

// Draining reports whether keeper's drain is in effect; it lifts itself when
// its ttl has passed.
func (l *Life) Draining() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.drainUntil.IsZero() && l.clk.Now().Before(l.drainUntil)
}

// Drain starts a drain that lifts itself after ttl.
func (l *Life) Drain(ttl time.Duration) {
	l.mu.Lock()
	l.drainUntil = l.clk.Now().Add(ttl)
	l.mu.Unlock()
}

// Resume lifts the drain now.
func (l *Life) Resume() {
	l.mu.Lock()
	l.drainUntil = time.Time{}
	l.mu.Unlock()
}

// State is GET /lifecycle/drain: ready once draining and no Run is running.
// Pending Runs are not waited for: nothing starts them while the drain holds.
func (l *Life) State() DrainInfo {
	l.mu.Lock()
	until := l.drainUntil
	l.mu.Unlock()
	if until.IsZero() || !l.clk.Now().Before(until) {
		return DrainInfo{}
	}
	info := DrainInfo{Draining: true, Until: until, Grace: l.Grace}
	ctx, cancel := clock.WithTimeout(context.Background(), l.clk, 5*time.Second)
	defer cancel()
	running, err := l.running(ctx)
	if err != nil { // never ready on a guess
		info.WaitingOn = []string{"cannot read running runs: " + err.Error()}
		return info
	}
	info.WaitingOn = running
	info.Ready = len(running) == 0
	return info
}

// Hooks is l as the answers of the service protocol.
func (l *Life) Hooks() *LifecycleHooks {
	return &LifecycleHooks{Health: l.Health, Drain: l.Drain, State: l.State, Resume: l.Resume}
}
