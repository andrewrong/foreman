package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// check:forbidden-paths (D-063, D-436): with no project list, a head touching
// .github/workflows is not forbidden (the owner approves it before merge, G-05);
// a project's own forbidden glob still fails the check before L0 runs.
func TestForbiddenPaths(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	testkit.Mkdir(t, filepath.Join(w.sess.Dir, ".github", "workflows"))
	w.commit(map[string]string{".github/workflows/ci.yml": "name: ci\n"})
	if ev, err := Run(ctx, w.env, w.req()); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v, want check_pass for a workflow change", ev, err)
	}

	w.env.Forbidden = []string{".github/**"}
	r := w.req()
	// An L0 command that cannot start would give infra: check_fail proves the
	// forbidden-paths check ran first.
	r.Commands = [][]string{{filepath.Join(w.root, "no-such-binary")}}
	ev, err := Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v err %v, want check_fail", ev, err)
	}
	if len(ev.FailingTests) != 1 || ev.FailingTests[0] != "forbidden-paths" ||
		!strings.Contains(ev.LogTail, ".github/workflows/ci.yml") {
		t.Errorf("failing tests %q, log tail %q", ev.FailingTests, ev.LogTail)
	}
}
