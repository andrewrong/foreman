package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// remoteRefPrefix is where AdoptRemote keeps the fetched remote branch.
const remoteRefPrefix = StepRefPrefix + "remote/"

func (d *Dir) mirrorBase() string { return "refs/remotes/mirror/" + d.Default }

// BehindBase reports whether head lacks commits of the default branch as the
// last SyncFromMirror saw it. It is a local check; it never asks GitHub.
func (d *Dir) BehindBase(ctx context.Context, head string) (bool, error) {
	_, err := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", d.mirrorBase(), head)
	var ge *git.Error
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &ge) && ge.ExitCode == 1:
		return true, nil
	}
	return false, err
}

// ErrDiverged: the remote requirement branch does not contain the local tip,
// so the branch was changed outside foreman (D-151).
var ErrDiverged = errors.New("integrate: remote branch diverged from the local tip")

// AdoptRemote fetches the requirement branch from the real remote (GitHub's
// update-branch added a merge commit there) and fast-forwards the local
// branch to it, so that a later push is still a fast-forward. It returns the
// remote tip (the local tip when that is ahead of the remote, unpushed work). A
// remote branch with different commits but the same tree as the local tip (two
// equivalent base merges) is adopted too (D-333). A remote branch that
// diverges in content is an error (ErrDiverged): foremand never rewinds its
// own work.
func (d *Dir) AdoptRemote(ctx context.Context, reqID string) (string, error) {
	tip, _, err := d.adopt(ctx, reqID)
	return tip, err
}

// adopt is AdoptRemote with the remote tip it fetched.
func (d *Dir) adopt(ctx context.Context, reqID string) (adopted, remote string, err error) {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return "", "", err
	}
	ref := remoteRefPrefix + branch
	fr, err := d.authRunner(ctx) // a private origin rejects an unauthenticated fetch
	if err != nil {
		return "", "", err
	}
	if _, err := fr.Run(ctx, d.Path, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--no-recurse-submodules",
		"origin", "+refs/heads/"+branch+":"+ref); err != nil {
		return "", "", d.scrub(err)
	}
	d.maintain(ctx)
	tip, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", "", err
	}
	local, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return "", "", err
	}
	if local == tip {
		return tip, tip, nil
	}
	if rewritten, err := d.adoptRewrite(ctx, branch, local, tip); err != nil || rewritten {
		return tip, tip, err
	}
	if _, err := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", local, tip); err != nil {
		if _, aerr := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", tip, local); aerr == nil { // unpushed local work
			return local, tip, nil
		}
		if same, terr := d.sameTree(ctx, local, tip); terr == nil && same { // two equivalent base merges: no work is lost
			if _, err := d.r.Run(ctx, d.Path, "update-ref", "refs/heads/"+branch, tip, local); err != nil {
				return "", "", err
			}
			return tip, tip, nil
		}
		return "", "", fmt.Errorf("integrate: remote %s (%s) does not contain the local tip %s: %w: %w", branch, tip, local, ErrDiverged, err)
	}
	if _, err := d.r.Run(ctx, d.Path, "update-ref", "refs/heads/"+branch, tip, local); err != nil {
		return "", "", err
	}
	return tip, tip, nil
}

// AdoptPushed is AdoptRemote for a local tip known to be on the remote: a
// remote behind it lost commits there, which is ErrDiverged too (D-741).
func (d *Dir) AdoptPushed(ctx context.Context, reqID string) (string, error) {
	tip, remote, err := d.adopt(ctx, reqID)
	if err == nil && remote != tip {
		return "", fmt.Errorf("integrate: remote %s went back to %s from %s: %w", reqID, remote, tip, ErrDiverged)
	}
	return tip, err
}

// refusedRefPrefix keeps the head of a branch the merge gate refused (D-741):
// only a rewrite of the branch clears that, so one that no longer holds the head
// replaces the local branch.
const refusedRefPrefix = StepRefPrefix + "refused/"

func (d *Dir) adoptRewrite(ctx context.Context, branch, local, tip string) (bool, error) {
	ref := refusedRefPrefix + branch
	refused, err := d.r.Line(ctx, d.Path, "for-each-ref", "--format=%(objectname)", ref)
	if err != nil || refused == "" {
		return false, err
	}
	if has, err := d.Contains(ctx, tip, refused); err != nil || has {
		return false, err
	}
	if _, err := d.r.Run(ctx, d.Path, "update-ref", "refs/heads/"+branch, tip, local); err != nil {
		return false, err
	}
	_, err = d.r.Run(ctx, d.Path, "update-ref", "-d", ref)
	return true, err
}

// Tree is the git tree of commit rev: what a suite pass is recorded for (D-731).
func (d *Dir) Tree(ctx context.Context, rev string) (string, error) {
	return d.r.Line(ctx, d.Path, "rev-parse", "--verify", rev+"^{tree}")
}

// sameTree reports whether two commits have the identical tree.
func (d *Dir) sameTree(ctx context.Context, a, b string) (bool, error) {
	ta, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", a+"^{tree}")
	if err != nil {
		return false, err
	}
	tb, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", b+"^{tree}")
	return err == nil && ta == tb, err
}

// Contains reports whether commit b contains commit a (git merge-base
// --is-ancestor a b). A commit missing from the local object store is an
// error, not "no": the caller decides what an unknown answer means.
func (d *Dir) Contains(ctx context.Context, b, a string) (bool, error) {
	_, err := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", a, b)
	var ge *git.Error
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ge) && ge.ExitCode == 1:
		return false, nil
	}
	return false, err
}

// MergedCoversOurs reports whether a pull request a person merged at head
// merged holds all of foreman's work: merged equals, or contains, the head
// foreman recorded (known) or the local tip of the requirement branch. An
// object missing locally counts as "not shown", so the caller asks the owner.
func (d *Dir) MergedCoversOurs(ctx context.Context, reqID, known, merged string) bool {
	ours := []string{known}
	if reqID != "" {
		if tip, err := d.BranchSHA(ctx, reqID); err == nil {
			ours = append(ours, tip)
		}
	}
	for _, o := range ours {
		if o == "" {
			continue
		}
		if o == merged {
			return true
		}
		if ok, err := d.Contains(ctx, merged, o); err == nil && ok {
			return true
		}
	}
	return false
}

// MergeBase is the commit of the default branch that head branched from.
func (d *Dir) MergeBase(ctx context.Context, head string) (string, error) {
	return d.r.Line(ctx, d.Path, "merge-base", d.mirrorBase(), head)
}

// PRFiles lists the files head changes against the default branch (diff from
// the merge base to head, D-063 "real diff"), sorted.
func (d *Dir) PRFiles(ctx context.Context, head string) ([]string, error) {
	mb, err := d.r.Line(ctx, d.Path, "merge-base", d.mirrorBase(), head)
	if err != nil {
		return nil, err
	}
	return d.diffNames(ctx, mb, head)
}

// BaseFilesSince lists the files the default branch changed since the point
// where reviewed branched off it (ACR-02: base changes since last_reviewed_sha).
func (d *Dir) BaseFilesSince(ctx context.Context, reviewed string) ([]string, error) {
	fork, err := d.r.Line(ctx, d.Path, "merge-base", d.mirrorBase(), reviewed)
	if err != nil {
		return nil, err
	}
	return d.diffNames(ctx, fork, d.mirrorBase())
}

// FilesBetween lists the files whose content differs between two commits of the
// integration directory, sorted (the net change, not every commit's).
func (d *Dir) FilesBetween(ctx context.Context, from, to string) ([]string, error) {
	return d.diffNames(ctx, from, to)
}

func (d *Dir) diffNames(ctx context.Context, from, to string) ([]string, error) {
	out, err := d.r.Run(ctx, d.Path, "diff", "--name-only", "-z", from, to)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Split(out, "\x00") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}
