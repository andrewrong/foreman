package bpexec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// alertAfter is how many ticks in a row a requirement must fail with the same
// decide error before the owner and the development window are told (D-509).
const alertAfter = 2

// kindStuckOwner is the notify_queue kind of the owner copy of the alert; it is
// pushed to Telegram under the quiet hours like the other outcome lines.
const kindStuckOwner = "outcome_stuck"

// stuckFrom is the tag of the notes this executor leaves.
const stuckFrom = "foreman"

// trackStuck records a step error of a requirement. Only a decide error (the
// event cannot be applied to the state, blueprint.ErrInvalid) counts: it comes
// back unchanged on every tick, so it never heals by waiting. The count of the
// same message in a row lives in bp.stuck (status shows it); the alert goes out
// once, when the count reaches alertAfter, and again only when the message
// changes or after a success cleared it (D-509).
func (e *Exec) trackStuck(ctx context.Context, id string, err error) {
	if !errors.Is(err, blueprint.ErrInvalid) {
		return
	}
	msg := err.Error()
	if len(msg) > 800 {
		msg = strings.ToValidUTF8(msg[:800], "") // the main-window note is a pointer, not a report
	}
	count := 0
	werr := e.DB.Write(ctx, func(tx *sql.Tx) error {
		var prev string
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.stuck.error'), ''), COALESCE(json_extract(bp, '$.stuck.count'), 0) FROM requirements WHERE id = ?`, id).Scan(&prev, &n); err != nil {
			return err
		}
		count = 1
		if prev == msg {
			count = n + 1
		}
		if _, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.stuck', json_object('error', ?, 'count', ?)) WHERE id = ?`, msg, count, id); err != nil {
			return err
		}
		if count != alertAfter {
			return nil
		}
		now := e.Clock.Now().UTC().Format(rows.TimeLayout)
		text := fmt.Sprintf("需求 %s 连续 %d 次在决策时出错（同一个错误，不会自己好）：%s\n请排查并修复（foreman status 的该需求行也显示此错误）。", id, count, msg)
		if _, err := tx.ExecContext(ctx, `INSERT INTO main_notes (ts, from_window, text) VALUES (?, ?, ?)`, now, stuckFrom, text); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES (?, ?, ?, ?, ?)`,
			kindStuckOwner, id, "stuck "+id, "需求 "+id+" 卡住：连续 "+fmt.Sprint(count)+" 次决策出错："+msg+"。已留言给开发窗口。", now)
		return err
	})
	if e.Log != nil {
		e.Log.Error("requirement stuck: "+id, "req", id, "count", count, "error", strings.TrimSpace(msg))
		if werr != nil {
			e.Log.Error("requirement stuck: cannot record it", "req", id, "error", werr)
		}
	}
}

// clearStuck drops bp.stuck after a step that did not fail.
func (e *Exec) clearStuck(ctx context.Context, id string) {
	var has bool
	if e.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT json_type(bp, '$.stuck') IS NOT NULL FROM requirements WHERE id = ?`, id).Scan(&has)
	}) != nil || !has {
		return
	}
	_ = e.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_remove(bp, '$.stuck') WHERE id = ?`, id)
		return err
	})
}
