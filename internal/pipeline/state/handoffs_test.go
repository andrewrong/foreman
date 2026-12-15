package state

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func (e *env) record(req, class, summary string) {
	e.t.Helper()
	err := e.db.Write(e.ctx, func(tx *sql.Tx) error {
		return RecordHandoff(e.ctx, tx, req, class, "checking", summary, fmtTime(e.clk.Now()))
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) close(ctx context.Context, req, reason string) {
	e.t.Helper()
	err := e.db.Write(ctx, func(tx *sql.Tx) error {
		return CloseHandoff(ctx, tx, req, false, reason, fmtTime(e.clk.Now()))
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) owned() []string {
	e.t.Helper()
	var out []string
	err := e.db.Read(e.ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT message FROM notify_queue WHERE kind = 'outcome_handoff' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			if err := rows.Scan(&m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// test:handoff-ledger-records-answerer (D-454 5): a hand-off is one ledger row
// with its class; closing it keeps who settled it and the reason given.
func TestHandoffLedgerRecordsAnswerer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.req("R-p-1")
	e.record("R-p-1", "requirement", "check 未通过")
	var class, step, answerer, reason sql.NullString
	e.read(`SELECT class, step, answerer, reason FROM handoffs WHERE req_id = 'R-p-1'`, nil, &class, &step, &answerer, &reason)
	if class.String != "requirement" || step.String != "checking" || answerer.Valid {
		t.Fatalf("recorded %v %v answerer %v", class, step, answerer)
	}
	e.clk.Advance(10 * time.Minute)
	e.close(WithAnswerer(e.ctx, "requirement-window"), "R-p-1", "A5 was ambiguous; reworded")
	var at sql.NullString
	e.read(`SELECT answered_at, answerer, reason FROM handoffs WHERE req_id = 'R-p-1'`, nil, &at, &answerer, &reason)
	if !at.Valid || answerer.String != "requirement-window" || reason.String != "A5 was ambiguous; reworded" {
		t.Fatalf("closed row: at %v answerer %q reason %q", at, answerer.String, reason.String)
	}
	e.close(e.ctx, "R-p-1", "again") // a closed row is not reopened or overwritten
	e.read(`SELECT answerer FROM handoffs WHERE req_id = 'R-p-1'`, nil, &answerer)
	if answerer.String != "requirement-window" {
		t.Fatalf("answerer overwritten: %q", answerer.String)
	}
}

// test:handoff-escalates-after-two-hours (D-454 3): a hand-off routed to a window
// that nobody answered within the configured time reaches the owner once, as a
// normal owner line; an owner-class, answered or disabled one never does.
func TestHandoffEscalatesAfterTwoHours(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-3"} {
		e.req(id)
	}
	e.record("R-p-1", "foreman", "bad_result 重试用尽")
	e.record("R-p-2", "requirement", "check 未通过：A5 含糊")
	e.record("R-p-3", "owner", "访问申请无结果")
	e.clk.Advance(time.Hour)
	if n, err := EscalateHandoffs(e.ctx, e.db, e.clk.Now(), 2*time.Hour); err != nil || n != 0 || len(e.owned()) != 0 {
		t.Fatalf("after 1h: %d, %v, %q", n, err, e.owned())
	}
	e.clk.Advance(time.Hour + time.Minute)
	e.close(WithAnswerer(e.ctx, "main"), "R-p-1", "fixed in 1.2.3")
	n, err := EscalateHandoffs(e.ctx, e.db, e.clk.Now(), 2*time.Hour)
	got := e.owned()
	if err != nil || n != 1 || len(got) != 1 {
		t.Fatalf("after 2h: %d, %v, %q", n, err, got)
	}
	for _, want := range []string{"R-p-2", "check 未通过：A5 含糊", "p 窗口", "2 小时", "foreman continue R-p-2", "foreman cancel R-p-2"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("owner line lacks %q:\n%s", want, got[0])
		}
	}
	if n, _ := EscalateHandoffs(e.ctx, e.db, e.clk.Now(), 2*time.Hour); n != 0 || len(e.owned()) != 1 {
		t.Fatalf("escalated twice: %d %q", n, e.owned())
	}
	e.record("R-p-1", "foreman", "again")
	e.clk.Advance(24 * time.Hour)
	if n, _ := EscalateHandoffs(e.ctx, e.db, e.clk.Now(), 0); n != 0 { // 0 = off
		t.Fatalf("escalated with the switch off: %d", n)
	}
}

// test:handoff-counts-by-class (D-454 5): the status line counts hand-offs by
// class, with how many are unanswered and how many reached the owner late.
func TestHandoffCountsByClass(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-3", "R-p-4"} {
		e.req(id)
	}
	if line, err := HandoffLine(e.ctx, e.db); err != nil || line != "" {
		t.Fatalf("empty ledger: %q %v", line, err)
	}
	e.record("R-p-1", "foreman", "a")
	e.record("R-p-2", "foreman", "b")
	e.record("R-p-3", "requirement", "c")
	e.record("R-p-4", "owner", "d")
	e.close(WithAnswerer(e.ctx, "main"), "R-p-1", "")
	e.clk.Advance(3 * time.Hour)
	if _, err := EscalateHandoffs(e.ctx, e.db, e.clk.Now(), 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	line, err := HandoffLine(e.ctx, e.db)
	want := "交接 4 次：foreman 2、需求窗口 1、owner 1；未处理 3，已升级给你 2"
	if err != nil || line != want {
		t.Fatalf("line %q, want %q (%v)", line, want, err)
	}
}
