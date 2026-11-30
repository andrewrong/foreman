package sched

import (
	"context"
	"database/sql"
	"fmt"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// overBudget is the guard budget (H4): cumulative usage above twice the
// requirement budget (budget 0 means unlimited), or cumulative model cost far
// above what the project's merged requirements cost (D-120 4). ask carries the
// cost reason for the second case.
func (s *Scheduler) overBudget(ctx context.Context, r reqRow) (over bool, ask *state.AskContent, err error) {
	if r.BudgetTokens > 0 {
		var used int64
		err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT `+usageTokensSQL+` FROM runs WHERE req_id = ?`, r.ID).Scan(&used)
		})
		if err != nil {
			return false, nil, err
		}
		if used > int64(r.BudgetTokens)*int64(1+r.BudgetExtensions)*2 {
			return true, nil, nil
		}
	}
	return s.overCost(ctx, r)
}

// budgetFailures is how many recent failures the H4 ask lists (D-138 3).
const budgetFailures = 3

// withFailures appends the requirement's most recent failures (signature and
// reason, newest first) to the H4 ask, so that the owner can tell a requirement
// that is big from one that spins on the same failure (D-138 3).
func (s *Scheduler) withFailures(ctx context.Context, r reqRow, ask *state.AskContent) (*state.AskContent, error) {
	var fails []state.FailureLine
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
		fails, err = state.RequirementFailures(ctx, tx, r.ID)
		return err
	})
	if err != nil {
		return ask, err
	}
	if ask == nil {
		ask = &state.AskContent{HItem: "H4",
			What:    fmt.Sprintf("H4：需求 %s 累计用量超过预算上限的 2 倍", r.ID),
			Changes: "选择继续：该需求的预算放宽一份并继续派发；选择终止：放弃该需求",
			Checked: "用量取自各次运行记录的 token 之和"}
	}
	if len(fails) == 0 {
		ask.What += "\n最近没有检查失败记录，花费来自需求本身的工作量"
		return ask, nil
	}
	ask.What += "\n最近失败（新的在前）："
	for i := len(fails) - 1; i >= 0 && len(fails)-i <= budgetFailures; i-- {
		ask.What += fmt.Sprintf("\n- %s（步骤 %s）", fails[i].Signature, fails[i].StepID)
	}
	return ask, nil
}

func (s *Scheduler) stepsIn(ctx context.Context, state string) ([]stepRow, error) {
	return rw.StepsIn(ctx, s.d.DB, state, s.serves)
}

func (s *Scheduler) loadReq(ctx context.Context, id string) (reqRow, error) {
	return rw.LoadReq(ctx, s.d.DB, id)
}

func (s *Scheduler) loadStep(ctx context.Context, id string) (stepRow, error) {
	return rw.LoadStep(ctx, s.d.DB, id)
}

func (s *Scheduler) stepsOf(ctx context.Context, reqID string) ([]stepRow, error) {
	return rw.StepsOf(ctx, s.d.DB, reqID)
}

func (s *Scheduler) currentRun(ctx context.Context, stepID string) (runRow, bool, error) {
	return rw.CurrentRun(ctx, s.d.DB, stepID)
}

func (s *Scheduler) lastCheckFailure(ctx context.Context, stepID string) (tests []string, tail string, ok bool, err error) {
	return rw.LastCheckFailure(ctx, s.d.DB, stepID)
}

func (s *Scheduler) priorAttempts(ctx context.Context, stepID string) ([]Attempt, error) {
	return rw.PriorAttempts(ctx, s.d.DB, stepID)
}

func (s *Scheduler) openReviewFindings(ctx context.Context, stepID string) ([]FindingLine, error) {
	return rw.OpenReviewFindings(ctx, s.d.DB, stepID)
}
