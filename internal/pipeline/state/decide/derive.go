package decide

import (
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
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

// DeriveStep is the part of a step the derivation reads.
type DeriveStep struct {
	ID, Type, State     string
	Touches, Acceptance []string
}

// Derivation decides which derived trigger holds for a requirement with the
// given status, hold and drop reason, spec and steps. For DT-1 the returned
// step only carries the trigger text in Goal; for DT-2 it is the integrate step.
func Derivation(reqID, status, hold, dropped string, sp model.Spec, steps []DeriveStep) (Derived, *model.Step) {
	covered := map[string]bool{}
	var doneIDs, touches []string
	work, openIntegrate := 0, false
	for _, s := range steps {
		switch {
		case s.Type == "integrate":
			if s.State == "done" {
				return DerivedNone, nil
			}
			openIntegrate = openIntegrate || s.State != "dropped"
		case s.State != "done" && s.State != "dropped":
			return DerivedNone, nil // a work step is still open
		default:
			work++
		}
		if s.Type != "integrate" && s.State == "done" {
			doneIDs = append(doneIDs, s.ID)
			touches = append(touches, s.Touches...)
			for _, a := range s.Acceptance {
				covered[a] = true
			}
		}
	}
	// A dropped requirement (drop_all_steps) has nothing left to derive; one
	// without any work step is the planner's business.
	if status != string(model.StatusSubmitted) || hold != HoldNone || dropped != "" || work == 0 {
		return DerivedNone, nil
	}
	var missing, all []string
	for _, o := range sp.Outcome {
		all = append(all, o.ID)
		if !covered[o.ID] {
			missing = append(missing, o.ID)
		}
	}
	if len(missing) > 0 {
		return DerivedReplan, &model.Step{Goal: fmt.Sprintf("outcome %s is not covered by any done step", strings.Join(missing, ", "))}
	}
	if openIntegrate {
		return DerivedNone, nil
	}
	slices.Sort(touches)
	return DerivedIntegrate, &model.Step{ReqID: reqID, Type: model.StepIntegrate, Goal: "integrate " + reqID,
		Acceptance: all, Touches: slices.Compact(touches), DependsOn: doneIDs}
}
