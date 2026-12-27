package bpexec

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// drained tells whether the deploy/restart drain stopped this run: app marks
// the row before it kills the session (D-658).
func (e *Exec) drained(ctx context.Context, runID string) (bool, error) {
	var n int
	err := e.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE id = ? AND note = ?`, runID, rows.DrainNote).Scan(&n)
	})
	return n > 0, err
}
