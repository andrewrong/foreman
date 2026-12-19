// Package toolwire is the daemon's side of the tool version table (D-537): the
// background run of the release watch, the planner and the onboarding ask, the
// text of `foreman tools` and the status line.
package toolwire

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Every is the least time between two runs of the steps. The release watch
// throttles itself to its own period (D-536); this only bounds how often the
// planner and the ask look at the projects.
const Every = 10 * time.Minute

// Step is one part of the run. A failing step does not stop the others.
type Step struct {
	Name string
	Run  func(ctx context.Context) error
}

// Runner runs its steps one after the other in one goroutine, off the
// scheduler tick: a slow mise call holds only this goroutine. At most one run is
// active.
type Runner struct {
	clk   clock.Clock
	steps []Step

	mu    sync.Mutex
	busy  bool
	last  time.Time
	fails map[string]string
	wg    sync.WaitGroup
}

// NewRunner returns a Runner over steps.
func NewRunner(clk clock.Clock, steps []Step) *Runner {
	return &Runner{clk: clk, steps: steps, fails: map[string]string{}}
}

// Start begins a run in the background unless one is active or the last started
// less than Every ago. It never blocks. The run ends when ctx does.
func (r *Runner) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clk.Now()
	if r.busy || ctx.Err() != nil || (!r.last.IsZero() && now.Sub(r.last) < Every) {
		return
	}
	r.busy, r.last = true, now
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.run(ctx)
		r.mu.Lock()
		r.busy = false
		r.mu.Unlock()
	}()
}

func (r *Runner) run(ctx context.Context) {
	for _, s := range r.steps {
		if ctx.Err() != nil {
			return
		}
		err := s.Run(ctx)
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return // shutdown, not a failure
		}
		r.mu.Lock()
		if err != nil {
			r.fails[s.Name] = err.Error()
		} else {
			delete(r.fails, s.Name)
		}
		r.mu.Unlock()
	}
}

// Wait returns when no run is active; the daemon calls it after ctx is cancelled.
func (r *Runner) Wait() { r.wg.Wait() }

// Failures are the steps whose last run failed, as "step: error", sorted.
func (r *Runner) Failures() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.fails))
	for name, e := range r.fails {
		out = append(out, fmt.Sprintf("%s: %s", name, e))
	}
	slices.Sort(out)
	return out
}
