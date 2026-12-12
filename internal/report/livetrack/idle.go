package livetrack

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// kindIdle is the notify_queue kind of the idle line; the ask pump sends it as
// written (D-360 outcome kinds, D-362).
const kindIdle = "outcome_idle"

// idle queues one owner line per requirement that sat in one waiting state
// (reviewing, ci_wait, merging) for IdleAfter. The dedupe key is the state
// entry time in stuck_notices, written with the queue row in one transaction,
// so a tick that fails midway repeats nothing and a new entry is a new notice.
func (r *Runner) idle(ctx context.Context, all []Stuck) error {
	if r.IdleAfter <= 0 {
		return nil
	}
	now := r.Clock.Now()
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, s := range all {
			if s.Idle == "" || now.Sub(s.Since) < r.IdleAfter {
				continue
			}
			since := s.Since.UTC().Format(timeLayout)
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stuck_notices (req_id, since, sent_at) VALUES (?, ?, ?)`, s.ID, since, r.now())
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
			msg := model.ReqLineTx(ctx, tx, s.ID, fmt.Sprintf(" 在 %s 停留超过 %d 小时仍无进展，请看一下\n你要做的：执行 foreman status 看它卡在哪；只有标「等你决定」的才需要你动手，其余无需操作", s.Idle, int(r.IdleAfter.Hours())))
			if _, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES (?, ?, ?, ?, ?)`,
				kindIdle, s.ID, s.ID+"@"+since, msg, r.now()); err != nil {
				return err
			}
		}
		return nil
	})
}
