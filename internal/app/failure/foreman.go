package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Requirements held for a foreman defect (D-138 2): a session reported that the
// cause lies in something foreman controls. The hold itself is the state
// machine's; this file is what foremand does around it: the issue log entry
// (D-105 1), the lines of foreman status, and the single resume per foremand
// version.

// ClassForeman is the class of the issue-log entry of a hold=foreman
// requirement: Command is "<req id>#<n>", n counting the holds of that
// requirement, so a hold after a failed fix is a new entry.
const ClassForeman = "foreman"

// resumeVersionKey is the work.db meta key of the foremand version that last
// resumed the held requirements.
const resumeVersionKey = "foreman_hold_resumed_by"

// Held is a requirement on hold=foreman.
type Held struct {
	ReqID string
	model.ForemanHold
}

// HeldRequirements lists the requirements on hold=foreman, by id.
func HeldRequirements(ctx context.Context, db *sqlite.DB) ([]Held, error) {
	var out []Held
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(foreman_defect, '{}') FROM requirements
			WHERE hold = 'foreman' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h Held
			var raw string
			if err := rows.Scan(&h.ReqID, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &h.ForemanHold); err != nil {
				return fmt.Errorf("requirement %s: foreman_defect: %w", h.ReqID, err)
			}
			out = append(out, h)
		}
		return rows.Err()
	})
	return out, err
}

// RecordForemanHolds appends one issue-log entry per hold=foreman requirement
// that has none yet. The text is the redacted, bounded one the state machine
// stored.
func RecordForemanHolds(ctx context.Context, db *sqlite.DB, log *IssueLog) {
	held, err := HeldRequirements(ctx, db)
	if err != nil {
		return
	}
	for _, h := range held {
		_ = log.AddOnce(IssueEntry{Project: model.ProjectOf(h.ReqID), Where: h.ReqID, Class: ClassForeman,
			Command: fmt.Sprintf("%s#%d", h.ReqID, h.Count), Reason: h.Reason, Log: LogLines(h.Evidence)})
	}
}

// HeldLines is the section of `foreman status` for the requirements held for a
// foreman defect (Chinese, for the owner); nil when there are none. The list
// comes from the requirements themselves, so a requirement stays listed for as
// long as it is held, however old the log entry.
func HeldLines(ctx context.Context, db *sqlite.DB) []string {
	held, err := HeldRequirements(ctx, db)
	if err != nil || len(held) == 0 {
		return nil
	}
	var out []string
	for _, h := range held {
		line := fmt.Sprintf("需求 %s 因 foreman 缺陷暂停（%s），等 foreman 修复，不耗费用", h.ReqID, h.Reason)
		if h.Again {
			line += "；上次修复没有解决"
		}
		out = append(out, line)
		if h.Workaround != "" {
			out = append(out, "  会话给出的绕过办法："+h.Workaround)
		}
	}
	return append(out, "  foremand 新版本启动后自动恢复一次；也可在询问里选择放弃或按绕过办法继续")
}

// ResumeForemanHolds resumes every hold=foreman requirement once, when this
// foremand runs a version other than the one that last did (D-138 2). It
// returns the requirements resumed. The version is recorded last: if foremand
// dies half way, the next start finishes the job, and a requirement already
// resumed is no longer held, so nothing is resumed twice.
func ResumeForemanHolds(ctx context.Context, db *sqlite.DB, eng *state.Engine, version string) ([]string, error) {
	var last string
	err := db.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, resumeVersionKey).Scan(&last)
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if last == version {
		return nil, nil
	}
	held, err := HeldRequirements(ctx, db)
	if err != nil {
		return nil, err
	}
	var resumed []string
	for _, h := range held {
		if _, err := eng.TransitionReq(ctx, db, h.ReqID, state.Event{Name: "foreman_resume"}); err != nil {
			return resumed, fmt.Errorf("resume %s: %w", h.ReqID, err)
		}
		resumed = append(resumed, h.ReqID)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, resumeVersionKey, version)
		return err
	})
	return resumed, err
}
