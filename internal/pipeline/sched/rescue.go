package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// RoleRescuer is the role of the Runs of the rescuer stage.
const RoleRescuer = "rescuer"

// rescue runs the reconciler action of every pending or running rescuer Run
// (D-112): lease, session, then rescue_decision with the decision and guidance
// or rescue_failed (S26, H11). A rescuer Run belongs to a waiting(rescue) step
// or to a requirement on hold=rescue; its lease is kept under the run id. The
// notebook it is told is lifecycle's.
func (s *Scheduler) rescue(ctx context.Context) (bool, error) {
	if !s.anyRescue() {
		return false, nil
	}
	runs, err := lifecycle.OpenRescuerRuns(ctx, s.d.DB, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Rescue != nil && p.Open() })
	if err != nil {
		return false, err
	}
	progressed := false
	for _, run := range runs {
		if s.peekLease(run.ID) == nil {
			continue // no slot yet: dispatch orders it among the other candidates (D-189)
		}
		did, err := s.reconcileRescuer(ctx, run)
		progressed = progressed || did
		if err != nil {
			return progressed, fmt.Errorf("sched: rescuer run %s of %s: %w", run.ID, run.ReqID, err)
		}
	}
	return progressed, nil
}

func (s *Scheduler) reconcileRescuer(ctx context.Context, run lifecycle.RescuerRun) (bool, error) {
	req, err := s.loadReq(ctx, run.ReqID)
	if err != nil {
		return false, err
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return false, err
	}
	s.logRunStart(runRow{ID: run.ID, Role: RoleRescuer, Model: run.Model}, req.ID, run.StepID)
	lease, err := s.sessionLease(ctx, run.ID, p, req, "rescue", RoleRescuer)
	if err != nil || lease == nil {
		return true, err
	}
	end := func(ev model.Event) (bool, error) { // D-151: a Run-level failure is rescue_failed (S26, H11), not a Tick error
		sev := lifecycle.RescueEvent(ev)
		var err error
		if run.StepID != "" {
			_, err = s.apply(ctx, run.StepID, sev)
		} else {
			_, err = s.d.Engine.TransitionReq(ctx, s.d.DB, req.ID, sev)
		}
		if err != nil {
			return true, err
		}
		return true, s.finishRun(ctx, run.ID, ev)
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return end(failedEvent(model.EventRescueFailed, err))
	}
	in, err := lifecycle.RescueInput(ctx, s.d.DB, run)
	if err != nil {
		return end(failedEvent(model.EventRescueFailed, err))
	}
	job := SessionJob{RunID: run.ID, StepID: run.StepID, Role: RoleRescuer, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Rescue: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Rescue, job)
	if errors.Is(err, errCollect) {
		return end(failedEvent(model.EventRescueFailed, err))
	}
	if err != nil || !done {
		return true, err
	}
	return end(ev)
}
