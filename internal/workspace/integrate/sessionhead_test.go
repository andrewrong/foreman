package integrate

import (
	"context"
	"errors"
	"testing"
)

// test:fetch-from-session-refuses-head-off-branch (D-668): the one place every
// stage takes a session's code from hands over the branch only when it holds
// all of HEAD's commits.
func TestFetchFromSessionRefusesHeadOffBranch(t *testing.T) {
	w := newWorld(t, "main")
	ctx := context.Background()
	branch, ref := w.sess.Branch, StepRefPrefix+"steps/s1"
	line := func(args ...string) string { return must(w.r.Line(ctx, w.sess.Dir, args...)) }
	w.commitOnBranch(branch, branch, map[string]string{"one.txt": "1\n"}, "work")
	tip := line("rev-parse", "HEAD")
	take := func(want string) {
		t.Helper()
		if got, err := w.integ.FetchFromSession(ctx, w.sess.Dir, branch, ref); err != nil || got != want {
			t.Fatalf("fetch = %s, %v, want %s", got, err, want)
		}
	}
	refuse := func(on, head, branchTip string) {
		t.Helper()
		_, err := w.integ.FetchFromSession(ctx, w.sess.Dir, branch, ref)
		var he *HeadError
		if !errors.As(err, &he) || *he != (HeadError{Branch: branch, On: on, Head: head, Tip: branchTip}) {
			t.Fatalf("fetch error = %#v (%v), want on %q head %s tip %s", he, err, on, head, branchTip)
		}
	}
	take(tip)
	line("checkout", "-q", "--detach") // detached at the branch's commit: nothing is lost
	take(tip)
	line("checkout", "-q", "--detach", "HEAD^") // behind it, as for a red-green replay
	take(tip)
	line("checkout", "-q", "--detach", tip)
	w.commitOnBranch("side", tip, map[string]string{"two.txt": "2\n"}, "off the branch")
	head := line("rev-parse", "HEAD")
	refuse("side", head, tip)
	line("checkout", "-q", "--detach")
	refuse("", head, tip)
	line("branch", "-q", "-D", branch)
	refuse("", head, "")
	line("branch", "-f", branch, "HEAD")
	line("switch", "-q", branch)
	take(head)
}
