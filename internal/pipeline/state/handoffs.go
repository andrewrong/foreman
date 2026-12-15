package state

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The hand-off ledger (D-454): one row per hand-off with the class of its cause,
// who settled it and why, and whether it had to be escalated to the owner.

type answererKey struct{}

// DefaultAnswerer is who is recorded when a hand-off is settled and nobody said
// otherwise: the CLI cannot tell the owner from a window that ran the command.
const DefaultAnswerer = "owner"

// WithAnswerer carries who settles a hand-off (the caller of foreman answer) to
// CloseHandoff. Blank text returns ctx unchanged.
func WithAnswerer(ctx context.Context, by string) context.Context {
	if strings.TrimSpace(by) == "" {
		return ctx
	}
	return context.WithValue(ctx, answererKey{}, strings.TrimSpace(by))
}

// AnswererOf is the answerer WithAnswerer put in ctx, else DefaultAnswerer.
func AnswererOf(ctx context.Context) string {
	if by, _ := ctx.Value(answererKey{}).(string); by != "" {
		return by
	}
	return DefaultAnswerer
}

// RecordHandoff opens a ledger row for a hand-off of reqID from step.
func RecordHandoff(ctx context.Context, tx *sql.Tx, reqID, class, step, summary, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO handoffs (req_id, class, step, summary, raised_at) VALUES (?, ?, ?, ?, ?)`,
		reqID, class, step, summary, now)
	return err
}

// CloseHandoff settles the open ledger row of reqID, by whoever ctx names (see
// WithAnswerer) or by the release that resumed it; a row already settled is
// left as it was.
func CloseHandoff(ctx context.Context, tx *sql.Tx, reqID string, release bool, reason, now string) error {
	answerer := AnswererOf(ctx)
	if release {
		answerer = "release"
	}
	_, err := tx.ExecContext(ctx, `UPDATE handoffs SET answered_at = ?, answerer = ?, reason = NULLIF(?, '')
		WHERE req_id = ? AND answered_at IS NULL`, now, answerer, reason, reqID)
	return err
}

func audienceOf(class, reqID string) string {
	if class != "requirement" {
		return "主窗口"
	}
	s := strings.TrimPrefix(reqID, "R-")
	if i := strings.LastIndex(s, "-"); i > 0 {
		s = s[:i]
	}
	return s + " 窗口"
}

// EscalateHandoffs tells the owner, once, about every hand-off routed to a
// window (class foreman or requirement) that is still unanswered after wait as
// a normal owner line (D-454 3). wait <= 0 switches it off. It returns how many
// it told.
func EscalateHandoffs(ctx context.Context, db *sqlite.DB, now time.Time, wait time.Duration) (int, error) {
	if wait <= 0 {
		return 0, nil
	}
	n := 0
	err := db.Write(ctx, func(tx *sql.Tx) error {
		type row struct {
			id                  int64
			req, class, step, s string
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, req_id, class, step, summary FROM handoffs
			WHERE answered_at IS NULL AND escalated_at IS NULL AND class != 'owner' AND raised_at <= ? ORDER BY id`, fmtTime(now.Add(-wait)))
		if err != nil {
			return err
		}
		var due []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.req, &r.class, &r.step, &r.s); err != nil {
				_ = rows.Close()
				return err
			}
			due = append(due, r)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, r := range due {
			msg := model.ReqLineTx(ctx, tx, r.req, fmt.Sprintf(" %s 已转人工，交给%s %s 仍无人处理：%s", r.step, audienceOf(r.class, r.req), hours(wait), r.s)) +
				"\n你要做的：自己看一眼；要重试发 foreman continue " + r.req + "，要放弃发 foreman cancel " + r.req
			if _, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('outcome_handoff', ?, ?, ?, ?)`,
				r.req, fmt.Sprintf("%s@esc-%d", r.req, r.id), msg, fmtTime(now)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE handoffs SET escalated_at = ? WHERE id = ?`, fmtTime(now), r.id); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func hours(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", int(d/time.Hour))
	}
	return fmt.Sprintf("%d 分钟", int(d/time.Minute))
}

// HandoffLine is the one Chinese line of foreman status that counts the ledger
// by class (D-454 5); empty when nothing was ever handed off.
func HandoffLine(ctx context.Context, db *sqlite.DB) (string, error) {
	var total, fm, rq, ow, open, esc int
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*),
			COALESCE(SUM(class = 'foreman'), 0), COALESCE(SUM(class = 'requirement'), 0), COALESCE(SUM(class = 'owner'), 0),
			COALESCE(SUM(answered_at IS NULL), 0), COALESCE(SUM(escalated_at IS NOT NULL), 0) FROM handoffs`).Scan(&total, &fm, &rq, &ow, &open, &esc)
	})
	if err != nil || total == 0 {
		return "", err
	}
	return fmt.Sprintf("交接 %d 次：foreman %d、需求窗口 %d、owner %d；未处理 %d，已升级给你 %d", total, fm, rq, ow, open, esc), nil
}
