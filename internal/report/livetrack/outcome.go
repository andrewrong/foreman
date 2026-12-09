package livetrack

import (
	"context"
	"database/sql"
)

// KindLive is the notify_queue kind of the owner's "requirement is live" line
// (D-360). The ask pump pushes it as written, not wrapped in the kind.
const KindLive = "outcome_live"

// queueLive queues, in the transaction that marks id live, the one line that
// tells the owner. A requirement the not-live alarm already covered is told by
// the recovery notice instead (D-331 4), so it gets no second message; the
// (kind, subject) check makes a second report of the same deploy change nothing.
// commit is empty for a requirement that was complete at merge.
func queueLive(ctx context.Context, tx *sql.Tx, id, commit, now string) error {
	msg := id + " 已上线：合并即完成，无需部署"
	if commit != "" {
		msg = id + " 已上线，线上版本 " + short(commit)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, ?, ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)
		  AND NOT EXISTS (SELECT 1 FROM req_live WHERE req_id = ? AND alarmed_at IS NOT NULL)`,
		KindLive, id, id, msg, now, KindLive, id, id)
	return err
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
