package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:acceptance-command-not-found-names-spec-problem (D-309): an acceptance
// command that exits 127 because its own program is missing from the check PATH
// says so in the finding, so the handoff reads as a spec or environment
// problem, not a code failure.
func TestAcceptanceCommandNotFoundNamesSpecProblem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	r := w.req()
	r.Acceptance = []AcceptanceItem{{ID: "A5", Command: "nosuchprog-zz tests -k error_100_backoff"}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A5" {
		t.Fatalf("%+v, want check_fail acceptance-A5", ev)
	}
	for _, want := range []string{"nosuchprog-zz", "acceptance command itself", "not on the check PATH", "not a code failure"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("tail lacks %q:\n%s", want, ev.LogTail)
		}
	}
	// An ordinary failing command gets no such note.
	r.Acceptance = []AcceptanceItem{{ID: "A6", Command: "sh -c 'exit 3'"}}
	ev, _ = Run(context.Background(), w.env, r)
	if ev.Name != model.EventCheckFail || strings.Contains(ev.LogTail, "acceptance command itself") {
		t.Errorf("exit 3 got the missing-program note: %+v", ev)
	}
}
