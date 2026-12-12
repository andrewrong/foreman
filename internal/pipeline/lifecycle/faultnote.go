package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// noteMaxBytes keeps a fault note inside what the main_notes store takes
// (note.MaxText, D-378); lifecycle may not import notify, so the bound is kept here.
const noteMaxBytes = 2000

// faultNoteFrom is the from_window of notes foreman leaves for itself.
const faultNoteFrom = "foreman"

// leaveFaultNote tells the development window about a hand-off caused by
// foreman itself (D-384): a row in main_notes in the same transaction as the
// hand-off, with the requirement ids, the failure signature, the log tail and
// the run. It does not message the owner; the owner has the outcome FYI. When
// the failure is shared with another requirement, that one becomes a fault too,
// so the next release resumes it as well.
func leaveFaultNote(ctx context.Context, tx *sql.Tx, reqID string, out blueprint.Outcome, ev blueprint.Event, now string) error {
	if out.Machine.Fault == "" {
		return nil
	}
	ids := reqID
	if ev.SharedWith != "" {
		ids += "、" + ev.SharedWith
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.fault', ?, '$.fault_release', ?)
			WHERE id = ? AND flow = 'blueprint' AND COALESCE(json_extract(bp, '$.fault'), '') = ''`,
			out.Machine.Fault, ev.Release, ev.SharedWith)
		if err != nil {
			return err
		}
	}
	var run string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE req_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, reqID).Scan(&run); err != nil && err != sql.ErrNoRows {
		return err
	}
	head := "foreman 自身故障交接，需要主窗口修复（owner 只收到通知，无需操作）\n需求：" + ids +
		"\n失败：" + failureOf(ev, out.Machine) + "\n运行：" + firstNonEmpty(run, "（无）") +
		"\n修好并发布新版本后，已交接的需求会自动重试一次（D-368）；处理完请 foreman note done 本条。\n日志末尾：\n"
	tail := state.Redact(ev.LogTail)
	if d := outcomeReason(state.Redact(ev.Detail)); d != "" && !strings.Contains(tail, d) {
		tail = "（" + d + "）\n" + tail
	}
	if room := noteMaxBytes - len(head); len(tail) > room {
		tail = strings.ToValidUTF8(tail[len(tail)-max(room, 0):], "")
	}
	text := strings.TrimSpace(head + tail)
	if !utf8.ValidString(text) || len(text) > noteMaxBytes {
		text = strings.ToValidUTF8(text[:noteMaxBytes], "")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO main_notes (ts, from_window, text) VALUES (?, ?, ?)`, now, faultNoteFrom, text)
	return err
}
