package sched

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

// RolePlanner is the role of the Runs of the planner stage.
const RolePlanner = "planner"

// plan runs the reconciler action of every pending or running planner Run
// (state-machine.yaml reconciler, hold=replan): lease, session, then planner_ok
// with the plan or planner_failed through table B (H03 to H05). A planner Run
// belongs to a requirement, not to a step; its lease is kept under the run id.
// What the planner is told and how its result is applied is package planning's.
func (s *Scheduler) plan(ctx context.Context) (bool, error) {
	if !s.anyPlan() {
		return false, nil
	}
	runs, err := s.planning().OpenRuns(ctx, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Plan != nil && p.open() })
	if err != nil {
		return false, err
	}
	progressed := false
	for _, run := range runs {
		did, err := s.reconcilePlanner(ctx, run)
		progressed = progressed || did
		if err != nil {
			return progressed, fmt.Errorf("sched: planner run %s of %s: %w", run.ID, run.ReqID, err)
		}
	}
	return progressed, nil
}

func (s *Scheduler) reconcilePlanner(ctx context.Context, run lifecycle.PlannerRun) (bool, error) {
	req, err := s.loadReq(ctx, run.ReqID)
	if err != nil {
		return false, err
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return false, err
	}
	if err := s.markRunning(ctx, run.ID); err != nil {
		return false, err
	}
	s.logRunStart(runRow{ID: run.ID, Role: RolePlanner, Model: run.Model}, req.ID, "")
	lease, err := s.sessionLease(ctx, run.ID, p, req, "plan", RolePlanner)
	if err != nil || lease == nil {
		return true, err // the Gate asks to wait: try again next Tick
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return true, err
	}
	in, err := s.planning().Input(ctx, run.ID, req.ID, req.Spec)
	if err != nil {
		return true, err
	}
	job := SessionJob{RunID: run.ID, Role: RolePlanner, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Plan: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Plan, job)
	if err != nil || !done {
		return true, err
	}
	if err := s.planning().Apply(ctx, req.ID, ev); err != nil {
		return true, err
	}
	if err := s.endRun(ctx, run.ID, ev); err != nil {
		return true, err
	}
	if err := s.settle(ctx, s.takeLease(run.ID)); err != nil {
		return true, err
	}
	return true, s.removeRunFiles(run.ID, outcomeOf(ev.Name))
}

// sessionLease returns the session-slot lease of a Run of a requirement-level
// role, kept under the run id; it asks the Gate when the Run has none yet (nil
// lease: the Gate says wait).
func (s *Scheduler) sessionLease(ctx context.Context, runID string, p *Project, req reqRow, stage, role string) (*gate.Lease, error) {
	if lease := s.peekLease(runID); lease != nil {
		return lease, nil
	}
	dec, err := s.d.Gate.Acquire(ctx, gate.Demand{
		Items:    []gate.Item{{Resource: "local/slots/session", Amount: 1}},
		Priority: priorityOf(req.Priority),
		Caller:   gate.Caller{Project: p.Name, RequirementID: req.ID, Stage: stage, Role: role},
	})
	if err != nil || !dec.Allowed() {
		return nil, err
	}
	s.hold(runID, dec.Lease)
	return dec.Lease, s.saveReserved(ctx, runID, dec.Lease)
}

// saveReserved persists the items of a Run's lease in runs.reserved, from which
// a restarted foremand rebuilds the ledger (RT-5).
func (s *Scheduler) saveReserved(ctx context.Context, runID string, l *gate.Lease) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET reserved = ? WHERE id = ?`, recover.ReservedJSON(l.Items()), runID)
		return err
	})
}

// derive evaluates the derived triggers DT-1 and DT-2 (lifecycle.Planning.Derive).
func (s *Scheduler) derive(ctx context.Context) (bool, error) {
	return s.planning().Derive(ctx, s.serves)
}
