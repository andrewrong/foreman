package app

import (
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

// lifecycleOf returns the state behind /health and /lifecycle/* (D-140),
// created on first use during wiring, before any goroutine runs.
func (a *App) lifecycleOf(clk clock.Clock) *server.Life {
	if a.life == nil {
		a.drain.clk = clk
		a.life = server.NewLife(clk, a.drainWaiting)
		a.life.Grace = DrainGrace
	}
	return a.life
}

// holdSessions is sched.Deps.Halted: no new session or L0 run while the
// global breaker is open (D-110 1) or while keeper has the daemon draining
// for a deploy (D-140). Running sessions are not interrupted either way.
func (a *App) holdSessions(cfg Config) func() bool {
	life := a.lifecycleOf(cfg.Clock)
	return func() bool { return a.breaker.Halted() || life.Draining() || a.volume.Held() || a.Watch.TmpLow() }
}

// LifecycleHooks is the daemon's answer to keeper's service protocol. Drain
// and Resume also mark the start and end of the drain grace (D-255).
func (a *App) LifecycleHooks(clk clock.Clock) *server.LifecycleHooks {
	life := a.lifecycleOf(clk)
	h := life.Hooks()
	drain, resume := h.Drain, h.Resume
	h.Drain = func(ttl time.Duration) {
		a.drain.begin(life.Draining())
		drain(ttl)
	}
	h.Resume = func() {
		a.drain.end()
		resume()
	}
	return h
}
