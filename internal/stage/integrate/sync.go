package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
)

// syncBranch merges the default branch into the requirement branch when it
// is behind, before the push (D-154). It is a merge, never a rebase or a force
// push, so a branch that is already on GitHub stays a fast-forward. A real
// conflict is l1_fail with the files and the base ref in the session repo
// (D-150), which becomes a fix step for the coder.
func syncBranch(ctx context.Context, env Env, r Request) (string, *model.Event, error) {
	if err := env.Mirror.Update(ctx); err != nil {
		return "", nil, fmt.Errorf("integrate: update mirror: %w", err)
	}
	if err := env.Integ.SyncFromMirror(ctx); err != nil {
		return "", nil, fmt.Errorf("integrate: sync from mirror: %w", err)
	}
	tip, err := env.Integ.SyncBranch(ctx, r.ReqID)
	var ce *wsintegrate.ConflictError
	if !errors.As(err, &ce) {
		return tip, nil, err
	}
	if r.SessionRepo != "" {
		if _, err := env.Integ.SessionBase(ctx, r.SessionRepo, r.ReqID); err != nil {
			return "", nil, fmt.Errorf("integrate: base ref for the session: %w", err)
		}
	}
	head, err := env.Integ.BranchSHA(ctx, r.ReqID)
	if err != nil {
		return "", nil, err
	}
	files := strings.Join(ce.Files, ", ")
	return "", &model.Event{Name: model.EventL1Fail, PR: r.PR, Head: head, FailingTests: []string{"base-merge conflict"},
		LogTail: "Real content conflict: the requirement branch does not merge with the default branch, which moved on.\n" +
			"Conflicting files: " + files + "\n" +
			"The current target is in your repository as the ref " + wsintegrate.BaseRef + ". There is no remote and you cannot fetch.\n" +
			"Run: git rebase " + wsintegrate.BaseRef + "\n" +
			"Resolve the conflicts so that both sides' intent is kept, finish the rebase, and make sure the checks still pass."}, nil
}
