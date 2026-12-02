package state

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// QueueOwnerNotice queues one Chinese notice that belongs to no requirement
// (D-209; a rejected inbox draft has no requirements row, so req_id is NULL). It
// is written once per (kind, subject): a second call, in the same tick or after
// a restart, changes nothing. The notify pump sends it through the usual outbox
// and pacing. It reports whether it queued a new row.
func (e *Engine) QueueOwnerNotice(ctx context.Context, db *sqlite.DB, kind, subject, message string) (bool, error) {
	queued := false
	err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
			SELECT ?, NULL, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)`,
			kind, subject, message, fmtTime(e.clk.Now()), kind, subject)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		queued = n > 0
		return err
	})
	return queued, err
}
