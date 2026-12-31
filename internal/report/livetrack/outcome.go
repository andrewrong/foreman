package livetrack

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// KindLive is the notify_queue kind of the owner's "requirement is live" line
// (D-360). The ask pump pushes it as written, not wrapped in the kind.
const KindLive = "outcome_live"

// KindWindowLive is the notify_queue kind of the same news for the project's
// requirement window, which waits for it instead of polling (D-706). It is not
// an owner kind.
const KindWindowLive = "window_live"

// queueLive queues, in the transaction that marks id live, the one line that
// tells the owner. A requirement the not-live alarm already covered is told by
// the recovery notice instead (D-331 4), so it gets no second message; the
// (kind, subject) check makes a second report of the same deploy change nothing.
// commit is empty for a requirement that was complete at merge.
func queueLive(ctx context.Context, tx *sql.Tx, id, commit, now string) error {
	f, err := loadFacts(ctx, tx, id)
	if err != nil { // the requirement row is gone: still say which one is live
		f = Facts{ID: id, Merged: true}
	}
	v := Judge(f)
	n, m := len(v.Proofs), len(v.Unproven)
	where := "线上版本 " + short(commit)
	if commit == "" {
		where = "合并即完成，无需部署"
	}
	var text string
	switch {
	case m > 0: // merged and live, but not finished properly (D-363)
		text = fmt.Sprintf(" 已合并并上线，但 %d 项验收未证明：%s；%s", m, strings.Join(v.Unproven, "、"), where)
	case n == 0:
		text = " 已上线（无验收项）：" + where
	default:
		text = fmt.Sprintf(" 已上线：验收 %d/%d 已证明，%s", n, n, where)
	}
	action := "\n你要做的：无需操作（已上线）"
	if m > 0 {
		action = "\n你要做的：无需操作（这只是提醒；要看未证明的验收项，执行 foreman status）"
	}
	msg := model.ReqLine(id, f.Title, f.Goal, f.PR, text) + action
	// The window hears of it even when the owner was told by an alarm's recovery.
	if _, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)`,
		KindWindowLive, id, id, model.ReqLine(id, f.Title, f.Goal, f.PR, text), now, KindWindowLive, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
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
