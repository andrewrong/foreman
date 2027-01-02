package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

var (
	// ErrPushTargetIsDefault: the push target equals the default branch (D-050).
	ErrPushTargetIsDefault = errors.New("integrate: push target is the default branch")
	// ErrPushHalted: a previous push changed the default branch; all pushes of
	// this project stop until the owner resolves H6.
	ErrPushHalted = errors.New("integrate: pushes halted after default branch changed")
	// ErrNoPushGuard: no PushGuard is set. Nothing is pushed without one
	// (D-126 1).
	ErrNoPushGuard = errors.New("integrate: no push guard set, nothing is pushed")
)

// GuardError is a push the guard stopped: nothing was sent to the remote, so
// no answer of GitHub is in Err (D-738).
type GuardError struct{ Err error }

func (e *GuardError) Error() string { return e.Err.Error() }
func (e *GuardError) Unwrap() error { return e.Err }

// PushGuard inspects what a push would publish: dir is the integration
// checkout and base..head the commits it would send. A non-nil error refuses
// the push; Push returns it as a *GuardError so that the caller can tell a
// refusal from a failure to check, and both from a refused push.
type PushGuard func(ctx context.Context, dir, base, head string) error

type pushBranchKey struct{}

// PushBranch is the branch whose push a PushGuard is inspecting.
func PushBranch(ctx context.Context) string {
	b, _ := ctx.Value(pushBranchKey{}).(string)
	return b
}

// UsePushGuard sets the guard every Push runs before it sends anything.
func (d *Dir) UsePushGuard(g PushGuard) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.guard = g
}

// DefaultBranchMovedError is returned when ls-remote shows the default branch
// sha differs before and after a push. The caller raises H6.
type DefaultBranchMovedError struct{ Branch, Before, After string }

func (e *DefaultBranchMovedError) Error() string {
	return fmt.Sprintf("integrate: default branch %s moved during push: %q -> %q", e.Branch, e.Before, e.After)
}

// Halted reports whether pushes were halted by a default-branch change.
func (d *Dir) Halted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.halted
}

// Push pushes the requirement branch with the single explicit refspec
// HEAD:refs/heads/foreman/<req id> (never forced, never the default branch),
// then asserts with ls-remote that the default branch sha is unchanged.
func (d *Dir) Push(ctx context.Context, reqID string) error {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return err
	}
	if branch == d.Default {
		return ErrPushTargetIsDefault
	}
	if d.Halted() {
		return ErrPushHalted
	}
	if _, err := d.r.Run(ctx, d.Path, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("integrate: requirement branch %s not present: %w", branch, err)
	}
	if _, err := d.r.Run(ctx, d.Path, "checkout", "--quiet", "--force", branch); err != nil {
		return err
	}
	if err := d.runGuard(ctx, branch); err != nil {
		return &GuardError{Err: err}
	}
	pr, err := d.authRunner(ctx)
	if err != nil {
		return err
	}
	before, err := d.remoteDefaultSHA(ctx, pr)
	if err != nil {
		return d.scrub(err)
	}
	// Exactly this ref, whatever the settings say: the guard scanned no other (D-718).
	if _, err := pr.Run(ctx, d.Path, "push", "--no-follow-tags", "--recurse-submodules=no", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return d.scrub(err)
	}
	after, err := d.remoteDefaultSHA(ctx, pr)
	if err != nil {
		return d.scrub(err)
	}
	if before != after {
		d.mu.Lock()
		d.halted = true
		s := d.store
		d.mu.Unlock()
		moved := &DefaultBranchMovedError{Branch: d.Default, Before: before, After: after}
		if s != nil {
			if err := s.SaveHalt(ctx, HaltInfo{Branch: d.Default, Before: before, After: after}); err != nil {
				return errors.Join(moved, fmt.Errorf("integrate: persist push halt: %w", err))
			}
		}
		return moved
	}
	return nil
}

// remoteDefaultSHA returns the remote's default branch sha ("" if absent).
func (d *Dir) remoteDefaultSHA(ctx context.Context, r *git.Runner) (string, error) {
	out, err := r.Line(ctx, d.Path, "ls-remote", "origin", "refs/heads/"+d.Default)
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return "", nil
	}
	return f[0], nil
}

// runGuard shows the guard the commits between the merge base with the default
// branch and the tip of the requirement branch. Without a guard, or when the
// range cannot be determined, the push is refused.
func (d *Dir) runGuard(ctx context.Context, branch string) error {
	d.mu.Lock()
	g := d.guard
	d.mu.Unlock()
	if g == nil {
		return ErrNoPushGuard
	}
	head, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return err
	}
	base, err := d.MergeBase(ctx, head)
	if err != nil {
		return fmt.Errorf("integrate: push guard range: %w", err)
	}
	return g(context.WithValue(ctx, pushBranchKey{}, branch), d.Path, base, head)
}
