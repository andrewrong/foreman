package lifecycle

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// ciLogTail is the log tail of a failed CI job as the finding carries it: the
// header, a long run-up, the failure, and long output after it.
func ciLogTail() string {
	lines := []string{"== ci.yml#web"}
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("setup step %02d %s", i, strings.Repeat("s", 40)))
	}
	lines = append(lines, "(fail) mounts the app [1.20ms]", "error: missing #app", "##[error]Process completed with exit code 1.")
	for i := 0; i < 30; i++ {
		lines = append(lines, fmt.Sprintf("after step %02d %s", i, strings.Repeat("a", 40)))
	}
	return strings.Join(lines, "\n")
}

func (e *bpEnv) askWhat(req string) string {
	e.t.Helper()
	var what string
	e.scan(`SELECT what FROM asks WHERE req_id = '`+req+`' ORDER BY id DESC LIMIT 1`, &what)
	return what
}

func (e *bpEnv) handoffSummary(req string) string {
	e.t.Helper()
	var s string
	e.scan(`SELECT summary FROM handoffs WHERE req_id = '`+req+`' ORDER BY id DESC LIMIT 1`, &s)
	return s
}

func (e *bpEnv) findingTail(req string) string {
	e.t.Helper()
	var s string
	e.scan(`SELECT log_tail FROM findings WHERE req_id = '`+req+`' ORDER BY id DESC LIMIT 1`, &s)
	return s
}

// D-539: when the reason is cut for the ask, the window note and the hand-off
// row, the failing part stays with the header and the cut is said.
func TestFailureCutKeepsFailingPartEverywhere(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Checking, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-5", blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", LogTail: ciLogTail()}); err != nil {
		t.Fatal(err)
	}
	notes := e.outcomes("window_note")
	if len(notes) != 1 {
		t.Fatalf("%d window notes", len(notes))
	}
	places := map[string]string{"ask": e.askWhat("R-p-5"), "window note": notes[0], "hand-off row": e.handoffSummary("R-p-5")}
	for name, got := range places {
		for _, want := range []string{"ci.yml#web", "(fail) mounts the app", "error: missing #app", faillog.CutNote} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, got)
			}
		}
		if strings.Contains(got, "setup step 00") {
			t.Errorf("%s still starts with the run-up, not the failure:\n%s", name, got)
		}
	}
	if row := places["hand-off row"]; strings.Contains(row, "\n") || len([]rune(row)) > 400 {
		t.Errorf("hand-off row is not one short line: %q", row)
	}
	if n := len([]rune(places["ask"])); n > 900 {
		t.Errorf("ask is %d runes: the reason was not cut to 600", n)
	}
	if !strings.Contains(e.findingTail("R-p-5"), "error: missing #app") {
		t.Errorf("stored finding lacks the failure:\n%s", e.findingTail("R-p-5"))
	}
}

// A short reason that is not a log stays as it was: no note, the first line in
// the hand-off row.
func TestFailureCutLeavesShortReasonAlone(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-6", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.CIWait, "foreman/R-p-6"
	e.seed("R-p-6", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-6", blueprint.Event{Name: "needs_action", Head: "h1", Detail: "spec conflict: A1 contradicts A2\nsecond line"}); err != nil {
		t.Fatal(err)
	}
	ask, row := e.askWhat("R-p-6"), e.handoffSummary("R-p-6")
	if !strings.Contains(ask, "spec conflict: A1 contradicts A2\nsecond line") || strings.Contains(ask, faillog.CutNote) {
		t.Errorf("ask changed a short reason: %q", ask)
	}
	if !strings.Contains(row, "spec conflict: A1 contradicts A2") || strings.Contains(row, "second line") || strings.Contains(row, faillog.CutNote) {
		t.Errorf("hand-off row changed a short reason: %q", row)
	}
}
