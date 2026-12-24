package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// RoleIntake is the role of the Runs of the intake stage.
const RoleIntake = "intake"

// intake is the scheduler phase of the owner's conversation (D-098): it starts
// one intake Run for every draft that has owner messages nobody answered and no
// Run in flight (so messages that arrive during a Run wait and merge into the
// next one, ④), then drives every pending or running intake Run. Without the
// stage or the reply channel it does nothing. The draft side is package
// draft's; what needs a lease, a session or a process stays here.
func (s *Scheduler) intake(ctx context.Context) (bool, error) {
	dr := s.Drafts()
	reply := dr.Replier()
	if !s.anyIntake() || reply == nil {
		return false, nil
	}
	started, err := dr.StartRuns(ctx, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Intake != nil && p.Open() }, s.d.IntakeModel)
	if err != nil {
		return started, err
	}
	runs, err := dr.OpenRuns(ctx, s.opens)
	if err != nil {
		return started, err
	}
	progressed := started
	var errs []error // one draft's failing Run does not hold the other drafts back (D-151)
	for _, run := range runs {
		did, err := s.reconcileIntake(ctx, run, reply)
		progressed = progressed || did
		if err != nil {
			errs = append(errs, fmt.Errorf("sched: intake run %s of %s: %w", run.ID, run.ReqID, err))
		}
	}
	return progressed, errors.Join(errs...)
}

// reconcileIntake runs the reconciler action of one intake Run: lease, a
// throwaway copy of the project, the session, then the stored draft and the
// reply to the owner. The copy is never fetched back, so whatever the session
// writes there is lost with it.
func (s *Scheduler) reconcileIntake(ctx context.Context, run lifecycle.IntakeRun, reply lifecycle.Replier) (bool, error) {
	reqID, dr := run.ReqID, s.Drafts()
	d, err := dr.Load(ctx, reqID)
	if err != nil {
		return false, err
	}
	if d.Discarded() {
		return true, s.discardIntake(ctx, run.ID, reqID)
	}
	p, err := s.pjOf(reqID)
	if err != nil {
		return false, err
	}
	if p.Intake == nil {
		return false, nil
	}
	s.logRunStart(runRow{ID: run.ID, Role: RoleIntake, Model: run.Model}, reqID, "")
	lease := s.peekLease(run.ID)
	if lease == nil {
		dec, err := s.d.Gate.Acquire(ctx, gate.Demand{
			Items:    []gate.Item{{Resource: "local/slots/session", Amount: 1}},
			Priority: priorityOf("P2"),
			Caller:   gate.Caller{Project: p.Name, RequirementID: reqID, Stage: RoleIntake, Role: RoleIntake},
		})
		if err != nil || !dec.Allowed() {
			return true, err
		}
		lease = dec.Lease
		s.hold(run.ID, lease)
		if err := s.saveReserved(ctx, run.ID, lease); err != nil {
			return true, err
		}
	}
	copyDir := filepath.Join(s.d.Home, "projects", p.Name, "sessions", "intake-"+run.ID)
	repo := copyDir
	if _, err := os.Stat(copyDir); err != nil {
		if repo, err = p.Workspace.CreateSessionRepo(ctx, reqID, copyDir); err != nil {
			return true, err
		}
	}
	in, err := dr.Input(ctx, run.ID, d)
	if err != nil {
		return true, err
	}
	job := SessionJob{RunID: run.ID, Role: RoleIntake, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Intake: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Intake, job)
	if err != nil || !done {
		return true, err
	}
	if err := dr.Finish(ctx, run.ID, d, ev, reply); err != nil {
		return true, err
	}
	if err := s.endRun(ctx, run.ID, ev); err != nil {
		return true, err
	}
	if err := s.settle(ctx, s.takeLease(run.ID)); err != nil {
		return true, err
	}
	if err := os.RemoveAll(copyDir); err != nil {
		return true, err
	}
	return true, s.removeRunFiles(run.ID, rows.OutcomeOf(ev.Name))
}

// discardIntake ends the Run of a draft that was cancelled or submitted while
// it waited or ran: a live session is killed and nothing is stored or sent.
func (s *Scheduler) discardIntake(ctx context.Context, runID, reqID string) error {
	if _, err := s.d.Procs.KillRun(s.runDir(runID)); err != nil {
		return err
	}
	if err := s.endRun(ctx, runID, model.Event{}); err != nil {
		return err
	}
	if err := s.settle(ctx, s.takeLease(runID)); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.d.Home, "projects", s.nameOf(reqID), "sessions", "intake-"+runID)); err != nil {
		return err
	}
	return s.removeRunFiles(runID, "ok")
}
