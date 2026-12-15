package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// outcomes returns the owner outcome lines queued for subject prefix, oldest first.
func (e *bpEnv) outcomes(kind string) []string {
	e.t.Helper()
	var out []string
	err := e.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT message FROM notify_queue WHERE kind = ? ORDER BY id`, kind)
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

// TestOwnerOutcomeHandoffNotice: a hand-off queues one short line for the
// owner: requirement, step, what failed, a cut reason and that a choice (retry
// or drop) is needed. The long recorded notice stays as it was (D-360, D-290).
func TestOwnerOutcomeHandoffNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.CIWait, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	reason := "--- FAIL: TestMin (0.00s)\n" + strings.Repeat("x", 200)
	// needs_action is the owner's by class (D-454); a check failure goes to the requirement window first
	if _, err := e.bp.Apply(ctx, "R-p-5", blueprint.Event{Name: "needs_action", Head: "h1", Detail: reason}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_handoff")
	if len(got) != 1 {
		t.Fatalf("%d outcome_handoff rows, want 1: %q", len(got), got)
	}
	for _, want := range []string{"R-p-5 「t」 ci_wait 已转人工：需要人工处理", "〔目标：g〕", "--- FAIL: TestMin", "你要做的：去 p 窗口看 R-p-5"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("outcome line lacks %q:\n%s", want, got[0])
		}
	}
	for _, bad := range []string{"Telegram", "需要你选择", "点“重试”", "foreman continue"} { // D-414: no button is sent for H5
		if strings.Contains(got[0], bad) {
			t.Errorf("outcome line tells the owner %q, but no ask is sent:\n%s", bad, got[0])
		}
	}
	if head, _, _ := strings.Cut(got[0], "\n"); strings.Count(got[0], "\n") != 1 || len([]rune(head)) > 240 {
		t.Errorf("not one short line and one action line (%d runes):\n%s", len([]rune(got[0])), got[0])
	}
	if long := e.outcomes("handoff"); len(long) != 1 || !strings.Contains(long[0], "已转人工接手") {
		t.Errorf("the recorded handoff notice changed: %q", long)
	}
}

// TestOwnerOutcomeDroppedNotice: a dropped requirement queues one "已放弃" line
// with the step it stopped in and the reason; the quiet steps queue nothing
// (D-360).
func TestOwnerOutcomeDroppedNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-4", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.Coding, "foreman/R-p-4"
	e.seed("R-p-4", m)
	if got := e.outcomes("outcome_dropped"); len(got) != 0 {
		t.Fatalf("a notice before any outcome: %q", got)
	}
	if err := e.bp.Cancel(ctx, "R-p-4"); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_dropped")
	want := "R-p-4 「t」 " + blueprint.Coding + " 已放弃：cancelled by the development session〔目标：g〕\n你要做的：无需操作（需求已放弃，PR 与分支由 foreman 清理）"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("outcome_dropped = %q, want [%q]", got, want)
	}
}

// TestOwnerOutcomeRejectedNotice: a rejected inbox draft queues one line naming
// the requirement (or the file) and the first reason, once per file (D-360).
func TestOwnerOutcomeRejectedNotice(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	draft := oversizedDraft("R-p-1")
	draft["spec"].(map[string]any)["title"], draft["spec"].(map[string]any)["goal"] = "Draft title", "Draft goal"
	putInbox(t, e.home, "big.json", draft)
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	// A crash between the queue write and the move retries under the same name.
	if err := e.s.queueRejectOutcome(ctx, "big.json", []byte(`{"req_id":"R-p-1"}`), "again"); err != nil {
		t.Fatal(err)
	}
	var msg string
	e.row(`SELECT message FROM notify_queue WHERE kind = 'outcome_rejected'`, &msg)
	if !strings.HasPrefix(msg, "R-p-1 「Draft title」 intake 已拒绝：") || !strings.Contains(msg, "〔目标：Draft goal〕") || strings.Count(msg, "\n") != 1 {
		t.Errorf("outcome line %q", msg)
	}
	if n := e.count(`SELECT COUNT(*) FROM notify_queue WHERE kind = 'outcome_rejected'`); n != 1 {
		t.Errorf("%d outcome_rejected rows, want 1", n)
	}
}

// TestHandoffOutcomeKeepsTheCause: the owner line carries the first line of the
// failure up to 240 runes, not a cut at 80 that hides the cause (D-414).
func TestHandoffOutcomeKeepsTheCause(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.CIWait, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	cause := "spec conflict: " + strings.Repeat("a", 120) + " CAUSE-END"
	if _, err := e.bp.Apply(context.Background(), "R-p-5", blueprint.Event{Name: "needs_action", Head: "h1", Detail: cause + "\nsecond line"}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_handoff")
	if len(got) != 1 || !strings.Contains(got[0], "CAUSE-END") || strings.Contains(got[0], "second line") {
		t.Errorf("owner line does not carry the whole first line of the cause: %q", got)
	}
}

// TestHandoffLeavesRequirementWindowNote: a hand-off queues a window_note row
// (never pushed to the owner) with the stage, the cause and the exact commands
// for the requirement window of the project (D-414).
func TestHandoffLeavesRequirementWindowNote(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Checking, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-5", blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Detail: "--- FAIL: TestMin"}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("window_note")
	if len(got) != 1 {
		t.Fatalf("%d window_note rows: %q", len(got), got)
	}
	for _, want := range []string{"R-p-5", "checking", "check 未通过", "--- FAIL: TestMin", "foreman continue R-p-5", "foreman cancel R-p-5"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("window note lacks %q:\n%s", want, got[0])
		}
	}
}

// TestFaultHandoffLeavesNoWindowNote: foreman's own faults belong to the main
// window, so the requirement window gets nothing (D-414, D-384).
func TestFaultHandoffLeavesNoWindowNote(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-1", "")
	e.req("R-p-2", "")
	first := blueprint.New()
	first.State, first.Branch, first.Signatures, first.HandoffFrom = blueprint.HandedOff, "foreman/R-p-1", []string{"sigX"}, blueprint.Checking
	e.seed("R-p-1", first)
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds, m.Signatures = blueprint.Checking, "foreman/R-p-2", 1, []string{"sigX"}
	e.seed("R-p-2", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-2", blueprint.Event{Name: "check_fail", Signature: "sigX", Head: "h1", LogTail: "mise ERROR"}); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes("window_note"); len(got) != 0 {
		t.Errorf("fault hand-off wrote a window note: %q", got)
	}
}
