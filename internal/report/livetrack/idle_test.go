package livetrack

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

type idleRow struct{ kind, req, subject, msg string }

func (r *runnerRig) idleRows(t *testing.T) []idleRow {
	t.Helper()
	var out []idleRow
	err := r.tr.DB.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT kind, COALESCE(req_id,''), subject, message FROM notify_queue WHERE kind = 'outcome_idle' ORDER BY id`)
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

// TestIdleNoticeOncePerStateEntry: a requirement idle in reviewing/ci_wait/merging
// beyond notify.idle_after queues one outcome_idle line naming the state and the
// limit, once per state entry; a new entry is a new notice; 0 turns it off (D-362).
func TestIdleNoticeOncePerStateEntry(t *testing.T) {
	r := newRunnerRig(t)
	r.run.IdleAfter = 3 * time.Hour
	seedReq(t, r.st.Work, "R-demo-1", "add the export button", model.HoldNone)
	seedReq(t, r.st.Work, "R-demo-2", "x", model.HoldNone)
	r.exec(`UPDATE requirements SET spec = json_set(spec, '$.goal', 'owners can export a report') WHERE id = 'R-demo-1'`)
	r.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-demo-1', 12, 'foreman/x', 'open')`)
	entered := r.clk.Now()
	r.late = []Stuck{{ID: "R-demo-1", Title: "add the export button", Since: entered, Idle: "ci_wait"}}
	r.clk.Advance(2 * time.Hour)
	if err := r.tick(); err != nil || len(r.idleRows(t)) != 0 {
		t.Fatalf("2h: err %v rows %v", err, r.idleRows(t))
	}
	r.clk.Advance(2 * time.Hour)
	for i := 0; i < 2; i++ {
		if err := r.tick(); err != nil {
			t.Fatal(err)
		}
	}
	rows := r.idleRows(t)
	if len(rows) != 1 || rows[0].req != "R-demo-1" {
		t.Fatalf("want one idle row over two ticks, got %v", rows)
	}
	for _, want := range []string{"R-demo-1 「add the export button」", "ci_wait", "3 小时", "目标：owners can export a report；PR #12"} {
		if !strings.Contains(rows[0].msg, want) {
			t.Fatalf("idle notice lacks %q: %s", want, rows[0].msg)
		}
	}
	if len(r.sent) != 0 {
		t.Fatalf("idle goes through the queue, not Send: %q", r.sent)
	}
	r.late = []Stuck{{ID: "R-demo-1", Title: "add the export button", Since: r.clk.Now().Add(-210 * time.Minute), Idle: "merging"}}
	if err := r.tick(); err != nil || len(r.idleRows(t)) != 2 {
		t.Fatalf("a new state entry is a new notice: err %v rows %v", err, r.idleRows(t))
	}
	r.run.IdleAfter = 0
	r.late = []Stuck{{ID: "R-demo-2", Title: "x", Since: r.clk.Now().Add(-9 * time.Hour), Idle: "reviewing"}}
	if err := r.tick(); err != nil || len(r.idleRows(t)) != 2 {
		t.Fatalf("idle_after 0 is off: err %v rows %v", err, r.idleRows(t))
	}
}
