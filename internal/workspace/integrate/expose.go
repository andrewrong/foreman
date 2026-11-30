package integrate

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// BaseRef is the ref inside a session repo that SessionBase points at: the
// commit the step has to be rebased onto (D-150).
const BaseRef = "refs/foreman/base"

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
