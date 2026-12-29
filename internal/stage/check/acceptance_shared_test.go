package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Items with identical command text run it once per check and share the result
// and its log; other text runs separately; a failure fails every item that
// shares the command (D-689).
func TestAcceptanceSameCommandRunsOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	ran := filepath.Join(t.TempDir(), "ran")
	// Each execution leaves a mark outside the checkout.
	mark := func(tag string) string { return "echo " + tag + " >> '" + ran + "'" }
	runs := func(tag string) int {
		data, err := os.ReadFile(ran)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), tag+"\n")
	}
	r := w.req()
	r.Acceptance = []AcceptanceItem{{ID: "A1", Command: mark("same")}, {ID: "A2", Command: mark("other")},
		{ID: "A3", Command: mark("same")}, {ID: "A4", Command: mark("same") + " "}}
	ev := checkRun(t, w.env, r)
	if ev.Name != model.EventCheckPass {
		t.Fatalf("%+v, want check_pass", ev)
	}
	if n := runs("same"); n != 2 { // A1 and A3 share one run; A4's text differs
		t.Errorf("the command of A1, A3 and A4 ran %d times, want 2", n)
	}
	if n := runs("other"); n != 1 {
		t.Errorf("A2's command ran %d times, want 1", n)
	}
	for _, id := range []string{"A1", "A2", "A3", "A4"} {
		if !model.AcceptancePassed(ev.Note, id) {
			t.Errorf("note does not record %s as passed: %s", id, ev.Note)
		}
	}
	for _, id := range []string{"A1", "A3"} {
		if want := id + " ran once with A1, A3 (log acceptance-A1.log)"; !strings.Contains(ev.Note, want) {
			t.Errorf("note lacks %q: %s", want, ev.Note)
		}
	}
	log, err := os.ReadFile(filepath.Join(r.RunDir, "acceptance-A1.log"))
	if err != nil || !strings.Contains(string(log), "echo same") {
		t.Errorf("the shared log: %v\n%s", err, log)
	}

	// Another check of the same head runs the command again.
	checkRun(t, w.env, r)
	if n := runs("same"); n != 4 {
		t.Errorf("after a second check the command ran %d times in all, want 4", n)
	}

	r.Acceptance = []AcceptanceItem{{ID: "A1", Command: mark("fail") + "; false"}, {ID: "A2", Command: "true"},
		{ID: "A3", Command: mark("fail") + "; false"}}
	ev = checkRun(t, w.env, r)
	if ev.Name != model.EventCheckFail || strings.Join(ev.FailingTests, ",") != "acceptance-A1,acceptance-A3" {
		t.Fatalf("%+v, want check_fail of acceptance-A1 and acceptance-A3", ev)
	}
	if !strings.Contains(ev.LogTail, "acceptance A1, A3 failed: ") || !strings.Contains(ev.LogTail, "log acceptance-A1.log") {
		t.Errorf("tail does not name both items and the shared log:\n%s", ev.LogTail)
	}
	if n := runs("fail"); n != 1 {
		t.Errorf("the failing command ran %d times, want 1", n)
	}
}
