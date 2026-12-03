package sched

import (
	"context"
	"database/sql"
	"errors"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

type Ticker func(ctx context.Context) (bool, error) // the blueprint executor (bpexec, D-229)

// SetBlueprint installs the executor (the default does nothing); BlueprintHost
// is the host it runs its stages on.
func (s *Scheduler) SetBlueprint(t Ticker) { s.bp = t }
func (s *Scheduler) BlueprintHost() BPHost { return BPHost{s} }
func (s *Scheduler) blueprint(ctx context.Context) (bool, error) {
	active := map[string]bool{}
	if err := s.bpActive(ctx, active); err != nil {
		return false, err
	}
	s.prunePolls(active) // a cancelled or dropped requirement stops its L0 run and its CI poll
	s.pruneChecks(active)
	return s.bp(ctx)
}

type BPHost struct{ s *Scheduler } // lends the stage handlers via one pseudo step per requirement

func (h BPHost) Serves(id string) bool                { return h.s.pj(id) != nil }
func (h BPHost) Model(role string) string             { return h.s.d.Models[role] }
func (h BPHost) Dir(runID string) string              { return h.s.runDir(runID) }
func (h BPHost) Finished(runID, outcome string) error { return h.s.removeRunFiles(runID, outcome) }
func (h BPHost) Release(ctx context.Context, id string) error {
	return h.s.settle(ctx, h.s.takeLease(id+"/S1"))
}
func (h BPHost) step(req reqRow, state string) stepRow {
	st := stepRow{ID: req.ID + "/S1", ReqID: req.ID, Type: "code", State: "running", Stage: "code", Goal: req.Spec.Goal}
	if stage, ok := map[string]string{"checking": "check", "reviewing": "review", "ci_wait": "check", "merging": "merge"}[state]; ok {
		st.Stage = stage
	}
	if state == "test_planning" { // D-247: the author's findings live in their own scope
		st.ID, st.Stage = lifecycle.PlanScope(req.ID), "plan"
	}
	if state == "checking" || state == "reviewing" || state == "test_planning" { // D-238: the whole requirement's acceptance is this pseudo step's
		for _, a := range req.Spec.Outcome {
			st.Acceptance = append(st.Acceptance, a.ID)
		}
	}
	if state == "ci_wait" {
		st.Type, st.State = "integrate", "waiting"
	}
	return st
}

// Acquire takes the requirement's slot for a coding session. It is refused while
// the project is not served (D-127: failing onboarding privacy items) or its
// health gate is closed (D-104: the default branch fails its own L0, so the
// session's L0 failures would be the base's); the caller then waits and asks again.
func (h BPHost) Acquire(ctx context.Context, id string) (bool, error) {
	req, err := h.s.loadReq(ctx, id)
	if err != nil {
		return false, err
	}
	if !h.s.opens(id) {
		return false, nil
	}
	if p := h.s.pj(id); p != nil && p.CodeOpen != nil && !p.CodeOpen() {
		return false, nil
	}
	l, err := h.s.leaseFor(ctx, h.step(req, "coding"), req)
	return l != nil, err
}
func (h BPHost) Exec(ctx context.Context, id, runID, state string) (*model.Event, error) {
	req, err := h.s.loadReq(ctx, id)
	if err != nil {
		return nil, err
	}
	if l := h.s.peekLease(id + "/S1"); l != nil { // the lease survives a restart in runs.reserved (RT-5)
		if err := h.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE runs SET reserved = ? WHERE id = ?`, recover.ReservedJSON(l.Items()), runID)
			return err
		}); err != nil {
			return nil, err
		}
	}
	out := h.s.execute(ctx, h.step(req, state), req, runRow{ID: runID, Model: h.s.d.Models[map[string]string{"coding": "coder", "reviewing": "reviewer", "test_planning": "author"}[state]]})
	return out.Event, out.Err
}

// runPlan is the test plan stage (D-247): the author session writes the tests in
// the requirement's session repo; its head then goes through the program's gate
// (only test files, red for the right reason) in the stage's Finish. The lease
// is the one dispatch took for the requirement.
func (s *Scheduler) runPlan(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	held := st
	held.ID = lifecycle.BlueprintScope(req.ID)
	lease, err := s.leaseFor(ctx, held, req)
	if err != nil || lease == nil {
		return leaseWait(err)
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return fail(err)
	}
	job, err := s.sessionJob(ctx, st, req, run, RoleAuthor, repo, lease)
	if err != nil {
		return fail(err)
	}
	job.SessionBranch, job.Executable = req.Branch, rw.ExecutableAcceptance(req.Spec.Outcome, st.Acceptance)
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	if p.Author == nil {
		return fail(errors.New("no author stage configured for the test plan"))
	}
	ev, done, err := s.driveSession(ctx, p.Author, job)
	if err == nil && done {
		err = s.keepTestPlan(ctx, req.ID, job.RunDir)
	}
	return session(ev, done, err)
}

// planHead is the head the test plan gate passed for a blueprint requirement ("" for
// any other flow or before the plan), the baseline the check holds the tests to (D-249).
func (s *Scheduler) planHead(ctx context.Context, reqID string) (string, error) {
	var head string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.plan_head'), '') FROM requirements WHERE id = ?`, reqID).Scan(&head)
	})
	return head, err
}

// bpActive adds to active the pseudo steps of the blueprint requirements in a state
// the executor drives with a background L0 run or a CI poll (D-239); the prune of
// polls and L0 runs of requirements no longer in those states keys on them.
func (s *Scheduler) bpActive(ctx context.Context, active map[string]bool) error {
	return s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE flow = 'blueprint' AND json_extract(bp, '$.state') IN ('checking', 'ci_wait')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			active[id+"/S1"] = true
		}
		return rows.Err()
	})
}
