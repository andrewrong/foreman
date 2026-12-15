package state

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"
)

// MarkSharedFault gives requirement id the same foreman fault as the one that
// was just handed off, unless it already has one, so the next release resumes it
// too (D-382, D-384).
func MarkSharedFault(ctx context.Context, tx *sql.Tx, id, fault, release string) error {
	_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.fault', ?, '$.fault_release', ?)
		WHERE id = ? AND flow = 'blueprint' AND COALESCE(json_extract(bp, '$.fault'), '') = ''`, fault, release, id)
	return err
}

// LastRunID is the newest run of the requirement, or "" when it has none.
func LastRunID(ctx context.Context, tx *sql.Tx, reqID string) (string, error) {
	var run string
	err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE req_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, reqID).Scan(&run)
	if err == sql.ErrNoRows {
		err = nil
	}
	return run, err
}

// AddMainNote leaves a note in the development window's mailbox. head and the
// redacted log tail (led by reason when the tail lacks it) are cut to limit
// bytes: the tail keeps its end, and the result is valid UTF-8.
func AddMainNote(ctx context.Context, tx *sql.Tx, from, head, logTail, reason string, limit int, now string) error {
	tail := Redact(logTail)
	if reason != "" && !strings.Contains(tail, reason) {
		tail = "（" + reason + "）\n" + tail
	}
	if room := limit - len(head); len(tail) > room {
		tail = strings.ToValidUTF8(tail[len(tail)-max(room, 0):], "")
	}
	text := strings.TrimSpace(head + tail)
	if !utf8.ValidString(text) || len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO main_notes (ts, from_window, text) VALUES (?, ?, ?)`, now, from, text)
	return err
}
