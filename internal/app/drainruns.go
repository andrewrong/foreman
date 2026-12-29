package app

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// DrainGrace is how long a drain waits for an in-process Run (check, ci_watch,
// merge: no pid) before it goes back to pending, so keeper can always switch
// (D-255). A session is never waited for or stopped: it outlives the daemon,
// and the next one adopts it (D-680).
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

// drainWaiting lists the Runs a drain still waits for, "<role> run <id>": the
// in-process ones. Past DrainGrace they go back to pending instead.
func (a *App) drainWaiting(ctx context.Context) ([]string, error) {
	type run struct{ id, req, role string }
	var runs []run
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(req_id, ''), role FROM runs WHERE status IN ('running', 'killing') AND pid IS NULL ORDER BY id LIMIT 50`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r run
			if err := rows.Scan(&r.id, &r.req, &r.role); err != nil {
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
		if waited < DrainGrace {
			out = append(out, r.role+" run "+r.id)
			continue
		}
		var n int64
		if err := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'pending' WHERE id = ? AND status = 'running' AND pid IS NULL`, r.id)
			if err == nil {
				n, err = res.RowsAffected()
			}
			return err
		}); err != nil {
			return nil, err
		}
		if n > 0 && a.log != nil {
			a.log.Warn("drain: run stopped", "run", r.id, "req", r.req, "role", r.role, "waited", waited, "reason", "deploy/restart drain")
		}
	}
	return out, nil
}
