package sched

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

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
	progressed, err := s.bp(ctx)
	return progressed, errors.Join(err, s.recordWaitReasons(ctx)) // after the executor: why those still waiting wait
}

type BPHost struct{ s *Scheduler } // lends the stage handlers via one pseudo step per requirement

func (h BPHost) Serves(id string) bool {
	p := h.s.pj(id)
	return p != nil && (p.Held == nil || !p.Held())
}
func (h BPHost) Model(role string) string             { return h.s.d.Models[role] }
func (h BPHost) Dir(runID string) string              { return h.s.runDir(runID) }
func (h BPHost) Finished(runID, outcome string) error { return h.s.removeRunFiles(runID, outcome) }

// Launched reports whether the run's process was started (its launch lock is
// there), its pid read or not. Only a missing lock means it was not: any other
// error leaves the run as it is.
func (h BPHost) Launched(runID string) bool {
	_, err := os.Stat(filepath.Join(h.s.runDir(runID), recover.LockFileName))
	return !errors.Is(err, os.ErrNotExist)
}
func (h BPHost) Release(ctx context.Context, id string) error {
	return h.s.settle(ctx, h.s.takeLease(id+"/S1"))
}
func (h BPHost) step(req reqRow, state string) stepRow {
	st := stepRow{ID: req.ID + "/S1", ReqID: req.ID, Type: "code", State: "running", Stage: "code", Goal: req.Spec.Goal}
	if stage, ok := map[string]string{"checking": "check", "reviewing": "review", "ci_wait": "check", "merging": "merge"}[state]; ok {
		st.Stage = stage
	}
	if state == "coding" || state == "checking" || state == "reviewing" { // D-238, D-288: the whole requirement's acceptance is this pseudo step's, the coder's context included
		for _, a := range req.Spec.Outcome {
			st.Acceptance = append(st.Acceptance, a.ID)
		}
	}
	st.CoverTable = state == "ci_wait"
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
	st := h.step(req, state)
	if state == "ci_wait" { // D-362 1: past bp.due_at the stage tells "CI running" from "CI never started"
		var due string
		if err := h.s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.due_at'), '') FROM requirements WHERE id = ?`, id).Scan(&due)
		}); err != nil {
			return nil, err
		}
		st.Deadline, _ = time.Parse(rw.TimeLayout, due)
	}
	// The session starts with what the run row recorded (D-651): the model of
	// its tier, and medium effort for a high-tier review.
	run := runRow{ID: runID}
	if err := h.s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(model, ''), CASE WHEN role = 'reviewer' AND tier = 'high' THEN 'medium' ELSE '' END FROM runs WHERE id = ?`, runID).Scan(&run.Model, &run.Effort)
	}); err != nil {
		return nil, err
	}
	out := h.s.execute(ctx, st, req, run)
	return out.Event, out.Err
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
