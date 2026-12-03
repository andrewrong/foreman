package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:check-rejects-coder-test-edit (D-249): the coder does not change the tests
// the author wrote. A head whose changes since the plan head touch a test file
// fails the check before any command runs, the verdict names the files and the
// way out (an objection); production changes pass, and so does a requirement
// without a plan head.
func TestCheckRejectsCoderTestEdit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": sumTest})
	plan, err := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest + "// loosened\n"})
	r := w.req()
	r.TestsFrom = plan
	ev, err := Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"sum_test.go", "objection"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("log tail %q lacks %q", ev.LogTail, want)
		}
	}
	if strings.Contains(strings.ReplaceAll(ev.LogTail, "sum_test.go", ""), "sum.go") || strings.Contains(ev.LogTail, "[exit") {
		t.Errorf("a production file was listed or a command ran:\n%s", ev.LogTail)
	}

	r.TestsFrom = ""
	if ev, err := Run(ctx, w.env, r); err != nil || ev.Name != model.EventCheckPass {
		t.Errorf("without a plan head: event %+v, %v; want check_pass", ev, err)
	}

	w2 := newWorld(t)
	w2.commit(map[string]string{"sum_test.go": sumTest})
	plan2, _ := w2.git.Line(ctx, w2.sess.Dir, "rev-parse", "HEAD")
	w2.commit(map[string]string{"sum.go": sumGo("a + b")})
	r2 := w2.req()
	r2.TestsFrom = plan2
	if ev, err := Run(ctx, w2.env, r2); err != nil || ev.Name != model.EventCheckPass {
		t.Errorf("production-only change: event %+v, %v; want check_pass", ev, err)
	}
}
