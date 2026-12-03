package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// keepTestPlan stores the test plan of the author's result.json on the
// requirement (D-247): the run directory is removed once the run ends, and the
// coder, one or more stages later, must still be told which tests exist. A run
// without a plan (a refused result) leaves the stored one alone; the plan that
// passed the gate is the last one stored, because the stage ends there.
func (s *Scheduler) keepTestPlan(ctx context.Context, reqID, runDir string) error {
	b, err := os.ReadFile(filepath.Join(runDir, "result.json"))
	if err != nil {
		return nil
	}
	var r struct {
		TestPlan []rows.PlanItem `json:"test_plan"`
	}
	if json.Unmarshal(b, &r) != nil || len(r.TestPlan) == 0 {
		return nil
	}
	plan, err := json.Marshal(r.TestPlan)
	if err != nil {
		return err
	}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET test_plan = ? WHERE id = ?`, string(plan), reqID)
		return err
	})
}

// testPlanOf is the stored test plan of the requirement, nil when none was kept.
func (s *Scheduler) testPlanOf(ctx context.Context, reqID string) (plan []rows.PlanItem, err error) {
	var raw string
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(test_plan, '') FROM requirements WHERE id = ?`, reqID).Scan(&raw)
	})
	if err != nil || raw == "" {
		return nil, err
	}
	return plan, json.Unmarshal([]byte(raw), &plan)
}
