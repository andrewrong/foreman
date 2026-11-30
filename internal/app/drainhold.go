package app

import "github.com/andrewrong/foreman/internal/keeper/deploy"

// holdSessions is sched.Deps.Halted: no new session or L0 run while the
// global breaker is open (D-110 1) or while keeper's deploy drain marker is
// unexpired (D-139). Running sessions are not interrupted either way.
func (a *App) holdSessions(cfg Config) func() bool {
	draining := deploy.Draining(cfg.Home, cfg.Clock)
	return func() bool { return a.breaker.Halted() || draining() }
}
