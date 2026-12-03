package integrate

import (
	"context"
	"errors"
	"fmt"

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
		if err != nil {
			return tip, nil, err
		}
		return migrationClash(ctx, env, r, tip)
	}
	if r.SessionRepo != "" {
		// The default tip, not the requirement branch tip: the coder starts from
		// the latter, so rebasing onto it is a no-op (D-197).
		if _, err := env.Integ.SessionDefault(ctx, r.SessionRepo); err != nil {
			return "", nil, fmt.Errorf("integrate: default ref for the session: %w", err)
		}
	}
	head, err := env.Integ.BranchSHA(ctx, r.ReqID)
	if err != nil {
		return "", nil, err
	}
	return "", &model.Event{Name: model.EventL1Fail, PR: r.PR, Head: head, FailingTests: []string{"base-merge conflict"},
		LogTail: wsintegrate.DefaultConflictTail(ce.Files)}, nil
}
