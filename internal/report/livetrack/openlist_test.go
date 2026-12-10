package livetrack

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func (r *runnerRig) openRows(t *testing.T) []idleRow {
	t.Helper()
	var out []idleRow
	err := r.tr.DB.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT kind, COALESCE(req_id,''), subject, message FROM notify_queue WHERE kind = 'outcome_open' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x idleRow
			if err := rows.Scan(&x.kind, &x.req, &x.subject, &x.msg); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// test:open-requirements-daily (D-363)
// TestOpenRequirementsDaily: once a day the owner gets one outcome_open message
// listing every requirement that is not in a terminal verdict, each with its
// context line, verdict and what it waits on; nothing is queued when the list is
// empty, a second tick on the same day adds nothing, the next day adds one (D-363).
func TestOpenRequirementsDaily(t *testing.T) {
	r := newRunnerRig(t)
	r.run.OpenDaily = true
	if err := r.tick(); err != nil || len(r.openRows(t)) != 0 {
		t.Fatalf("nothing open: err %v rows %v", err, r.openRows(t))
	}
	seedReq(t, r.st.Work, "R-demo-1", "add the export button", model.HoldNone)
	seedReq(t, r.st.Work, "R-demo-2", "fix login", model.HoldNone)
	r.exec(`UPDATE requirements SET spec = json_set(spec, '$.goal', 'owners can export a report') WHERE id = 'R-demo-1'`)
	r.exec(`UPDATE requirements SET bp = json_object('state', 'ci_wait', 'entered_at', '2026-12-06T09:00:00Z') WHERE id = 'R-demo-1'`)
	r.exec(`UPDATE requirements SET bp = json_object('state', 'done') WHERE id = 'R-demo-2'`)
	r.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-demo-1', 12, 'foreman/x', 'open')`)
	for i := 0; i < 2; i++ {
		if err := r.tick(); err != nil {
			t.Fatal(err)
		}
	}
	rows := r.openRows(t)
	if len(rows) != 1 {
		t.Fatalf("want one open list over two ticks, got %v", rows)
	}
	for _, want := range []string{"未完成需求（1）", "R-demo-1 「add the export button」", "目标：owners can export a report；PR #12", "等待 CI 结果", "已 1 小时"} {
		if !strings.Contains(rows[0].msg, want) {
			t.Errorf("open list lacks %q:\n%s", want, rows[0].msg)
		}
	}
	if len(r.sent) != 0 {
		t.Errorf("the list goes through the queue, not Send: %q", r.sent)
	}
	r.clk.Advance(25 * time.Hour)
	if err := r.tick(); err != nil || len(r.openRows(t)) != 2 {
		t.Fatalf("the next day is a new list: err %v rows %v", err, r.openRows(t))
	}
}

// A hand-off foreman itself caused is listed as the dev session's, one the
// requirement caused as the owner's (D-368).
func TestOpenRequirementsFaultListedAsDevSession(t *testing.T) {
	r := newRunnerRig(t)
	r.run.OpenDaily = true
	seedReq(t, r.st.Work, "R-demo-1", "broken machinery", model.HoldNone)
	seedReq(t, r.st.Work, "R-demo-2", "broken tests", model.HoldNone)
	r.exec(`UPDATE requirements SET bp = json_object('state', 'handed_off', 'fault', 'infra|k') WHERE id = 'R-demo-1'`)
	r.exec(`UPDATE requirements SET bp = json_object('state', 'handed_off') WHERE id = 'R-demo-2'`)
	if err := r.tick(); err != nil || len(r.openRows(t)) != 1 {
		t.Fatalf("err %v rows %v", err, r.openRows(t))
	}
	var dev, owner string
	for _, line := range strings.Split(r.openRows(t)[0].msg, "\n") {
		switch {
		case strings.Contains(line, "R-demo-1"):
			dev = line
		case strings.Contains(line, "R-demo-2"):
			owner = line
		}
	}
	if !strings.Contains(dev, "等开发会话") || strings.Contains(dev, "等你决定") {
		t.Errorf("fault line: %s", dev)
	}
	if strings.Contains(owner, "等开发会话") {
		t.Errorf("requirement failure moved to the dev session: %s", owner)
	}
}
