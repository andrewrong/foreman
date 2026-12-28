package review

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:merge-back-refuses-head-off-requirement-branch (D-668): a commit that is
// only on a detached HEAD is neither merged back nor thrown away by the refresh
// of the session repo, after an approving review and after a check alone.
func TestMergeBackRefusesHeadOffRequirementBranch(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.commit("a.txt", "on the branch\n")
	tip := w.mustLine(w.sess.Dir, "rev-parse", "HEAD")
	w.mustLine(w.sess.Dir, "checkout", "-q", "--detach")
	w.commit("b.txt", "off the branch\n")
	head := w.mustLine(w.sess.Dir, "rev-parse", "HEAD")

	req := w.request(approve, true)
	ev, err := Run(ctx, w.env, req)
	if err != nil || ev.Name != model.EventReviewChanges || len(ev.Findings) != 1 {
		t.Fatalf("event %+v err %v, want review_changes with one finding", ev, err)
	}
	for _, s := range []string{tip, head, "git branch -f"} {
		if !strings.Contains(ev.Findings[0].Problem, s) {
			t.Errorf("finding misses %q:\n%s", s, ev.Findings[0].Problem)
		}
	}
	ev, err = MergeOnly(ctx, w.env, *req.MergeBack, model.Event{Name: model.EventCheckPass})
	if err != nil || ev.Name != model.EventCheckFail || ev.Merged != "" || !strings.Contains(ev.LogTail, head) {
		t.Fatalf("event %+v err %v, want check_fail without a merge-back", ev, err)
	}
	if got := w.mustLine(w.sess.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("session HEAD %s, want %s: the session repo was replaced", got, head)
	}
}
