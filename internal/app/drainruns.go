package app

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// DrainGrace is how long a drain waits for Runs that are really executing
// (D-255). After it the drain stops waiting: sessions are killed (their rows go
// through the crash path, which keeps the harness session for session_resume,
// but count no failure, D-658)
// and in-process Runs go back to pending, so keeper can always switch.
const DrainGrace = 10 * time.Minute

// drainTrack remembers when the drain in force began.
type drainTrack struct {
	mu    sync.Mutex
	clk   clock.Clock
	since time.Time
}

// begin starts the grace unless a drain is already in force (keeper asks again
// when it polls a service that lost the drain; that must not extend the grace).
func (d *drainTrack) begin(inForce bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !inForce || d.since.IsZero() {
		d.since = d.clk.Now()
	}
}

func (d *drainTrack) end() {
	d.mu.Lock()
	d.since = time.Time{}
	d.mu.Unlock()
}

// waited is how long the drain in force has lasted (0: none).
func (d *drainTrack) waited() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.since.IsZero() {
		return 0
	}
	return d.clk.Now().Sub(d.since)
}

type drainRun struct {
	id, req, role, dir, start string
	pid                       sql.NullInt64 // not Valid: an in-process Run
}

// drainWaiting lists the Runs a drain still waits for, "<role> run <id>" (D-255).
// A Run whose process is gone is not waited for (the crash path has its row); a
// live session or an in-process Run (no pid) is until DrainGrace, then stopRun.
func (a *App) drainWaiting(ctx context.Context) ([]string, error) {
	var runs []drainRun
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(req_id, ''), role, COALESCE(dir, ''), pid, COALESCE(pid_start, '') FROM runs WHERE status IN ('running', 'killing') ORDER BY id LIMIT 50`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r drainRun
			if err := rows.Scan(&r.id, &r.req, &r.role, &r.dir, &r.pid, &r.start); err != nil {
				return err
			}
			runs = append(runs, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	waited := a.drain.waited()
	var out []string
	for _, r := range runs {
		switch {
		case r.pid.Valid && !stages.ProcAlive(int(r.pid.Int64), r.start):
			// gone: counts as ended
		case waited < DrainGrace:
			out = append(out, r.role+" run "+r.id)
		default:
			if err := a.stopRun(ctx, r, waited); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// stopRun logs and stops a Run past the grace. A session is marked first, so
// whoever collects it, also after a restart, counts no infra failure (D-658).
func (a *App) stopRun(ctx context.Context, r drainRun, waited time.Duration) error {
	query, args := `UPDATE runs SET status = 'pending' WHERE id = ? AND status = 'running' AND pid IS NULL`, []any{r.id}
	if r.pid.Valid {
		query, args = `UPDATE runs SET note = ? WHERE id = ? AND status = 'running' AND note IS NOT ?`, []any{rows.DrainNote, r.id, rows.DrainNote}
	}
	var n int64
	err := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err == nil {
			n, err = res.RowsAffected()
		}
		return err
	})
	if err != nil {
		return err
	}
	if n > 0 && a.log != nil {
		a.log.Warn("drain: session stopped", "run", r.id, "req", r.req, "role", r.role, "waited", waited, "reason", "deploy/restart drain")
	}
	if r.pid.Valid && r.dir != "" {
		_, _ = stages.LaunchProcs{}.KillRun(r.dir)
	}
	return nil
}
