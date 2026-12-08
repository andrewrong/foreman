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
	files, err := g.TryMerge(ctx, branch)
	if err == nil {
		return nil
	}
	g.Restore(ctx, base)
	if len(files) > 0 {
		return &ConflictError{Files: files}
	}
	return err
}

// TryMerge merges branch and, when it fails, leaves the merge state in place
// and returns the conflicting files so the caller may still resolve them.
func (g Git) TryMerge(ctx context.Context, branch string) ([]string, error) {
	_, err := g.Run(ctx, "merge", "--no-ff", "--no-edit", branch)
	if err == nil {
		return nil, nil
	}
	out, _ := g.Run(ctx, "diff", "--name-only", "--diff-filter=U")
	var files []string
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, err
}

// Restore abandons a merge in progress and resets the branch to base.
func (g Git) Restore(ctx context.Context, base string) {
	_, _ = g.Run(ctx, "merge", "--abort")
	_, _ = g.Run(ctx, "reset", "--hard", base)
}

var (
	// ErrNotFastForward means origin dev has commits the tested commit does not
	// contain: someone else pushed first (D-344).
	ErrNotFastForward = errors.New("push is not a fast-forward")
	// ErrNotTested means HEAD is not the commit CI tested.
	ErrNotTested = errors.New("HEAD is not the commit CI tested")
)

// Push sends HEAD to remote/branch only when HEAD is the commit CI tested. It is
// a plain fast-forward push: never forced, never leased, so a remote that moved
// is refused with ErrNotFastForward and keeps the other commit (D-344).
func (g Git) Push(ctx context.Context, remote, branch, tested string) error {
	head, err := g.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != tested {
		return fmt.Errorf("%w: HEAD %s, tested %s", ErrNotTested, strings.TrimSpace(head), tested)
	}
	if _, err := g.Run(ctx, "push", remote, tested+":refs/heads/"+branch); err != nil {
		if strings.Contains(err.Error(), "non-fast-forward") || strings.Contains(err.Error(), "fetch first") || strings.Contains(err.Error(), "rejected") {
			return fmt.Errorf("%w: %v", ErrNotFastForward, err)
		}
		return err
	}
	return nil
}
