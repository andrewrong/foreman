package ship

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/ops"
)

// Git runs git in Dir through ops.Git (scrubbed environment); Env adds
// variables such as the commit identity.
type Git struct {
	Dir string
	Env []string
}

// Run executes git with args and returns standard output.
func (g Git) Run(ctx context.Context, args ...string) (string, error) {
	return ops.Git(ctx, g.Dir, g.Env, args...)
}

// ConflictError lists the files a merge could not combine, captured before the
// merge was aborted.
type ConflictError struct{ Files []string }

func (e *ConflictError) Error() string {
	return "merge conflict in " + strings.Join(e.Files, ", ")
}

// Merge merges branch into the checked-out branch with a merge commit. On any
// failure the tree is restored to base (merge --abort, reset --hard base);
// conflicting files are read first, while the merge state still exists.
func (g Git) Merge(ctx context.Context, branch, base string) error {
	_, err := g.Run(ctx, "merge", "--no-ff", "--no-edit", branch)
	if err == nil {
		return nil
	}
	out, _ := g.Run(ctx, "diff", "--name-only", "--diff-filter=U")
	var files []string
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		if f != "" {
			files = append(files, f)
		}
	}
	g.Restore(ctx, base)
	if len(files) > 0 {
		return &ConflictError{Files: files}
	}
	return err
}

// Restore abandons a merge in progress and resets the branch to base.
func (g Git) Restore(ctx context.Context, base string) {
	_, _ = g.Run(ctx, "merge", "--abort")
	_, _ = g.Run(ctx, "reset", "--hard", base)
}

var (
	// ErrDrift means the remote branch moved away from base while we worked.
	ErrDrift = errors.New("remote branch moved since the ship started")
	// ErrNotTested means HEAD is not the commit CI tested.
	ErrNotTested = errors.New("HEAD is not the commit CI tested")
)

// Push sends HEAD to remote/branch only when HEAD is the commit CI tested and
// the remote is still at base; the lease makes the second check atomic.
func (g Git) Push(ctx context.Context, remote, branch, base, tested string) error {
	head, err := g.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != tested {
		return fmt.Errorf("%w: HEAD %s, tested %s", ErrNotTested, strings.TrimSpace(head), tested)
	}
	out, err := g.Run(ctx, "ls-remote", remote, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if cur, _, _ := strings.Cut(strings.TrimSpace(out), "\t"); cur != base {
		return fmt.Errorf("%w: remote at %s, expected %s", ErrDrift, cur, base)
	}
	if _, err := g.Run(ctx, "push", "--force-with-lease="+branch+":"+base, remote, "HEAD:refs/heads/"+branch); err != nil {
		return fmt.Errorf("%w: %v", ErrDrift, err)
	}
	return nil
}
