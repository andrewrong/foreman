package session

import (
	"context"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Idle refresh of the project mirrors (D-190). Without it a project with no
// work leaves its mirror where the last stage fetched it.
const (
	// RefreshEvery is how long a mirror may go without a successful fetch
	// (from any caller) before the loop fetches it in the background; a failed
	// attempt also waits this long.
	RefreshEvery = 10 * time.Minute
	// RefreshTimeout bounds one background fetch, so a stage that waits for it
	// (Update shares the gate) waits at most this long.
	RefreshTimeout = 5 * time.Minute
)

// Refresher runs the idle refresh: at most one background fetch per mirror,
// none blocking the caller. Its zero value is ready.
type Refresher struct {
	mu      sync.Mutex
	state   map[*Mirror]*refreshTry
	running sync.WaitGroup
}

type refreshTry struct {
	busy bool
	last time.Time // start of the last attempt, or first sight of the mirror
}

// Tick starts a background Refetch of m when it is due. ctx is the daemon's
// own context: cancelling it stops the fetch. A failure is logged through logf
// without credentials (the error is scrubbed) and retried after RefreshEvery;
// it is no project fault. Refetch does not prune, so it cannot delete a branch
// a stage just put in with ImportBranch; the next stage Update prunes as
// before. A mirror seen for the first time starts its clock then, unless a
// fetch is already known.
func (s *Refresher) Tick(ctx context.Context, clk clock.Clock, name string, m *Mirror, logf func(string, ...any)) {
	now := clk.Now()
	s.mu.Lock()
	if s.state == nil {
		s.state = map[*Mirror]*refreshTry{}
	}
	t := s.state[m]
	if t == nil {
		t = &refreshTry{last: now}
		s.state[m] = t
	}
	last := m.LastUpdate()
	if t.last.After(last) {
		last = t.last
	}
	if t.busy || ctx.Err() != nil || now.Sub(last) < RefreshEvery {
		s.mu.Unlock()
		return
	}
	t.busy, t.last = true, now
	s.running.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.running.Done()
		fctx, cancel := clock.WithTimeout(ctx, clk, RefreshTimeout)
		defer cancel()
		err := m.Refetch(fctx)
		s.mu.Lock()
		t.busy = false
		s.mu.Unlock()
		if err != nil && ctx.Err() == nil && logf != nil {
			logf("mirror refresh %s failed, retrying in %s: %v", name, RefreshEvery, err)
		}
	}()
}

// Wait returns when no background fetch is left (they end on ctx
// cancellation or their timeout).
func (s *Refresher) Wait() { s.running.Wait() }
