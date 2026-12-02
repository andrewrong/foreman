package lifecycle

// The planner stage (hold=replan): which planner Runs are open, what a planner
// is told (protocol-plan.yaml input_to_planner), how its result reaches table
// B, and the derived triggers DT-1 and DT-2. Rows change only through the
// state package (C-01).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Planning is what the planner functions work with; the scheduler fills it in.
type Planning struct {
	DB           *sqlite.DB
	Engine       *state.Engine
	Constitution string
	// Logf, if set, receives one line per applied or failed plan and per
	// derived trigger.
	Logf func(format string, args ...any)
}

func (s Planning) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// PlannerRun is a pending or running planner Run with its requirement.
type PlannerRun struct {
	ID, Model, ReqID string
}

// OpenRuns lists the pending or running planner Runs of requirements that are
// submitted and on hold=replan, for the requirements wanted accepts.
func (s Planning) OpenRuns(ctx context.Context, wanted func(reqID string) bool) ([]PlannerRun, error) {
	var runs []PlannerRun
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(r.model, ''), r.req_id FROM runs r
			JOIN requirements q ON q.id = r.req_id
			WHERE r.role = 'planner' AND r.status IN ('pending', 'running') AND q.status = 'submitted' AND q.hold = 'replan'
			ORDER BY q.priority, r.req_id, r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r PlannerRun
			if err := rows.Scan(&r.ID, &r.Model, &r.ReqID); err != nil {
				return err
			}
			if wanted(r.ReqID) {
				runs = append(runs, r)
			}
		}
		return rows.Err()
	})
	return runs, err
}

// Apply sends the planner's result to table B. A plan that apply_plan_diff
// refuses (it re-checks PV-1, PV-3 and PV-9 against the database) rolls back
// whole and counts as a failed plan, like one the validator refused.
func (s Planning) Apply(ctx context.Context, reqID string, ev model.Event) error {
	if ev.Name == model.EventPlannerOK {
		_, err := s.Engine.TransitionReq(ctx, s.DB, reqID, state.Event{Name: model.EventPlannerOK, Plan: ev.Plan})
		if err == nil {
			s.logf("planner of %s: plan applied", reqID)
			return nil
		}
		ev.Detail = "the plan was refused when applied: " + err.Error()
	}
	first, _, _ := strings.Cut(strings.TrimSpace(ev.Detail), "\n")
	s.logf("planner of %s failed: %s", reqID, first)
	_, err := s.Engine.TransitionReq(ctx, s.DB, reqID, state.Event{Name: model.EventPlannerFailed, Detail: ev.Detail})
	return err
}

// Input gathers protocol-plan.yaml input_to_planner for Run runID of the
// requirement reqID with spec.
func (s Planning) Input(ctx context.Context, runID, reqID string, spec model.Spec) (model.PlanInput, error) {
	in := model.PlanInput{RunID: runID, Constitution: s.Constitution, Spec: spec}
	var input string
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT spec_version, input FROM runs WHERE id = ?`, runID).Scan(&in.SpecVersion, &input); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, type, goal, state, acceptance, depends_on, touches, commit_sha IS NOT NULL
			FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st model.PlanStepInfo
			var acc, deps, touches string
			if err := rows.Scan(&st.ID, &st.Type, &st.Goal, &st.State, &acc, &deps, &touches, &st.Merged); err != nil {
				return err
			}
			st.Merged = st.Merged && st.State == "done"
			for _, p := range []struct {
				text string
				dst  *[]string
			}{{acc, &st.Acceptance}, {deps, &st.DependsOn}, {touches, &st.Touches}} {
				if err := json.Unmarshal([]byte(p.text), p.dst); err != nil {
					return err
				}
			}
			in.Steps = append(in.Steps, st)
		}
		return rows.Err()
	})
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal([]byte(input), &in.Triggers); err != nil {
		return in, err
	}
	for _, r := range spec.Current {
		if !slices.Contains(in.Modules, r.Module) {
			in.Modules = append(in.Modules, r.Module)
		}
	}
	slices.Sort(in.Modules)
	return in, nil
}

// Derive evaluates the derived triggers DT-1 and DT-2 of every submitted
// requirement that has no hold (state.Engine.Derive), for the requirements
// served accepts: the integrate step is created from the coverage of the done
// steps, for every size alike.
func (s Planning) Derive(ctx context.Context, served func(reqID string) bool) (bool, error) {
	var ids []string
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE status = 'submitted' AND hold = 'none' AND flow = 'legacy' ORDER BY priority, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			if served(id) {
				ids = append(ids, id)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	progressed := false
	for _, id := range ids {
		d, err := s.Engine.Derive(ctx, s.DB, id)
		if err != nil {
			return progressed, fmt.Errorf("sched: derive for %s: %w", id, err)
		}
		if d != state.DerivedNone {
			s.logf("%s fired for %s", d, id)
			progressed = true
		}
	}
	return progressed, nil
}
