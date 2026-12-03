package sched

import (
	"context"
	"database/sql"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
)

type Ticker func(ctx context.Context) (bool, error) // the blueprint executor (bpexec, D-229)

// SetBlueprint installs the executor (the default does nothing); BlueprintHost
// is the host it runs its stages on.
func (s *Scheduler) SetBlueprint(t Ticker)                       { s.bp = t }
func (s *Scheduler) BlueprintHost() BPHost                       { return BPHost{s} }
func (s *Scheduler) blueprint(ctx context.Context) (bool, error) { return s.bp(ctx) }

type BPHost struct{ s *Scheduler } // lends the stage handlers via one pseudo step per requirement

func (h BPHost) Serves(id string) bool    { return h.s.pj(id) != nil }
func (h BPHost) Model(role string) string { return h.s.d.Models[role] }
func (h BPHost) Dir(runID string) string  { return h.s.runDir(runID) }
func (h BPHost) Release(ctx context.Context, id string) error {
	return h.s.settle(ctx, h.s.takeLease(id+"/S1"))
}
func (h BPHost) step(req reqRow, state string) stepRow {
	st := stepRow{ID: req.ID + "/S1", ReqID: req.ID, Type: "code", State: "running", Stage: "code", Goal: req.Spec.Goal}
	if stage, ok := map[string]string{"checking": "check", "reviewing": "review", "ci_wait": "check", "merging": "merge"}[state]; ok {
		st.Stage = stage
	}
	if state == "checking" || state == "reviewing" { // D-238: the whole requirement's acceptance is this pseudo step's
		for _, a := range req.Spec.Outcome {
			st.Acceptance = append(st.Acceptance, a.ID)
		}
	}
	if state == "ci_wait" {
		st.Type, st.State = "integrate", "waiting"
	}
	return st
}
func (h BPHost) Acquire(ctx context.Context, id string) (bool, error) {
	req, err := h.s.loadReq(ctx, id)
	if err != nil {
		return false, err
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
	out := h.s.execute(ctx, h.step(req, state), req, runRow{ID: runID, Model: h.s.d.Models[map[string]string{"coding": "coder", "reviewing": "reviewer"}[state]]})
	return out.Event, out.Err
}

// bpActive adds to active the pseudo steps of the blueprint requirements in a state
// the executor drives with a background L0 run or a CI poll (D-239). They have no
// step row, so the prune of runs the legacy reconciler does not drive would cancel
// them every Tick.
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
