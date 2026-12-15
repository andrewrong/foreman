package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// lastLine is the text after the final newline.
func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }

// TestOwnerOutcomeHandoffSaysWhatToDo: a hand-off that waits for the owner ends
// with the line that names both choices and their exact commands (task 404).
func TestOwnerOutcomeHandoffSaysWhatToDo(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.CIWait, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-5", blueprint.Event{Name: "needs_action", Head: "h1", Detail: "--- FAIL: TestMin"}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_handoff")
	if len(got) != 1 {
		t.Fatalf("%d rows: %q", len(got), got)
	}
	last := lastLine(got[0])
	if !strings.Contains(last, "去 p 窗口看 R-p-5") || strings.Contains(last, "Telegram") {
		t.Errorf("last line does not point at the requirement window:\n%s", got[0])
	}
	if !strings.HasPrefix(last, "你要做的：") {
		t.Errorf("the action is not its own last line:\n%s", got[0])
	}
}

// TestOwnerOutcomeSharedSignatureIsForemanProblem: when another, unrelated
// requirement is already handed off on the same failure signature, the second
// hand-off is told as foreman's own problem for the main window: nothing is the
// owner's to do and retry or drop is not offered as his job; the ask says so
// too (task 404, the R-pi-agent-lab-16/17 case).
func TestOwnerOutcomeSharedSignatureIsForemanProblem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-1", "")
	e.req("R-p-2", "")
	first := blueprint.New()
	first.State, first.Branch, first.Signatures = blueprint.HandedOff, "foreman/R-p-1", []string{"sigX"}
	e.seed("R-p-1", first)
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds, m.Signatures = blueprint.Checking, "foreman/R-p-2", 1, []string{"sigX"}
	e.seed("R-p-2", m)
	if _, err := e.bp.Apply(ctx, "R-p-2", blueprint.Event{Name: "check_fail", Signature: "sigX", Head: "h1", Detail: "mise ERROR failed to install"}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_handoff")
	if len(got) != 1 {
		t.Fatalf("%d rows: %q", len(got), got)
	}
	for _, want := range []string{"foreman 自己的问题", "主窗口", "R-p-1", "你要做的：无需操作"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("notice lacks %q:\n%s", want, got[0])
		}
	}
	for _, bad := range []string{"需要你选择", "foreman continue", "foreman cancel"} {
		if strings.Contains(got[0], bad) {
			t.Errorf("notice offers the owner %q:\n%s", bad, got[0])
		}
	}
	if !strings.HasPrefix(lastLine(got[0]), "你要做的：无需操作") {
		t.Errorf("last line is not the no-action line:\n%s", got[0])
	}
	var what string
	e.scan(`SELECT what FROM asks WHERE req_id = 'R-p-2' AND status = 'open'`, &what)
	if !strings.Contains(what, "foreman 自身故障") || !strings.Contains(what, "你要做的：无需操作") {
		t.Errorf("ask does not say it is foreman's fault with nothing to do: %s", what)
	}
	// A signature nobody else is stuck on does not count.
	e.req("R-p-3", "")
	m3 := blueprint.New()
	m3.State, m3.Branch, m3.RepairRounds, m3.Signatures = blueprint.Checking, "foreman/R-p-3", 1, []string{"sigY"}
	e.seed("R-p-3", m3)
	if _, err := e.bp.Apply(ctx, "R-p-3", blueprint.Event{Name: "check_fail", Signature: "sigY", Head: "h1", Detail: "x"}); err != nil {
		t.Fatal(err)
	}
	// D-454: it is the requirement's own; its window is told, the owner only on escalation
	if got := e.outcomes("outcome_handoff"); len(got) != 1 {
		t.Errorf("an unshared signature reached the owner at once: %q", got)
	}
	if notes := e.outcomes("window_note"); len(notes) != 1 || strings.Contains(notes[0], "foreman 自己的问题") {
		t.Errorf("an unshared signature was not left for the requirement window: %q", notes)
	}
}

// TestOwnerOutcomeFaultHandoffSaysNoAction: a hand-off on foreman's own infra
// failure ends with the no-action line, not retry or drop (task 404).
func TestOwnerOutcomeFaultHandoffSaysNoAction(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-6", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.Checking, "foreman/R-p-6"
	m.Counters = map[string]int{"infra": blueprint.Cap("infra")}
	e.seed("R-p-6", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-6", blueprint.Event{Name: "infra", Head: "h1", Detail: "disk full"}); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_handoff")
	if len(got) != 1 || !strings.HasPrefix(lastLine(got[0]), "你要做的：无需操作") || strings.Contains(got[0], "foreman continue") {
		t.Errorf("fault notice: %q", got)
	}
}

// TestOwnerOutcomeDroppedAndRejectedSayNoAction: the two closing lines say the
// owner has nothing to do (task 404).
func TestOwnerOutcomeDroppedAndRejectedSayNoAction(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-4", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.Coding, "foreman/R-p-4"
	e.seed("R-p-4", m)
	if err := e.bp.Cancel(context.Background(), "R-p-4"); err != nil {
		t.Fatal(err)
	}
	got := e.outcomes("outcome_dropped")
	if len(got) != 1 || !strings.HasPrefix(lastLine(got[0]), "你要做的：无需操作（") {
		t.Errorf("dropped notice: %q", got)
	}

	ie := newInboxEnv(t)
	putInbox(t, ie.home, "big.json", oversizedDraft("R-p-1"))
	if _, err := ie.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	var msg string
	ie.row(`SELECT message FROM notify_queue WHERE kind = 'outcome_rejected'`, &msg)
	if !strings.HasPrefix(lastLine(msg), "你要做的：无需操作（") {
		t.Errorf("rejected notice: %q", msg)
	}
}

// TestOwnerRemindSaysWhatToDo: the reminder of an unanswered ask names the
// ask to answer (task 404).
func TestOwnerRemindSaysWhatToDo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-7", "")
	err := e.stores.Work.Write(ctx, func(tx *sql.Tx) error {
		return dataEffect(ctx, tx, "remind_owner", "R-p-7", blueprint.Machine{}, blueprint.Outcome{}, blueprint.Event{}, "2026-12-12T00:00:00Z", "")
	})
	if err != nil {
		t.Fatal(err)
	}
	var msg string
	e.scan(`SELECT message FROM notify_queue WHERE kind = 'remind'`, &msg)
	if !strings.HasPrefix(lastLine(msg), "你要做的：") || !strings.Contains(lastLine(msg), "按钮") {
		t.Errorf("remind notice: %q", msg)
	}
}
