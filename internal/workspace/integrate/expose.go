package integrate

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// BaseRef is the ref inside a session repo that SessionBase points at: the
// commit the step has to be rebased onto (D-150).
const BaseRef = "refs/foreman/base"

// DefaultRef is the ref inside a session repo that SessionDefault points at.
const DefaultRef = "refs/foreman/default"

// SessionDefault puts the default branch as the last SyncFromMirror saw it
// into the session repo as DefaultRef and returns its sha. It is the target
// when the conflict is with the default branch (check, merge): BaseRef is the
// requirement branch there, which a session head may already equal, so
// bringing it in changes nothing. The coder merges DefaultRef into its branch
// (a merge keeps the Step-Head ancestry the merge-back squash starts from and
// never rewrites a published head, D-154).
func (d *Dir) SessionDefault(ctx context.Context, sessionRepo string) (string, error) {
	if !filepath.IsAbs(sessionRepo) {
		return "", fmt.Errorf("integrate: session repo path must be absolute: %q", sessionRepo)
	}
	gd := filepath.Join(sessionRepo, ".git")
	if _, err := d.r.Run(ctx, "", "--git-dir", gd, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags",
		"--no-recurse-submodules", "--", d.Path, "+"+d.mirrorBase()+":"+DefaultRef); err != nil {
		return "", err
	}
	return d.r.Line(ctx, "", "--git-dir", gd, "rev-parse", "--verify", "--end-of-options", DefaultRef+"^{commit}")
}

// DefaultConflictTail is the text a coder gets for a real conflict with the
// default branch (check and merge). The first line is the owner-visible
// reason: the failure signature reads the line of a log that names the failure
// (decide.FailureDetail), so no later line may carry a word that does
// (fail, error, must, cannot, ...).
func DefaultConflictTail(files []string) string {
	return "Real content conflict with the default branch in: " + strings.Join(files, ", ") + "\n" +
		"The default branch as it is now is in your repository as the ref " + DefaultRef + "; there is no remote, so fetching is not possible.\n" +
		"Run: git merge " + DefaultRef + "\n" +
		"Resolve the conflicts so that both sides' intent is kept, commit the merge (do not rebase: that rewrites history), and make sure the checks still pass."
}

// SessionBase puts the commit a conflicting step must be rebased onto into
// the session repo as BaseRef and returns its sha. The target is the
// requirement branch as the integration directory has it: the default branch
// as just fetched from the mirror, plus the steps already merged back. A
// session repo has no remote and cannot read the mirror's refs, so without
// this the coder can neither see the new base nor rebase onto it. Git is
// never run with the session repo as cwd (D-056): --git-dir with the
// integration directory as the fetch source path.
func (d *Dir) SessionBase(ctx context.Context, sessionRepo, reqID string) (string, error) {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(sessionRepo) {
		return "", fmt.Errorf("integrate: session repo path must be absolute: %q", sessionRepo)
	}
	if err := d.ensureBranch(ctx, branch); err != nil {
		return "", err
	}
	gd := filepath.Join(sessionRepo, ".git")
	if _, err := d.r.Run(ctx, "", "--git-dir", gd, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags",
		"--no-recurse-submodules", "--", d.Path, "+refs/heads/"+branch+":"+BaseRef); err != nil {
		return "", err
	}
	return d.r.Line(ctx, "", "--git-dir", gd, "rev-parse", "--verify", "--end-of-options", BaseRef+"^{commit}")
}
