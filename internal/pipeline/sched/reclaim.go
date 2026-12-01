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
	type killing struct{ id, step string }
	var todo []killing
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(step_id, '') FROM runs WHERE status = 'killing' OR (status = 'killed' AND reserved <> '[]') ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k killing
			if err := rows.Scan(&k.id, &k.step); err != nil {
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
		errs = append(errs, s.reclaimRun(ctx, k.id, k.step))
	}
	return true, errors.Join(errs...)
}

func (s *Scheduler) reclaimRun(ctx context.Context, runID, stepID string) error {
	if _, err := s.d.Procs.KillRun(s.runDir(runID)); err != nil {
		return err
	}
	s.takeProc(runID)                                         // killed: its reaper finishes on its own
	if err := s.settle(ctx, s.takeLease(runID)); err != nil { // a planner or rescuer keeps its lease under the run id
		return err
	}
	if stepID != "" {
		// A step's lease is kept under the step id. A newer Run of the same step
		// (a hold that resumed at once) owns it now: leave that lease alone.
		live := false
		err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE step_id = ? AND id <> ? AND status IN ('pending', 'running'))`,
				stepID, runID).Scan(&live)
		})
		if err != nil {
			return err
		}
		if !live {
			if err := s.settle(ctx, s.takeLease(stepID)); err != nil {
				return err
			}
		}
	}
	err := recover.RemoveRunDir(s.d.Home, runID)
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

// orphanRuns marks for reclaim the live planner Runs whose requirement is no
// longer in hold=replan, and the requirement-level rescuer Runs whose
// requirement is no longer in hold=rescue (D-172). plan and rescue only drive
// the Runs of a requirement in their hold, so without this the process, session
// lease and run directory of such a Run would stay for ever. A hold that moves
// on (rescue, owner or foreman trigger) or a crash between a planner_ok and the
// end of its Run leaves one behind.
func (s *Scheduler) orphanRuns(ctx context.Context) error {
	const orphan = `((role = 'planner' AND req_id IN (SELECT id FROM requirements WHERE status <> 'submitted' OR hold <> 'replan'))
		OR (role = 'rescuer' AND step_id IS NULL AND req_id IN (SELECT id FROM requirements WHERE status <> 'submitted' OR hold <> 'rescue')))`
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
