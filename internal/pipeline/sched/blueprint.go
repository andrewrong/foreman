package sched

import (
	"context"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Ticker is the blueprint executor (bpexec, built by the app, D-229).
type Ticker func(ctx context.Context) (bool, error)

// SetBlueprint installs the executor (the default does nothing).
func (s *Scheduler) SetBlueprint(t Ticker) { s.bp = t }

// BlueprintHost is the host the executor runs its stages on.
func (s *Scheduler) BlueprintHost() BPHost { return BPHost{s} }

func (s *Scheduler) blueprint(ctx context.Context) (bool, error) { return s.bp(ctx) }

// BPHost lends the stage handlers to a blueprint requirement via one pseudo step.
type BPHost struct{ s *Scheduler }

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
	out := h.s.execute(ctx, h.step(req, state), req, runRow{ID: runID, Model: h.s.d.Models[map[string]string{"coding": "coder", "reviewing": "reviewer"}[state]]})
	return out.Event, out.Err
}
