package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:acceptance-executed-in-check (D-055, D-238): after L0 passes the check
// stage runs each verify=command item in the sandboxed checkout. A failing item
// fails the check as "acceptance-<id>" with the command's tail and exit code;
// once it passes the check passes and the run note records the item.
func TestAcceptanceExecutedInCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	r := w.req()
	r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "test -f done.txt"}}

	ev, err := Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail for the unmet item", ev, err)
	}
	if len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A1" {
		t.Errorf("failing tests %v", ev.FailingTests)
	}
	for _, want := range []string{"acceptance A1 failed", "test -f done.txt", "[acceptance exit 1]"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("tail lacks %q:\n%s", want, ev.LogTail)
		}
	}

	w.commit(map[string]string{"done.txt": "x\n"})
	ev, err = Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckPass || !strings.Contains(ev.Note, "A1 pass (exit 0)") {
		t.Fatalf("event %+v, %v; want check_pass noting A1", ev, err)
	}
}
