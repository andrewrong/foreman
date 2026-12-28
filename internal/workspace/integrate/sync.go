package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// MergeBaseInto returns a commit that contains both head and the default
// branch as the last SyncFromMirror saw it (D-154). A head that already
// contains the default branch is returned unchanged. Otherwise the default
// branch is merged into head with git merge-tree, which touches neither the
// working tree nor any ref: head is the first parent of the new merge commit,
// so nothing already published is rewritten (foreman never force-pushes). A
// real content conflict is a *ConflictError naming the files; nothing is
// created then.
func (d *Dir) MergeBaseInto(ctx context.Context, head, label string) (string, error) {
	behind, err := d.BehindBase(ctx, head)
	if err != nil || !behind {
		return head, err
	}
	base, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", d.mirrorBase()+"^{commit}")
	if err != nil {
		return "", err
	}
	tree, err := d.mergeTree(ctx, "", head, base)
	if err != nil {
		return "", err
	}
	msg := "Merge " + d.Default + " into " + label
	return d.r.Line(ctx, d.Path, "commit-tree", tree, "-p", head, "-p", base, "-m", msg)
}

// mergeTree is the tree of merging commits a and b with git's own strategy,
// from base, or with an empty base from git's own choice (a virtual base when
// they have several merge bases). It touches
// neither the working tree nor any ref. A real content conflict is a
// *ConflictError naming the files.
func (d *Dir) mergeTree(ctx context.Context, base, a, b string) (string, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages"}
	if base != "" {
		args = append(args, "--merge-base="+base)
	}
	out, err := d.r.Run(ctx, d.Path, append(args, a, b)...)
	var ge *git.Error
	switch {
	case errors.As(err, &ge) && ge.ExitCode == 1: // conflicts: the tree id, then the conflicted paths
		lines := strings.Fields(out)
		if len(lines) > 1 {
			lines = lines[1:]
		}
		return "", &ConflictError{Files: lines}
	case err != nil:
		return "", err
	}
	tree := strings.TrimSpace(out)
	if tree == "" {
		return "", fmt.Errorf("integrate: merge-tree printed no tree")
	}
	return tree, nil
}

// SyncBranch brings the requirement branch up to the default branch by
// merging the default branch into it (never a rebase, so a branch that was
// already pushed stays a fast-forward). It returns the branch tip. A real
// conflict is a *ConflictError and leaves the branch alone.
func (d *Dir) SyncBranch(ctx context.Context, reqID string) (string, error) {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return "", err
	}
	if err := d.ensureBranch(ctx, branch); err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	tip, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	merged, err := d.MergeBaseInto(ctx, tip, branch)
	if err != nil || merged == tip {
		return tip, err
	}
	if _, err := d.r.Run(ctx, d.Path, "update-ref", ref, merged, tip); err != nil {
		return "", err
	}
	return merged, nil
}
