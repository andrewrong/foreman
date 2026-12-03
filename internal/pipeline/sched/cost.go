package sched

import (
	"context"
	"database/sql"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// UsageRecorder takes the model usage of one ended Run for the hourly
// resource history; *history.History satisfies it.
type UsageRecorder interface {
	RecordModel(ctx context.Context, at time.Time, project, stage string, tokens int64, costUSD float64) error
}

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
