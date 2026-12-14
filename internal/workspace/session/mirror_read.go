package session

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// Reading the default branch of the mirror without a checkout (onboarding,
// D-135): its head, its tracked files and one blob.

// DefaultHead is the commit of the mirror's target branch (D-205; the default
// branch unless target_branch is set).
func (m *Mirror) DefaultHead(ctx context.Context) (string, error) {
	branch, err := m.TargetBranch(ctx)
	if err != nil {
		return "", err
	}
	return m.BranchSHA(ctx, branch)
}

// WorkBranch is the branch a project works on: tracked when it is set (a
// tracking-only project's tracked_branch), else the default branch.
func (m *Mirror) WorkBranch(ctx context.Context, tracked string) (string, error) {
	if tracked != "" {
		return tracked, nil
	}
	return m.TargetBranch(ctx)
}

// TreeFiles lists the files of commit sha (slash-separated, repository-relative).
func (m *Mirror) TreeFiles(ctx context.Context, sha string) ([]string, error) {
	out, err := m.r.Run(ctx, m.Dir, "ls-tree", "-r", "--name-only", "-z", "--end-of-options", sha)
	if err != nil {
		return nil, fmt.Errorf("session: list files of %.8s: %w", sha, err)
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// MergesSince counts the merge commits on the first-parent line of
// refs/heads/<branch> that came after the newest commit touching path, or all
// of them when no commit ever touched it (D-143: how far a document lags the
// merges that should have updated it).
func (m *Mirror) MergesSince(ctx context.Context, branch, path string) (int, error) {
	if err := git.ValidateName(branch); err != nil {
		return 0, err
	}
	ref := "refs/heads/" + branch
	last, err := m.r.Line(ctx, m.Dir, "log", "--first-parent", "-n", "1", "--format=%H", "--end-of-options", ref, "--", path)
	if err != nil {
		return 0, err
	}
	rng := ref
	if last != "" {
		rng = last + ".." + ref
	}
	out, err := m.r.Run(ctx, m.Dir, "log", "--first-parent", "--merges", "--format=%H", "--end-of-options", rng)
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(out)), nil
}

// Blob returns the content of path at commit sha.
func (m *Mirror) Blob(ctx context.Context, sha, path string) (string, error) {
	return m.r.Run(ctx, m.Dir, "cat-file", "blob", sha+":"+path)
}

// Contains reports whether commit holds ancestor in its history (ancestor is
// commit itself too). A commit the mirror does not have answers false: it has
// not been fetched yet, which is not an error (D-416).
func (m *Mirror) Contains(ctx context.Context, ancestor, commit string) (bool, error) {
	_, err := m.r.Run(ctx, m.Dir, "merge-base", "--is-ancestor", "--end-of-options", ancestor, commit)
	var ge *git.Error
	if errors.As(err, &ge) {
		return false, nil // exit 1: not an ancestor; 128: an unknown commit
	}
	return err == nil, err
}

// ChangedFiles lists the files head changed against its merge base with base
// (git diff base...head), slash-separated and repository-relative (D-427).
func (m *Mirror) ChangedFiles(ctx context.Context, base, head string) ([]string, error) {
	out, err := m.r.Run(ctx, m.Dir, "diff", "--name-only", "-z", base+"..."+head, "--")
	if err != nil {
		return nil, fmt.Errorf("session: files changed by %.8s: %w", head, err)
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// WorkflowFiles reads the .yml/.yaml files of .github/workflows at the head of
// the target branch, by repository path (D-435: the draft check of CI names).
func (m *Mirror) WorkflowFiles(ctx context.Context) (map[string]string, error) {
	head, err := m.DefaultHead(ctx)
	if err != nil {
		return nil, err
	}
	files, err := m.TreeFiles(ctx, head)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		if ext := strings.ToLower(path.Ext(f)); path.Dir(f) != ".github/workflows" || (ext != ".yml" && ext != ".yaml") {
			continue
		}
		text, err := m.Blob(ctx, head, f)
		if err != nil {
			return nil, err
		}
		out[f] = text
	}
	return out, nil
}
