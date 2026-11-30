package sched

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// UsageRecorder takes the model usage of one ended Run for the hourly
// resource history; *history.History satisfies it.
type UsageRecorder interface {
	RecordModel(ctx context.Context, at time.Time, project, stage string, tokens int64, costUSD float64) error
}

// The cost guard of D-120 4: a requirement whose cumulative model cost passes
// costFactor times the median cost of the project's last costSamples merged
// requirements (at least costFloorUSD) goes on H4 hold; with fewer than
// costMinSamples merged requirements the limit is the fixed costFallbackUSD.
const (
	costFactor      = 5
	costSamples     = 20
	costMinSamples  = 5
	costFloorUSD    = 1.0
	costFallbackUSD = 3.0
	runCostSQL      = `COALESCE(SUM(COALESCE(json_extract(usage, '$.cost_usd'), 0)), 0)`
)

// recordUsage writes the usage of an ended Run to the resource history. A
// failure is logged: history must not stop a Run from ending.
func (s *Scheduler) recordUsage(ctx context.Context, runID string, u model.Usage) {
	if s.d.Usage == nil || !u.Known {
		return
	}
	var reqID, role string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT req_id, role FROM runs WHERE id = ?`, runID).Scan(&reqID, &role)
	})
	if err == nil {
		err = s.d.Usage.RecordModel(ctx, s.d.Clock.Now(), s.nameOf(reqID), role, u.Input+u.Output, u.CostUSD)
	}
	if err != nil {
		s.logf("resource history: model usage of %s: %v", runID, err)
	}
}

// overCost implements the cost guard. Resume (budget_extensions + 1) widens
// the limit by one more share, like the token budget.
func (s *Scheduler) overCost(ctx context.Context, r reqRow) (bool, *state.AskContent, error) {
	var spent float64
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT `+runCostSQL+` FROM runs WHERE req_id = ?`, r.ID).Scan(&spent)
	})
	if err != nil || spent <= costFloorUSD {
		return false, nil, err // the limit is never below the floor: skip the median
	}
	costs, err := s.mergedCosts(ctx, r.ID)
	if err != nil {
		return false, nil, err
	}
	limit, median := costFallbackUSD, 0.0
	if len(costs) >= costMinSamples {
		median = medianOf(costs)
		limit = max(costFactor*median, costFloorUSD)
	}
	limit *= float64(1 + r.BudgetExtensions)
	if spent <= limit {
		return false, nil, nil
	}
	what := fmt.Sprintf("H4：需求 %s 累计模型费用 $%.2f，超过上限 $%.2f（该项目最近 %d 个已合并需求费用中位数 $%.2f 的 %d 倍）",
		r.ID, spent, limit, len(costs), median, costFactor)
	if len(costs) < costMinSamples {
		what = fmt.Sprintf("H4：需求 %s 累计模型费用 $%.2f，超过固定上限 $%.2f（该项目已合并需求只有 %d 个，不足 %d 个，没有中位数可比；最近中位数 $%.2f）",
			r.ID, spent, limit, len(costs), costMinSamples, median)
	}
	return true, &state.AskContent{HItem: "H4", What: what,
		Changes: "选择继续：该需求的费用上限放宽一份并继续派发；选择终止：放弃该需求",
		Checked: "费用取自各次运行记录的 cost_usd 之和"}, nil
}

// mergedCosts returns the cumulative cost of the project's last costSamples
// merged requirements (all pull requests merged), newest first, skipping the
// requirement being judged.
func (s *Scheduler) mergedCosts(ctx context.Context, reqID string) ([]float64, error) {
	project := model.ProjectOf(reqID)
	var out []float64
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, (SELECT `+runCostSQL+` FROM runs WHERE req_id = r.id)
			FROM requirements r
			WHERE r.id <> ? AND EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id)
			AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged')
			ORDER BY (SELECT MAX(u.ended_at) FROM runs u WHERE u.req_id = r.id) DESC, r.id DESC`, reqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() && len(out) < costSamples {
			var id string
			var cost float64
			if err := rows.Scan(&id, &cost); err != nil {
				return err
			}
			if model.ProjectOf(id) == project {
				out = append(out, cost)
			}
		}
		return rows.Err()
	})
	return out, err
}

func medianOf(v []float64) float64 {
	v = append([]float64(nil), v...)
	sort.Float64s(v)
	if m := len(v) / 2; len(v)%2 == 1 {
		return v[m]
	}
	return (v[len(v)/2-1] + v[len(v)/2]) / 2
}
