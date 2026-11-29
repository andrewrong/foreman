package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// RolePlanner is the role of the Runs of the planner stage.
const RolePlanner = "planner"

// plan runs the reconciler action of every pending or running planner Run
// (state-machine.yaml reconciler, hold=replan): lease, session, then planner_ok
// with the plan or planner_failed through table B (H03 to H05). A planner Run
// belongs to a requirement, not to a step; its lease is kept under the run id.
func (s *Scheduler) plan(ctx context.Context) (bool, error) {
	if !s.anyPlan() {
		return false, nil
	}
	var runs []runRow
	var reqIDs []string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, r.role, r.status, COALESCE(r.model, ''), r.req_id FROM runs r
			JOIN requirements q ON q.id = r.req_id
			WHERE r.role = 'planner' AND r.status IN ('pending', 'running') AND q.status = 'submitted' AND q.hold = 'replan'
			ORDER BY q.priority, r.req_id, r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r runRow
			var req string
			if err := rows.Scan(&r.ID, &r.Role, &r.Status, &r.Model, &req); err != nil {
				return err
			}
			if p := s.pj(req); p != nil && p.Plan != nil {
				runs, reqIDs = append(runs, r), append(reqIDs, req)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	progressed := false
	for i, run := range runs {
		did, err := s.reconcilePlanner(ctx, run, reqIDs[i])
		progressed = progressed || did
		if err != nil {
			return progressed, fmt.Errorf("sched: planner run %s of %s: %w", run.ID, reqIDs[i], err)
		}
	}
	return progressed, nil
}

func (s *Scheduler) reconcilePlanner(ctx context.Context, run runRow, reqID string) (bool, error) {
	req, err := s.loadReq(ctx, reqID)
	if err != nil {
		return false, err
	}
	p, err := s.pjOf(reqID)
	if err != nil {
		return false, err
	}
	if err := s.markRunning(ctx, run.ID); err != nil {
		return false, err
	}
	s.logRunStart(run, reqID, "")
	lease := s.peekLease(run.ID)
	if lease == nil {
		dec, err := s.d.Gate.Acquire(ctx, gate.Demand{
			Items:    []gate.Item{{Resource: "local/slots/session", Amount: 1}},
			Priority: priorityOf(req.Priority),
			Caller:   gate.Caller{Project: p.Name, RequirementID: req.ID, Stage: "plan", Role: RolePlanner},
		})
		if err != nil || !dec.Allowed() {
			return true, err // the Gate asks to wait: try again next Tick
		}
		lease = dec.Lease
		s.hold(run.ID, lease)
		if err := s.saveReserved(ctx, run.ID, lease); err != nil {
			return true, err
		}
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return true, err
	}
	in, err := s.planInput(ctx, run, req)
	if err != nil {
		return true, err
	}
	job := SessionJob{RunID: run.ID, Role: RolePlanner, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Plan: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Plan, job)
	if err != nil || !done {
		return true, err
	}
	if err := s.applyPlan(ctx, req.ID, ev); err != nil {
		return true, err
	}
	if err := s.endRun(ctx, run.ID, ev); err != nil {
		return true, err
	}
	if err := s.settle(ctx, s.takeLease(run.ID)); err != nil {
		return true, err
	}
	return true, s.removeRunFiles(run.ID, outcomeOf(ev.Name))
}

// applyPlan sends the planner's result to table B. A plan that
// apply_plan_diff refuses (it re-checks PV-1, PV-3 and PV-9 against the
// database) rolls back whole and counts as a failed plan, like one the
// validator refused.
func (s *Scheduler) applyPlan(ctx context.Context, reqID string, ev model.Event) error {
	if ev.Name == model.EventPlannerOK {
		_, err := s.d.Engine.TransitionReq(ctx, s.d.DB, reqID, state.Event{Name: model.EventPlannerOK, Plan: ev.Plan})
		if err == nil {
			s.logf("planner of %s: plan applied", reqID)
			return nil
		}
		ev.Detail = "the plan was refused when applied: " + err.Error()
	}
	s.logf("planner of %s failed: %s", reqID, firstLine(ev.Detail))
	_, err := s.d.Engine.TransitionReq(ctx, s.d.DB, reqID, state.Event{Name: model.EventPlannerFailed, Detail: ev.Detail})
	return err
}

// planInput gathers protocol-plan.yaml input_to_planner for a Run.
func (s *Scheduler) planInput(ctx context.Context, run runRow, req reqRow) (model.PlanInput, error) {
	in := model.PlanInput{RunID: run.ID, Constitution: s.d.Constitution, Spec: req.Spec}
	var input string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT spec_version, input FROM runs WHERE id = ?`, run.ID).Scan(&in.SpecVersion, &input); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, type, goal, state, acceptance, depends_on, touches, commit_sha IS NOT NULL
			FROM steps WHERE req_id = ? ORDER BY seq`, req.ID)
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
	for _, r := range req.Spec.Current {
		if !slices.Contains(in.Modules, r.Module) {
			in.Modules = append(in.Modules, r.Module)
		}
	}
	slices.Sort(in.Modules)
	return in, nil
}

// saveReserved persists the items of a Run's lease in runs.reserved, from which
// a restarted foremand rebuilds the ledger (RT-5).
func (s *Scheduler) saveReserved(ctx context.Context, runID string, l *gate.Lease) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET reserved = ? WHERE id = ?`, recover.ReservedJSON(l.Items()), runID)
		return err
	})
}

// derive evaluates the derived triggers DT-1 and DT-2 of every submitted
// requirement that has no hold (state.Engine.Derive): the integrate step is
// created from the coverage of the done steps, for every size alike.
func (s *Scheduler) derive(ctx context.Context) (bool, error) {
	var ids []string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE status = 'submitted' AND hold = 'none' ORDER BY priority, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			if s.serves(id) {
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
		d, err := s.d.Engine.Derive(ctx, s.d.DB, id)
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
