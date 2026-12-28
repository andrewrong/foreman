package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// reqRefs are the places the directory keeps refs of one requirement: its
// branch, what push left as the remote's copy, and the fetched step, sync,
// remote and HEAD refs. for-each-ref matches them by whole path components, so
// R-p-1 does not take R-p-10 along.
func reqRefs(reqID, branch string) []string {
	out := []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch, remoteRefPrefix + branch}
	for _, ns := range []string{"steps/", "sync/", "head/steps/", "head/sync/"} {
		out = append(out, StepRefPrefix+ns+reqID)
	}
	return out
}

// DropRefs removes the refs of a finished requirement (D-670). A merged one
// (cancelled false) loses all of them. A cancelled one keeps what is found
// nowhere else: a ref goes only when merging it into the target branch, into
// the head pushed to its pull request (hadPR; GitHub keeps that as
// refs/pull/N/head) or, for the other refs, into its kept branch would change
// nothing. A failed delete is returned and a later call finishes the rest.
func (d *Dir) DropRefs(ctx context.Context, reqID string, cancelled, hadPR bool) error {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return err
	}
	out, err := d.r.Run(ctx, d.Path, append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, reqRefs(reqID, branch)...)...)
	if err != nil {
		return err
	}
	var refs [][]string
	sha := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			sha[f[0]] = f[1]
			if f[0] == "refs/heads/"+branch {
				refs = append([][]string{f}, refs...) // judged first: the others may rest on it
			} else {
				refs = append(refs, f)
			}
		}
	}
	var elsewhere []string
	if cancelled {
		elsewhere = []string{d.mirrorBase()}
		if pushed := sha["refs/remotes/origin/"+branch]; hadPR && pushed != "" {
			elsewhere = append(elsewhere, pushed)
		}
	}
	var failed []error
	for _, f := range refs {
		ref, tip := f[0], f[1]
		if cancelled {
			held, err := d.heldBy(ctx, tip, elsewhere)
			if err != nil {
				return err
			}
			if !held {
				if ref == "refs/heads/"+branch {
					elsewhere = append(elsewhere, tip)
				}
				continue
			}
		}
		if _, err := d.r.Run(ctx, d.Path, "update-ref", "--no-deref", "-d", ref, tip); err != nil {
			failed = append(failed, fmt.Errorf("integrate: delete %s: %w", ref, err))
		}
	}
	return errors.Join(failed...)
}

// heldBy reports whether one of the commits already holds everything commit tip
// would add: merging tip into it gives its own tree. A conflict counts as no.
func (d *Dir) heldBy(ctx context.Context, tip string, commits []string) (bool, error) {
	for _, c := range commits {
		tree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", c+"^{tree}")
		if err != nil {
			return false, err
		}
		merged, err := d.r.Run(ctx, d.Path, "merge-tree", "--write-tree", "--no-messages", c, tip)
		var ge *git.Error
		if errors.As(err, &ge) && ge.ExitCode == 1 {
			continue
		}
		if err != nil {
			return false, err
		}
		if first, _, _ := strings.Cut(merged, "\n"); strings.TrimSpace(first) == tree {
			return true, nil
		}
	}
	return false, nil
}
