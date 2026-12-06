package digest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// DevHold is an open technical hold (H5, H7) that goes to the development
// session, not to the owner's Telegram (D-110 2). The digest still lists it so
// the owner knows the requirement is stuck (D-144).
type DevHold struct {
	ReqID, H string
	// Where is the step and stage the requirement is stuck in ("S8 CI"); empty
	// when the ask is not about a step.
	Where string
	// At is when the ask was raised in the project time zone: "18:38", with the
	// date when it was not today.
	At string
	// Since is when the ask was raised.
	Since time.Time
}

func stageName(stage string) string {
	switch stage {
	case "code":
		return "编码"
	case "check":
		return "CI"
	case "review":
		return "评审"
	case "merge":
		return "合并"
	}
	return stage
}

// loadDevHolds lists the open H5 and H7 asks, oldest first.
func loadDevHolds(ctx context.Context, tx *sql.Tx, get func(string) *Facts, loc *time.Location, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.req_id, a.h_item, a.subject, a.sent_at,
			COALESCE(s.resume_stage, s.stage, '')
		FROM asks a LEFT JOIN steps s ON s.id = a.subject
		WHERE a.status = 'open' AND a.h_item IN `+model.DevHoldsSQL()+` ORDER BY a.sent_at, a.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h DevHold
		var subject, sent, stage string
		if err := rows.Scan(&h.ReqID, &h.H, &subject, &sent, &stage); err != nil {
			return err
		}
		since := parseTime(sql.NullString{String: sent, Valid: true}).In(loc)
		h.Since = since
		h.At = since.Format("15:04")
		if ny, nm, nd := now.In(loc).Date(); since.Year() != ny || since.Month() != nm || since.Day() != nd {
			h.At = since.Format("01-02 15:04")
		}
		if _, step, ok := strings.Cut(subject, "/"); ok && stage != "" {
			h.Where = step + " " + stageName(stage)
		}
		f := get(model.ProjectOf(h.ReqID))
		f.DevHolds = append(f.DevHolds, h)
	}
	return rows.Err()
}

// devHoldText is one digest line: no options, the owner has nothing to do.
func devHoldText(h DevHold) string {
	where := "卡住"
	if h.Where != "" {
		where = "卡在 " + h.Where
	}
	return fmt.Sprintf("开发会话处理中：%s %s（%s，自 %s）", h.ReqID, where, h.H, h.At)
}
