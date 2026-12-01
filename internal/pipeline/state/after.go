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
	return db.Write(ctx, func(tx *sql.Tx) error { return e.SetAfterTx(ctx, tx, reqID, after) })
}

// SetAfterTx is SetAfter inside the caller's write transaction, so that the
// caller can validate and write in one transaction (two requests adding
// A after B and B after A at once cannot both pass the cycle check).
func (e *Engine) SetAfterTx(ctx context.Context, tx *sql.Tx, reqID string, after []model.After) error {
	res, err := tx.ExecContext(ctx, `UPDATE requirements SET after = ? WHERE id = ?`, jsonText(orEmpty(after)), reqID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("需求 %s 不存在", reqID)
	}
	return nil
}

// AfterDroppedKind is the notify_queue kind of the marker that the owner was
// asked about a dropped (or missing) prerequisite (D-188); subject is the
// prerequisite's id.
const AfterDroppedKind = "after_dropped"

// RaiseAfterDropped asks the owner what to do with a requirement whose
// prerequisite was dropped (D-188): owner_trigger (H13) with the options resume
// (stop waiting for it) and drop. It does so once per (requirement,
// prerequisite): the marker row is written in the same transaction as the hold,
// and only when the hold really became owner. A requirement that already holds
// something is not asked (the next pass asks, once the hold is over). It reports
// whether it raised.
func (e *Engine) RaiseAfterDropped(ctx context.Context, db *sqlite.DB, reqID, prereq string, ask *AskContent) (bool, error) {
	raised := false
	err := db.Write(ctx, func(tx *sql.Tx) error {
		waived, err := afterWaivedTx(ctx, tx, reqID, prereq, ask.What)
		if err != nil || waived {
			return err
		}
		// A marker without a resume answer (the hold ended some other way, e.g. a
		// retry) is stale: ask again.
		if _, err := tx.ExecContext(ctx, `DELETE FROM notify_queue WHERE kind = ? AND req_id = ? AND subject = ?`,
			AfterDroppedKind, reqID, prereq); err != nil {
			return err
		}
		// Only a requirement that holds nothing can be asked: while it already waits
		// for the owner (another prerequisite asked first) nothing is raised and no
		// marker is written, so the prerequisite is asked once the hold is over.
		var hold string
		if err := tx.QueryRowContext(ctx, `SELECT hold FROM requirements WHERE id = ?`, reqID).Scan(&hold); err != nil || hold != HoldNone {
			return err
		}
		if _, err := e.newTxc(ctx, tx, Event{Name: "owner_trigger", Ask: ask}).transitionReq(reqID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT hold FROM requirements WHERE id = ?`, reqID).Scan(&hold); err != nil || hold != HoldOwner {
			return err
		}
		raised = true
		_, err = tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at, sent_at)
			VALUES (?, ?, ?, ?, ?, ?)`, AfterDroppedKind, reqID, prereq, "前置需求 "+prereq+" 已放弃或不存在", fmtTime(e.clk.Now()), fmtTime(e.clk.Now()))
		return err
	})
	return raised, err
}

// AfterWaived reports whether the owner answered resume to the ask about the
// prerequisite (`what` is the ask's text). The marker alone is not enough: a
// hold can end without that answer (a retry, another ask answered), and then
// the prerequisite is still owed.
func AfterWaived(ctx context.Context, tx *sql.Tx, reqID, prereq, what string) (bool, error) {
	return afterWaivedTx(ctx, tx, reqID, prereq, what)
}

func afterWaivedTx(ctx context.Context, tx *sql.Tx, reqID, prereq, what string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notify_queue q WHERE q.kind = ? AND q.req_id = ? AND q.subject = ?
		AND EXISTS (SELECT 1 FROM asks WHERE req_id = q.req_id AND what = ? AND status = 'answered' AND answer = 'resume')`,
		AfterDroppedKind, reqID, prereq, what).Scan(&n)
	return n > 0, err
}
