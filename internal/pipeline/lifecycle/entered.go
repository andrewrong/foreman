package lifecycle

import (
	"context"
	"database/sql"
	"time"
)

// enteredAt reads bp.entered_at of a requirement ("" = never recorded).
func enteredAt(ctx context.Context, tx *sql.Tx, reqID string) (string, error) {
	var s string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.entered_at'), '') FROM requirements WHERE id = ? AND flow = 'blueprint'`, reqID).Scan(&s)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return s, err
}

// setEntered records when the machine entered its new state (bp.entered_at,
// D-362 2). fx.Apply rewrites bp, so the value read before it (prev) is put
// back when the event kept the state (a CI extension, a repeated poll): the
// time since entered_at is how long the requirement made no progress. It is
// persisted, so a restart does not lose it.
func setEntered(ctx context.Context, tx *sql.Tx, reqID, from, to, prev string, now time.Time) error {
	at := prev
	if from != to {
		at = now.UTC().Format(timeLayout)
	}
	if at == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.entered_at', ?) WHERE id = ? AND flow = 'blueprint'`, at, reqID)
	return err
}
