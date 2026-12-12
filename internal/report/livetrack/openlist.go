package livetrack

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// kindOpen is the notify_queue kind of the daily list of requirements that are
// not in a terminal verdict; the ask pump sends it as written (D-363).
const kindOpen = "outcome_open"

// KindLabel is the owner-facing name of a verdict kind.
func KindLabel(kind string) string {
	return map[string]string{
		KindDone: "已完成", KindInProgress: "进行中", KindNeedsOwner: "等你决定", KindDevSession: "等开发会话",
		KindFailedOrDropped: "失败或已放弃", KindMergedUnproven: "已合并但验收未证明",
	}[kind]
}

// Age is a duration as the owner reads it: minutes, hours or days.
func Age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", max(int(d.Minutes()), 0))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	}
	return fmt.Sprintf("%d 天", int(d.Hours()/24))
}

// openList queues, once per day, one message listing every requirement that is
// not in a terminal verdict. Nothing is queued when the list is empty. The
// subject is the date, so a repeated tick the same day adds nothing.
func (r *Runner) openList(ctx context.Context) error {
	if !r.OpenDaily {
		return nil
	}
	now := r.Clock.Now()
	day := now.UTC().Format(time.DateOnly)
	var queued int
	if err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notify_queue WHERE kind = ? AND subject = ?`, kindOpen, day).Scan(&queued)
	}); err != nil || queued > 0 {
		return err
	}
	open, err := Open(ctx, r.DB, now)
	if err != nil || len(open) == 0 {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "未完成需求（%d）：", len(open))
	needsOwner := false
	for _, v := range open {
		needsOwner = needsOwner || v.Kind == KindNeedsOwner
		text := " " + KindLabel(v.Kind)
		if !v.Since.IsZero() {
			text += "，已 " + Age(now.Sub(v.Since))
		}
		if v.Next != "" {
			text += "，" + v.Next
		}
		b.WriteString("\n- " + model.ReqLine(v.ID, v.Title, v.Goal, v.PR, text))
	}
	if needsOwner { // D-381: the closing line says what the owner does
		b.WriteString("\n你要做的：标「等你决定」的需求，回答 Telegram 里它的询问（点按钮），或用 foreman status 看详情；其余无需操作")
	} else {
		b.WriteString("\n你要做的：无需操作（都在自动推进，或等开发会话处理）")
	}
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
			SELECT ?, NULL, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)`,
			kindOpen, day, b.String(), r.now(), kindOpen, day)
		return err
	})
}
