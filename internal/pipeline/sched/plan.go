package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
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
	started, err := s.startDeferredPlans(ctx)
	if err != nil {
		return started, err
	}
	runs, err := s.planning().OpenRuns(ctx, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Plan != nil && p.Open() })
	if err != nil {
		return false, err
	}
	progressed := started
	for _, run := range runs {
		if s.peekLease(run.ID) == nil {
			continue // it has no slot yet: dispatch orders it among the other candidates (D-189)
		}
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
	s.logRunStart(runRow{ID: run.ID, Role: RolePlanner, Model: run.Model}, req.ID, "")
	lease, err := s.sessionLease(ctx, run.ID, p, req, "plan", RolePlanner)
	if err != nil || lease == nil {
		return true, err // the Gate asks to wait: try again next Tick
	}
	// An error before or after the session that no retry will fix is the Run's failure, not the Tick's
	// (D-151): the planner Run ends with planner_failed, which table B counts (H04, H05).
	end := func(ev model.Event) (bool, error) {
		if err := s.planning().Apply(ctx, req.ID, ev); err != nil {
			return true, err
		}
		return true, s.finishRun(ctx, run.ID, ev)
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return end(failedEvent(model.EventPlannerFailed, err))
	}
	in, err := s.planning().Input(ctx, run.ID, req.ID, req.Spec)
	if err != nil {
		return end(failedEvent(model.EventPlannerFailed, err))
	}
	job := SessionJob{RunID: run.ID, Role: RolePlanner, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Plan: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Plan, job)
	if errors.Is(err, errCollect) {
		return end(failedEvent(model.EventPlannerFailed, err))
	}
	if err != nil || !done {
		return true, err
	}
	return end(ev)
}

// failedEvent is the Run-level failure event of a planner or rescuer Run, with the redacted error.
func failedEvent(name string, err error) model.Event {
	return model.Event{Name: name, Detail: recover.Redact(err.Error())}
}

// finishRun ends a Run that has no step: the Run row, its lease, its directory.
func (s *Scheduler) finishRun(ctx context.Context, runID string, ev model.Event) error {
	if err := s.endRun(ctx, runID, ev); err != nil {
		return err
	}
	if err := s.settle(ctx, s.takeLease(runID)); err != nil {
		return err
	}
	return s.removeRunFiles(runID, lifecycle.OutcomeOf(ev.Name))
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
		Priority: s.effPriority(req.ID, req.Priority, time.Time{}),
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
	progressed, err := s.planning().Derive(ctx, s.serves)
	if err != nil {
		return progressed, err
	}
	alerted, err := s.alertStalled(ctx) // what Derive could not fire is reported (D-172)
	return progressed || alerted, err
}
