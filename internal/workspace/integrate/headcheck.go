package integrate

import (
	"context"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/privguard"
)

type mergeCheckKey struct{}

// CheckHead runs the push guard over what merging head would publish (D-740):
// commits made outside foreman are on that head and no push ever showed them.
func (d *Dir) CheckHead(ctx context.Context, reqID, head string) error {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return err
	}
	err = d.guardHead(context.WithValue(ctx, mergeCheckKey{}, true), branch, head)
	var refused *privguard.Refusal
	if errors.As(err, &refused) {
		if _, rerr := d.r.Run(ctx, d.Path, "update-ref", refusedRefPrefix+branch, head); rerr != nil {
			return rerr
		}
	}
	return err
}

// MergeCheck reports whether the guard is asked before a merge, not a push.
func MergeCheck(ctx context.Context) bool {
	merge, _ := ctx.Value(mergeCheckKey{}).(bool)
	return merge
}

// guardHead runs the guard over what head of branch adds to the default branch.
func (d *Dir) guardHead(ctx context.Context, branch, head string) error {
	d.mu.Lock()
	g := d.guard
	d.mu.Unlock()
	if g == nil {
		return ErrNoPushGuard
	}
	base, err := d.MergeBase(ctx, head)
	if err != nil {
		return fmt.Errorf("integrate: push guard range: %w", err)
	}
	return g(context.WithValue(ctx, pushBranchKey{}, branch), d.Path, base, head)
}
