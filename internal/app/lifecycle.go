package app

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

// lifecycleOf returns the state behind /health and /lifecycle/* (D-140),
// created on first use during wiring, before any goroutine runs.
func (a *App) lifecycleOf(clk clock.Clock) *server.Life {
	if a.life == nil {
		a.life = server.NewLife(clk, a.runningRuns)
	}
	return a.life
}

// holdSessions is sched.Deps.Halted: no new session or L0 run while the
// global breaker is open (D-110 1) or while keeper has the daemon draining
// for a deploy (D-140). Running sessions are not interrupted either way.
func (a *App) holdSessions(cfg Config) func() bool {
	life := a.lifecycleOf(cfg.Clock)
	return func() bool { return a.breaker.Halted() || life.Draining() }
}

// LifecycleHooks is the daemon's answer to keeper's service protocol.
func (a *App) LifecycleHooks(clk clock.Clock) *server.LifecycleHooks {
	return a.lifecycleOf(clk).Hooks()
}

// runningRuns lists the Runs that are executing, "<role> run <id>".
func (a *App) runningRuns(ctx context.Context) ([]string, error) {
	var out []string
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT role || ' run ' || id FROM runs WHERE status IN ('running', 'killing') ORDER BY id LIMIT 50`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}
