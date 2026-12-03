package app

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/clock"
)

// DrainGrace is how long a drain waits for Runs that are really executing
// (D-255). After it the drain stops waiting: sessions are killed (their rows go
// through the crash path, which keeps the harness session for session_resume)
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

// graceOver tells whether the drain in force has outlasted DrainGrace.
func (d *drainTrack) graceOver() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.since.IsZero() && d.clk.Now().Sub(d.since) >= DrainGrace
}

type drainRun struct {
	label, dir string
	hasPid     bool
	pid        int
	start      string
}

// drainWaiting lists the Runs a drain still waits for, "<role> run <id>" (D-255).
// A Run whose process is gone is not waited for: its row is left to the
// session driver's crash path. A live session or an in-process Run (check,
// ci_watch, merge: no pid) is waited for during DrainGrace; after it a session
// is killed and an in-process Run goes back to pending, and neither is waited for.
func (a *App) drainWaiting(ctx context.Context) ([]string, error) {
	var runs []drainRun
	var ids []string
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, role || ' run ' || id, COALESCE(dir, ''), pid, COALESCE(pid_start, '') FROM runs WHERE status IN ('running', 'killing') ORDER BY id LIMIT 50`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var pid sql.NullInt64
			var r drainRun
			if err := rows.Scan(&id, &r.label, &r.dir, &pid, &r.start); err != nil {
				return err
			}
			r.hasPid, r.pid = pid.Valid, int(pid.Int64)
			runs, ids = append(runs, r), append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	over := a.drain.graceOver()
	var out []string
	for i, r := range runs {
		switch {
		case r.hasPid && !stages.ProcAlive(r.pid, r.start):
			// gone: counts as ended
		case !over:
			out = append(out, r.label)
		case r.hasPid:
			if r.dir != "" {
				_, _ = stages.LaunchProcs{}.KillRun(r.dir)
			}
		default:
			err := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'pending' WHERE id = ? AND status = 'running' AND pid IS NULL`, ids[i])
				return err
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
