package livetrack

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Stuck is a requirement nobody has touched since Since.
type Stuck struct {
	ID, Title string
	Since     time.Time
	// Idle is the blueprint state (reviewing, ci_wait, merging) of an item that
	// is only idle, not handed off; empty for the stuck escalation (D-362).
	Idle string
}

// Runner sends the notices of D-331 4 and 6: the not-live alarm, the "now
// live" notice and the stuck escalation. All state is in work.db, written only
// after a send succeeded, so a failed send is tried again by the next Tick.
type Runner struct {
	*Tracker
	// Send delivers one message to the owner.
	Send func(ctx context.Context, text string) error
	// Alarm is notify.live_alarm_after, StuckAfter is notify.stuck_after.
	Alarm, StuckAfter time.Duration
	// IdleAfter is notify.idle_after: how long a requirement may sit in one
	// waiting blueprint state before the owner is told once; 0 is off (D-362).
	IdleAfter time.Duration
	// OpenDaily turns on the daily list of requirements not in a terminal verdict (D-363).
	OpenDaily bool
	// Stuck lists the requirements handed off or waiting, with when they entered that state; nil means none.
	Stuck func(ctx context.Context) ([]Stuck, error)
}

// Tick sends what is due. Each kind is independent: one failing does not stop
// the others, and every error is returned.
func (r *Runner) Tick(ctx context.Context) error {
	if r.Send == nil {
		return nil
	}
	return errors.Join(r.alarm(ctx), r.recovered(ctx), r.stuck(ctx), r.openList(ctx))
}

// line is one requirement as the owner reads it in a notice: id, title, goal
// and pull request (D-363). The context is read from work.db; when that fails
// the line still names the requirement by id and title.
func (r *Runner) line(ctx context.Context, id, title string) string {
	var goal string
	var pr int
	_ = r.DB.Read(ctx, func(tx *sql.Tx) error {
		t, g, n := model.ReqContext(ctx, tx, id)
		title, goal, pr = cmp.Or(t, title), g, n
		return nil
	})
	return model.ReqLine(id, title, goal, pr, "")
}

func (r *Runner) bullets(ctx context.Context, rs []Req) string {
	var b strings.Builder
	for _, q := range rs {
		fmt.Fprintf(&b, "\n- %s", r.line(ctx, q.ID, q.Title))
	}
	return b.String()
}

func (r *Runner) alarm(ctx context.Context) error {
	rs, err := r.Overdue(ctx, r.Alarm)
	if err != nil || len(rs) == 0 {
		return err
	}
	text := fmt.Sprintf("已合并未上线（%d）：合并超过 %d 分钟，线上服务还没带上这些需求：%s", len(rs), int(r.Alarm.Minutes()), r.bullets(ctx, rs))
	if err := r.Send(ctx, text); err != nil {
		return fmt.Errorf("live alarm: %w", err)
	}
	return r.MarkAlarmed(ctx, rs)
}

func (r *Runner) recovered(ctx context.Context) error {
	rs, err := r.Recovered(ctx)
	if err != nil || len(rs) == 0 {
		return err
	}
	if err := r.Send(ctx, fmt.Sprintf("已上线（%d）：之前报警的需求现在线上服务已经带上：%s", len(rs), r.bullets(ctx, rs))); err != nil {
		return fmt.Errorf("live recovery: %w", err)
	}
	return r.MarkRecovered(ctx, rs)
}

// stuck escalates the requirements that stayed stuck for StuckAfter, once per
// (requirement, since).
func (r *Runner) stuck(ctx context.Context) error {
	if r.Stuck == nil {
		return nil
	}
	all, err := r.Stuck(ctx)
	if err != nil {
		return err
	}
	if err := r.idle(ctx, all); err != nil {
		return err
	}
	var due []Stuck
	var keys []string
	err = r.DB.Read(ctx, func(tx *sql.Tx) error {
		for _, s := range all {
			if s.Idle != "" || r.Clock.Now().Sub(s.Since) < r.StuckAfter {
				continue
			}
			since := s.Since.UTC().Format(timeLayout)
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM stuck_notices WHERE req_id = ? AND since = ?`, s.ID, since).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				due = append(due, s)
				keys = append(keys, since)
			}
		}
		return nil
	})
	if err != nil || len(due) == 0 {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "卡住超过 %d 小时仍无人处理（%d）：", int(r.StuckAfter.Hours()), len(due))
	for _, s := range due {
		fmt.Fprintf(&b, "\n- %s", r.line(ctx, s.ID, s.Title))
	}
	if err := r.Send(ctx, b.String()); err != nil {
		return fmt.Errorf("stuck notice: %w", err)
	}
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		for i, s := range due {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stuck_notices (req_id, since, sent_at) VALUES (?, ?, ?)`, s.ID, keys[i], r.now()); err != nil {
				return err
			}
		}
		return nil
	})
}
