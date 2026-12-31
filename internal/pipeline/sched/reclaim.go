package sched

import (
	"context"
	"database/sql"
	"errors"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// reclaim finishes the kill_run and kill_runs effects (state-machine.yaml
// reconciler row "Run marked by kill_run", D-168): a Run marked killing has its
// process group and strays killed, its lease settled, its run directory removed
// and its row written killed. Tick runs it after wake (before dispatch, so the freed
// slot is usable at once) and again at the end, for kills the reconcile phase made. Every part is idempotent: a Run whose process already
// exited is simply finished, and one that fails half way is picked up again
// next Tick (recover.Startup does the same for a crash). A Run killed while it
// was still pending (kill_run closes it at once) may already hold a lease: it is
// found by its non-empty reserved list and settled the same way.
func (s *Scheduler) reclaim(ctx context.Context) (bool, error) {
	if err := s.orphanRuns(ctx); err != nil {
		return false, err
	}
	type killing struct{ id, step, req string }
	var todo []killing
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(step_id, ''), req_id FROM runs WHERE status = 'killing' OR (status = 'killed' AND reserved <> '[]') ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k killing
			if err := rows.Scan(&k.id, &k.step, &k.req); err != nil {
				return err
			}
			todo = append(todo, k)
		}
		return rows.Err()
	})
	if err != nil || len(todo) == 0 {
		return false, err
	}
	var errs []error
	for _, k := range todo {
		errs = append(errs, s.reclaimRun(ctx, k.id, k.step, k.req))
	}
	return true, errors.Join(errs...)
}

func (s *Scheduler) reclaimRun(ctx context.Context, runID, stepID, reqID string) error {
	if _, err := s.d.Procs.KillRun(s.runDir(runID)); err != nil {
		return err
	}
	s.takeProc(runID)                                         // killed: its reaper finishes on its own
	if err := s.settle(ctx, s.takeLease(runID)); err != nil { // a requirement-level run keeps its lease under the run id
		return err
	}
	lease := stepID
	if lease == "" { // a blueprint stage's is kept under its pseudo step (BPHost.step)
		lease = reqID + "/S1"
	}
	// A step's lease is kept under the step id. A newer Run of the same step
	// (a hold that resumed at once) owns it now: leave that lease alone.
	live := false
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE req_id = ? AND COALESCE(step_id, '') = ? AND id <> ? AND status IN ('pending', 'running'))`,
			reqID, stepID, runID).Scan(&live)
	})
	if err != nil {
		return err
	}
	if !live {
		if err := s.settle(ctx, s.takeLease(lease)); err != nil {
			return err
		}
	}
	err = recover.RemoveRunDir(s.d.Home, runID)
	if terr := recover.RemoveShortTmp(s.d.TmpRoot, s.runDir(runID)); err == nil {
		err = terr
	}
	if err != nil {
		return err
	}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'killed', ended_at = ?, reserved = '[]' WHERE id = ? AND status IN ('killing', 'killed')`,
			s.d.Clock.Now().UTC().Format(rw.TimeLayout), runID)
		return err
	})
}

// orphanRuns marks for reclaim the live Runs of a historic legacy requirement
// (D-262): nothing drives them any more, so without this their process, session
// lease and run directory would stay for ever and keep Idle (and the keeper
// drain) from finishing. Runs of a blueprint requirement are left alone.
func (s *Scheduler) orphanRuns(ctx context.Context) error {
	const orphan = `req_id IN (SELECT id FROM requirements WHERE flow = 'legacy')`
	var found bool
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE status IN ('pending', 'running') AND `+orphan+`)`).Scan(&found)
	})
	if err != nil || !found {
		return err
	}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'killing' WHERE status = 'running' AND `+orphan); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'killed' WHERE status = 'pending' AND `+orphan)
		return err
	})
}
