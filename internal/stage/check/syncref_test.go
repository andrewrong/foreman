package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:check-conflict-ref-is-default-tip (D-154, D-197): the ref the coder is
// told to bring in is the default branch as it is now (it used to be the
// session branch's own head, so following the instruction changed nothing),
// and following the instruction literally resolves the conflict: the next
// check passes on a head that contains the default branch.
func TestCheckConflictRefIsDefaultTip(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"shared.txt": "base\n"})
	ctx := context.Background()
	w.commit(map[string]string{"shared.txt": "step edit\n"})
	w.moveMain(map[string]string{"shared.txt": "main edit\n"})
	r := w.req()
	r.Commands = [][]string{{"test", "-f", "shared.txt"}}
	ev, err := Run(ctx, w.withMirror(), r)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	mainTip, err := w.git.Line(ctx, filepath.Join(w.root, "remote.git"), "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	gd := filepath.Join(w.sess.Dir, ".git")
	got, err := w.git.Line(ctx, "", "--git-dir", gd, "rev-parse", "--verify", "refs/foreman/default")
	if err != nil || got != mainTip {
		t.Fatalf("refs/foreman/default = %q, %v; want the default branch tip %s", got, err, mainTip)
	}
	if !strings.Contains(ev.LogTail, "git merge refs/foreman/default") {
		t.Errorf("instruction lacks the merge command:\n%s", ev.LogTail)
	}
	// The coder follows the instruction literally.
	if _, err := w.git.Run(ctx, w.sess.Dir, "merge", "--no-edit", "refs/foreman/default"); err == nil {
		t.Fatal("merge of the default tip did not conflict")
	}
	w.commit(map[string]string{"shared.txt": "both\n"})
	if ev, err = Run(ctx, w.withMirror(), r); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("after the merge: %+v, %v; want check_pass", ev, err)
	}
}
