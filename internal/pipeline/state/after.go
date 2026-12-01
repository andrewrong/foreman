package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// SetAfter replaces the prerequisite list of a requirement (D-188). Validation
// is the caller's (lifecycle); this only writes.
func (e *Engine) SetAfter(ctx context.Context, db *sqlite.DB, reqID string, after []model.After) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE requirements SET after = ? WHERE id = ?`, jsonText(orEmpty(after)), reqID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("requirement %s does not exist", reqID)
		}
		return nil
	})
}

// AfterDroppedKind is the notify_queue kind of the marker that the owner was
// asked about a dropped (or missing) prerequisite (D-188); subject is the
// prerequisite's id.
const AfterDroppedKind = "after_dropped"

// RaiseAfterDropped asks the owner what to do with a requirement whose
// prerequisite was dropped (D-188): owner_trigger (H13) with the options resume
// (stop waiting for it) and drop. It does so once per (requirement,
// prerequisite): the marker row is written in the same transaction as the hold,
// and only when the hold really became owner. It reports whether it raised.
func (e *Engine) RaiseAfterDropped(ctx context.Context, db *sqlite.DB, reqID, prereq string, ask *AskContent) (bool, error) {
	raised := false
	err := db.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notify_queue WHERE kind = ? AND req_id = ? AND subject = ?`,
			AfterDroppedKind, reqID, prereq).Scan(&n); err != nil || n > 0 {
			return err
		}
		if _, err := e.newTxc(ctx, tx, Event{Name: "owner_trigger", Ask: ask}).transitionReq(reqID); err != nil {
			return err
		}
		var hold string
		if err := tx.QueryRowContext(ctx, `SELECT hold FROM requirements WHERE id = ?`, reqID).Scan(&hold); err != nil || hold != HoldOwner {
			return err
		}
		raised = true
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at, sent_at)
			VALUES (?, ?, ?, ?, ?, ?)`, AfterDroppedKind, reqID, prereq, "前置需求 "+prereq+" 已放弃或不存在", fmtTime(e.clk.Now()), fmtTime(e.clk.Now()))
		return err
	})
	return raised, err
}

// AfterWaived reports whether the owner was already asked about the
// prerequisite (the marker of RaiseAfterDropped).
func AfterWaived(ctx context.Context, tx *sql.Tx, reqID, prereq string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notify_queue WHERE kind = ? AND req_id = ? AND subject = ?`,
		AfterDroppedKind, reqID, prereq).Scan(&n)
	return n > 0, err
}
