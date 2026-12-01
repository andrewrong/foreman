package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// SetPriority changes the stored priority of an unfinished requirement
// (D-187, `foreman req priority`). Running sessions are not touched; the new
// value only changes what the scheduler orders by from the next Tick. A
// requirement that is dropped or whose pull requests are all merged is finished
// and refused. It returns the previous priority.
func (e *Engine) SetPriority(ctx context.Context, db *sqlite.DB, reqID, priority string) (string, error) {
	switch priority {
	case "P0", "P1", "P2", "P3":
	default:
		return "", fmt.Errorf("priority %q is not one of P0, P1, P2, P3", priority)
	}
	var prev string
	err := db.Write(ctx, func(tx *sql.Tx) error {
		var dropped, hasPR, allMerged bool
		err := tx.QueryRowContext(ctx, `SELECT priority, COALESCE(dropped_reason, '') <> '',
			EXISTS (SELECT 1 FROM pull_requests WHERE req_id = ?1),
			NOT EXISTS (SELECT 1 FROM pull_requests WHERE req_id = ?1 AND state <> 'merged') FROM requirements WHERE id = ?1`,
			reqID).Scan(&prev, &dropped, &hasPR, &allMerged)
		if err == sql.ErrNoRows {
			return fmt.Errorf("requirement %s does not exist", reqID)
		}
		if err != nil {
			return err
		}
		if dropped || (hasPR && allMerged) {
			return fmt.Errorf("requirement %s is finished (dropped or merged)", reqID)
		}
		_, err = tx.ExecContext(ctx, `UPDATE requirements SET priority = ? WHERE id = ?`, priority, reqID)
		return err
	})
	return prev, err
}
