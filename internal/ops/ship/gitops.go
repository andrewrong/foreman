package ship

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/andrewrong/foreman/internal/ops"
)

// Git runs git in Dir through ops.Git (scrubbed environment); Env adds
// variables such as the commit identity. Operator runs git in the operator's
// own environment instead (D-465), used for pushes only.
type Git struct {
	Dir      string
	Env      []string
	Operator bool
}

// Run executes git with args and returns standard output.
func (g Git) Run(ctx context.Context, args ...string) (string, error) {
	if g.Operator {
		return g.runOperator(ctx, args...)
	}
	return ops.Git(ctx, g.Dir, g.Env, args...)
}

// runOperator runs git with the process environment unchanged (plus Env), so
// the operator's global and system config and credential helper apply, as in
// the shell ship (D-465). foreman's own token is never put there.
func (g Git) runOperator(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.Dir
	cmd.Env = append(append(os.Environ(), g.Env...), "GIT_NO_REPLACE_OBJECTS=1") // D-721
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		// Hooks such as pre-push print their verdict on stdout, so a failure
		// reports both streams in full (D-466).
		msg := strings.TrimSpace(stdout.String() + "\n" + stderr.String())
		return stdout.String(), fmt.Errorf("git %s: %v:\n%s", strings.Join(args, " "), err, msg)
	}
	return stdout.String(), nil
}

// asOperator is g in the operator's own environment: the commits ship makes
// carry the operator's configured identity, as the shell ship's do (D-466).
func (g Git) asOperator() Git {
	g.Operator = true
	return g
}

// errHookRefused means the merge itself was clean but a git hook did not let it
// be committed (D-725); the error carries what the hook printed.
var errHookRefused = errors.New("a commit hook refused the merge")

// TryMerge merges branch and, when it fails, leaves the merge state in place
// and returns the conflicting files so the caller may still resolve them. A
// merge left in progress with no such file is errHookRefused.
func (g Git) TryMerge(ctx context.Context, branch string) ([]string, error) {
	_, err := g.asOperator().Run(ctx, "merge", "--no-ff", "--no-edit", branch)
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
	if len(files) == 0 {
		if _, headErr := g.Run(ctx, "rev-parse", "-q", "--verify", "MERGE_HEAD"); headErr == nil {
			return nil, fmt.Errorf("%w: %w", errHookRefused, err)
		}
	}
	return files, err
}

var (
	// ErrNotFastForward means origin dev has commits the tested commit does not
	// contain: someone else pushed first (D-344).
	ErrNotFastForward = errors.New("push is not a fast-forward")
	// ErrNotTested means HEAD is not the commit CI tested.
	ErrNotTested = errors.New("HEAD is not the commit CI tested")
)

// pushRef pushes commit to branch and nothing else: the operator's settings may
// add tags or submodules, which the privacy gate did not scan (D-718).
func (g Git) pushRef(ctx context.Context, remote, commit, branch string, flags ...string) error {
	args := append([]string{"push", "--no-follow-tags", "--recurse-submodules=no"}, flags...)
	_, err := g.Run(ctx, append(args, remote, commit+":refs/heads/"+branch)...)
	return err
}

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
	if err := g.pushRef(ctx, remote, tested, branch); err != nil {
		if strings.Contains(err.Error(), "non-fast-forward") || strings.Contains(err.Error(), "fetch first") || strings.Contains(err.Error(), "rejected") {
			return fmt.Errorf("%w: %v", ErrNotFastForward, err)
		}
		return err
	}
	return nil
}
