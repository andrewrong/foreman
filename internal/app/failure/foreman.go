package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Requirements held for a foreman defect (D-138 2): a session reported that the
// cause lies in something foreman controls. The hold itself is the state
// machine's; this file is what foremand does around it: the issue log entry
// (D-105 1) and the lines of foreman status. Nothing resumes a hold any more:
// the legacy engine that set it is gone (D-263).

// ClassForeman is the class of the issue-log entry of a hold=foreman
// requirement: Command is "<req id>#<n>", n counting the holds of that
// requirement, so a hold after a failed fix is a new entry.
const ClassForeman = "foreman"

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
	return append(out, "  可在询问里选择放弃或按绕过办法继续")
}
