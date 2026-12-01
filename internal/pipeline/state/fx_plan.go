package state

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// PlanDiff, SpecPatch and PlanStep are the validated plan.json of a planner
// Run (protocol-plan.yaml); Event.Plan carries it to apply_plan_diff, which
// re-checks the rules that need the current database (PV-1, PV-3, PV-9) and
// the base version.
type (
	PlanDiff  = model.PlanDiff
	SpecPatch = model.SpecPatch
	PlanStep  = model.PlanStep
)

// snapshotBasis returns the steps PV-1 is judged against: the planner Run's
// snapshot (PV-9) or, without one, the current steps.
func (c *txc) snapshotBasis(runID string, steps []*stepRec) (map[string]bool, error) {
	basis := map[string]bool{}
	if runID != "" {
		var text sql.NullString
		err := c.tx.QueryRowContext(c.ctx, `SELECT p.steps FROM runs r JOIN plan_snapshots p ON p.id = r.snapshot_id
			WHERE r.id = ? AND r.req_id = ?`, runID, c.req.id).Scan(&text)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if text.Valid {
			var snap []struct{ ID, State string }
			if err := json.Unmarshal([]byte(text.String), &snap); err != nil {
				return nil, err
			}
			for _, s := range snap {
				if s.State != "done" && s.State != "dropped" {
					basis[s.ID] = true
				}
			}
			return basis, nil
		}
	}
	for _, s := range steps {
		if s.state != "done" && s.state != "dropped" {
			basis[s.id] = true
		}
	}
	return basis, nil
}

func fxApplyPlanDiff(c *txc, _ string) error {
	p := c.ev.Plan
	if p == nil {
		return fmt.Errorf("apply_plan_diff: event %s carries no plan", c.ev.Name)
	}
	if p.BaseSpecVersion != c.req.specVersion {
		return fmt.Errorf("apply_plan_diff: base_spec_version %d, requirement is at %d", p.BaseSpecVersion, c.req.specVersion)
	}
	steps, err := loadSteps(c.ctx, c.tx, c.req.id)
	if err != nil {
		return err
	}
	byID := map[string]*stepRec{}
	maxSeq := 0
	for _, s := range steps {
		byID[s.id] = s
		maxSeq = max(maxSeq, s.seq)
	}
	basis, err := c.snapshotBasis(p.RunID, steps)
	if err != nil {
		return err
	}

	views := make([]decide.PlanView, len(steps))
	viewOf := map[string]*decide.PlanView{}
	for i, s := range steps {
		views[i] = decide.PlanView{ID: s.id, Type: s.typ, State: s.state}
		viewOf[s.id] = &views[i]
	}
	ops, err := decide.ClassifyPlan(p, viewOf, basis, views)
	if err != nil {
		return err
	}
	temp, newDeps, err := decide.ResolvePlanDeps(ops, viewOf, views, maxSeq, c.req.id, c.dependsOf)
	if err != nil {
		return err
	}

	for id, reason := range ops.Drops {
		if err := c.killRuns(`step_id = ?`, id); err != nil {
			return err
		}
		if err := c.dropSteps(`id = ?`, firstNonEmpty(reason, "dropped by plan"), id); err != nil {
			return err
		}
	}
	for _, ps := range ops.Updates {
		if err := c.updateStep(byID[ps.ID], ps, newDeps[ps.ID]); err != nil {
			return err
		}
	}
	for _, ps := range ops.Adds {
		if err := c.addStep(temp[ps.TempID], decide.PlanMaxSeq(temp[ps.TempID]), ps, newDeps[temp[ps.TempID]]); err != nil {
			return err
		}
	}
	return c.applySpecPatch(p.SpecPatch)
}

func (c *txc) dependsOf(id string) []string {
	var text string
	if err := c.tx.QueryRowContext(c.ctx, `SELECT depends_on FROM steps WHERE id = ?`, id).Scan(&text); err != nil {
		return nil
	}
	var d []string
	_ = json.Unmarshal([]byte(text), &d)
	return d
}

// updateStep applies an update op: fields change, counters stay, progress
// restarts at the first stage (waiting(hold) via resume_stage).
func (c *txc) updateStep(s *stepRec, ps PlanStep, deps []string) error {
	if err := decide.CheckPlanFields(ps); err != nil {
		return err
	}
	if _, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET goal = ?, acceptance = ?, depends_on = ?, touches = ? WHERE id = ?`,
		ps.Goal, jsonText(ps.Acceptance), jsonText(deps), jsonText(ps.Touches), s.id); err != nil {
		return err
	}
	first := firstStageOf(s.typ)
	switch {
	case s.state == "waiting" && s.reason == "hold":
		_, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET resume_stage = ? WHERE id = ?`, first, s.id)
		return err
	case s.state == "queued":
		_, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET stage = ? WHERE id = ?`, first, s.id)
		return err
	}
	return nil
}

func (c *txc) addStep(id string, seq int, ps PlanStep, deps []string) error {
	if err := decide.CheckPlanFields(ps); err != nil {
		return err
	}
	if !slices.Contains([]string{"build", "find_cause", "fix"}, ps.Type) {
		return fmt.Errorf("add step %s: type %q", ps.TempID, ps.Type)
	}
	role := "coder"
	if ps.Type == "find_cause" && c.req.source == "prod" {
		role = "diagnoser"
	}
	_, err := c.tx.ExecContext(c.ctx, `INSERT INTO steps (id, req_id, seq, type, code_role, goal, acceptance,
		depends_on, touches, state, stage, deadline, counters, queued_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, '{}', ?)`,
		id, c.req.id, seq, ps.Type, role, ps.Goal, jsonText(ps.Acceptance), jsonText(deps), jsonText(ps.Touches),
		firstStageOf(ps.Type), fmtTime(c.now.Add(c.e.cfg.Deadlines.Queued)), fmtTime(c.now))
	return err
}

// applySpecPatch bumps spec_version, keeping the replaced version.
func (c *txc) applySpecPatch(p *SpecPatch) error {
	if p == nil {
		return nil
	}
	var sp model.Spec
	if err := json.Unmarshal([]byte(c.req.spec), &sp); err != nil {
		return err
	}
	if _, err := c.tx.ExecContext(c.ctx, `INSERT INTO req_spec_versions (req_id, version, spec, saved_at) VALUES (?, ?, ?, ?)`,
		c.req.id, c.req.specVersion, c.req.spec, fmtTime(c.now)); err != nil {
		return err
	}
	decide.ApplySpecPatch(&sp, p)
	c.req.spec, c.req.specVersion, c.req.dirty = jsonText(sp), c.req.specVersion+1, true
	return nil
}
