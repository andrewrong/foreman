package state

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Derived says which derived trigger of state-machine.yaml derived_triggers
// Derive fired; the type and the pure derivation live in package decide.
type Derived = decide.Derived

// The derived triggers Derive evaluates.
const (
	DerivedNone      = decide.DerivedNone
	DerivedReplan    = decide.DerivedReplan
	DerivedIntegrate = decide.DerivedIntegrate
)

// Derive evaluates DT-1 and DT-2 for one requirement (the reconciler checks
// them every round) and fires the one that holds, in one transaction. Both
// need every work step terminal, the requirement submitted with hold=none and
// at least one done work step (a requirement without steps is the planner's
// business, a dropped one has nothing left to derive). When the done steps do
// not cover every outcome DT-1 sends replan_trigger (table B); when they do
// and no integrate step is open or done, DT-2 creates the integrate step: it
// depends on every done work step, carries every outcome as acceptance and
// the union of their touches. "Unmerged changes" is read as "a done work
// step exists and no integrate step is done": v1 has one PR per requirement.
func (e *Engine) Derive(ctx context.Context, db *sqlite.DB, reqID string) (Derived, error) {
	var d Derived
	// Most rounds derive nothing: look with a read before taking the writer.
	if err := db.Read(ctx, func(tx *sql.Tx) (err error) { d, _, err = derivation(ctx, tx, reqID); return }); err != nil || d == DerivedNone {
		return DerivedNone, err
	}
	err := db.Write(ctx, func(tx *sql.Tx) error {
		var step *model.Step
		var err error
		if d, step, err = derivation(ctx, tx, reqID); err != nil || d == DerivedNone {
			d = DerivedNone
			return err
		}
		if d == DerivedIntegrate {
			return insertStepTx(ctx, tx, e.clk, *step)
		}
		_, err = e.newTxc(ctx, tx, Event{Name: "replan_trigger", Detail: step.Goal}).transitionReq(reqID)
		return err
	})
	return d, err
}

// derivation decides which trigger holds. For DT-1 the returned step only
// carries the trigger text in Goal; for DT-2 it is the integrate step.
func derivation(ctx context.Context, q execer, reqID string) (Derived, *model.Step, error) {
	var status, spec, hold string
	var dropped sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT status, hold, spec, dropped_reason FROM requirements WHERE id = ?`, reqID).
		Scan(&status, &hold, &spec, &dropped); err != nil {
		return DerivedNone, nil, err
	}
	steps, err := loadSteps(ctx, q, reqID)
	if err != nil {
		return DerivedNone, nil, err
	}
	var sp model.Spec
	if err := json.Unmarshal([]byte(spec), &sp); err != nil {
		return DerivedNone, nil, err
	}
	views := make([]decide.DeriveStep, len(steps))
	for i, s := range steps {
		views[i] = decide.DeriveStep{ID: s.id, Type: s.typ, State: s.state, Touches: s.touches, Acceptance: s.acceptance}
	}
	d, step := decide.Derivation(reqID, status, hold, dropped.String, sp, views)
	return d, step, nil
}
