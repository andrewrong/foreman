package check

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// syncBase makes the head L0 runs on contain the default branch as it is now
// (D-154). A session branch keeps the base it was cut from, so a toolchain
// declared in mise.toml after that, or a file other requirements changed, is
// missing from the checkout and L0 fails for a reason that is not the step's
// code. With a Mirror the program updates the mirror and merges the default
// branch into the head (git merge-tree: no worktree, no ref, the session repo
// is not touched; the merge commit lives only in the integration directory).
// A clean merge returns the merged head and L0 goes on without a model. A real
// content conflict is check_fail carrying the files and the D-150 base ref in
// the session repo, so that the coder resolves it; without a Mirror (tests)
// the head is used as it is.
func syncBase(ctx context.Context, env Env, r Request, head string) (string, *model.Event, error) {
	if env.Mirror == nil {
		return head, nil, nil
	}
	if err := env.Mirror.Update(ctx); err != nil {
		return "", nil, fmt.Errorf("check: update mirror: %w", err)
	}
	if err := env.Integ.SyncFromMirror(ctx); err != nil {
		return "", nil, fmt.Errorf("check: sync from mirror: %w", err)
	}
	merged, err := env.Integ.MergeBaseInto(ctx, head, "step "+r.StepID)
	var ce *integrate.ConflictError
	if !errors.As(err, &ce) {
		return merged, nil, err
	}
	reqID := strings.TrimPrefix(r.SessionBranch, "foreman/")
	if _, err := env.Integ.SessionBase(ctx, r.SessionRepo, reqID); err != nil {
		return "", nil, fmt.Errorf("check: base ref for the session: %w", err)
	}
	files := strings.Join(ce.Files, ", ")
	return "", &model.Event{Name: model.EventCheckFail, Head: head, FailingTests: []string{"base-merge conflict"},
		Detail: "real content conflict with the default branch in: " + files,
		LogTail: "Real content conflict: this step's changes do not merge with the default branch, which moved on after your session branch was cut.\n" +
			"Conflicting files: " + files + "\n" +
			"The current target is in your repository as the ref " + integrate.BaseRef + ". There is no remote and you cannot fetch.\n" +
			"Run: git rebase " + integrate.BaseRef + "\n" +
			"Resolve the conflicts so that both sides' intent is kept, finish the rebase, and make sure the checks still pass."}, nil
}
