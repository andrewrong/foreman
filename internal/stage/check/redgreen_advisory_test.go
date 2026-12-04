package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// wantWarning asserts the red-green proof failed without failing the check (D-300):
// the event is check_pass and its note carries the verdict under the marker the
// reviewer's context is built from.
func wantWarning(t *testing.T, ev model.Event, err error, wants ...string) {
	t.Helper()
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass with a red-green warning", ev, err)
	}
	if !strings.Contains(ev.Note, RedGreenWarning) {
		t.Fatalf("note %q lacks the %q marker", ev.Note, RedGreenWarning)
	}
	for _, want := range wants {
		if !strings.Contains(ev.Note, want) {
			t.Errorf("note lacks %q:\n%s", want, ev.Note)
		}
	}
}

// test:red-green-no-red-reason-reaches-warning (D-300): the coder's `No-Red:`
// trailer, on any commit of the history, is copied into the warning.
func TestRedGreenNoRedReasonReachesWarning(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commitMsg("test: Sum\n\nNo-Red: Sum already exists, the test pins its contract", map[string]string{"sum_test.go": coveredSumTest})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	wantWarning(t, ev, err, "TestSum", "already passes", "No-Red", "Sum already exists, the test pins its contract")
}

// test:red-green-warning-absent-when-proven (D-300): a sound history leaves the
// note without the marker.
func TestRedGreenWarningAbsentWhenProven(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckPass || strings.Contains(ev.Note, RedGreenWarning) {
		t.Fatalf("event %+v, %v; want a clean check_pass", ev, err)
	}
}

// test:red-green-real-failure-still-blocks (D-300): the proof is advisory, a red
// final head is not. A history with a warning and a failing head is check_fail.
func TestRedGreenRealFailureStillBlocks(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": coveredSumTest}) // green at its commit: a warning
	w.commit(map[string]string{"sum.go": sumGo("a - b")})      // the head breaks Sum
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail from the red head", ev, err)
	}
	if !strings.Contains(strings.Join(ev.FailingTests, " "), "TestSum") {
		t.Errorf("failing tests %v do not name TestSum", ev.FailingTests)
	}
}
