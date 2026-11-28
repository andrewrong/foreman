package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Derived says which derived trigger of state-machine.yaml derived_triggers
// Derive fired.
type Derived string

// The derived triggers Derive evaluates.
const (
	DerivedNone      Derived = ""
	DerivedReplan    Derived = "DT-1" // an outcome no done step covers: replan_trigger
	DerivedIntegrate Derived = "DT-2" // create_integrate_steps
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
	covered := map[string]bool{}
	var doneIDs, touches []string
	work, openIntegrate := 0, false
	for _, s := range steps {
		switch {
		case s.typ == "integrate":
			if s.state == "done" {
				return DerivedNone, nil, nil
			}
			openIntegrate = openIntegrate || s.state != "dropped"
		case s.state != "done" && s.state != "dropped":
			return DerivedNone, nil, nil // a work step is still open
		default:
			work++
		}
		if s.typ != "integrate" && s.state == "done" {
			doneIDs = append(doneIDs, s.id)
			touches = append(touches, s.touches...)
			for _, a := range s.acceptance {
				covered[a] = true
			}
		}
	}
	// A dropped requirement (drop_all_steps) has nothing left to derive; one
	// without any work step is the planner's business.
	if status != string(model.StatusSubmitted) || hold != HoldNone || dropped.String != "" || work == 0 {
		return DerivedNone, nil, nil
	}
	var missing, all []string
	for _, o := range sp.Outcome {
		all = append(all, o.ID)
		if !covered[o.ID] {
			missing = append(missing, o.ID)
		}
	}
	if len(missing) > 0 {
		return DerivedReplan, &model.Step{Goal: fmt.Sprintf("outcome %s is not covered by any done step", strings.Join(missing, ", "))}, nil
	}
	if openIntegrate {
		return DerivedNone, nil, nil
	}
	slices.Sort(touches)
	return DerivedIntegrate, &model.Step{ReqID: reqID, Type: model.StepIntegrate, Goal: "integrate " + reqID,
		Acceptance: all, Touches: slices.Compact(touches), DependsOn: doneIDs}, nil
}
