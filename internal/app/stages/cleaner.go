package stages

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// remoteCleaner is what the cleanup of a dropped requirement needs of GitHub:
// ops.Ops (OP-13, OP-14).
type remoteCleaner interface {
	PRClose(ctx context.Context, call ops.Call, r ops.Repo, n int) error
	RefDelete(ctx context.Context, call ops.Call, r ops.Repo, branch string) error
	PRGet(ctx context.Context, call ops.Call, r ops.Repo, n int) (ops.PR, error)
}

// Cleaner is bpapply.Cleaner over the forge and the session
// repositories of one project (reconciler: a dropped requirement with a
// session repo, a pull request or a remote branch, D-110). A resource that is
// already gone counts as cleaned.
type Cleaner struct {
	Ops     remoteCleaner
	Project string
	Repo    ops.Repo
	// SessionsDir is projects/<project>/sessions: the only place a session
	// repository may be removed from (D-179).
	SessionsDir string
	// CacheDir is the project's cache master: the venvs kept there for a
	// requirement go with its session repo (D-592). Empty: none are removed.
	CacheDir string
	// Integ and Mirror are the project's integration directory and mirror, where
	// the refs of a finished requirement are removed (D-670). Nil: none are.
	Integ  *integrate.Dir
	Mirror *session.Mirror
}

func (c Cleaner) call(reqID string) ops.Call {
	return ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: c.Project, RequirementID: reqID, Role: "foreman"}}
}

func (c Cleaner) insideSessions(dir string) error {
	if c.SessionsDir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("stages: session repo %q: no sessions directory to check against", dir)
	}
	rel, err := filepath.Rel(filepath.Clean(c.SessionsDir), filepath.Clean(dir))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("stages: session repo %q is outside %s", dir, c.SessionsDir)
	}
	return nil
}

// RemoveSessionRepo deletes the session repository at dir. It refuses a dir
// that is not strictly inside SessionsDir (the path comes from the database),
// and session.Remove refuses one that is not a git working repo.
func (c Cleaner) RemoveSessionRepo(dir string) error {
	if err := c.insideSessions(dir); err != nil {
		return err
	}
	if c.CacheDir != "" {
		launch.RemoveRequirementVenvs(c.CacheDir, dir)
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return session.Remove(dir)
}

// PRClose: GitHub answers a close of a closed pull request with success; a
// pull request that does not exist is done.
func (c Cleaner) PRClose(ctx context.Context, reqID string, number int) error {
	err := c.Ops.PRClose(ctx, c.call(reqID), c.Repo, number)
	var nf client.NotFound
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// RefDelete: deleting a branch that is not there is 422 "Reference does not
// exist" (404 when the repository is gone).
func (c Cleaner) RefDelete(ctx context.Context, reqID, branch string) error {
	err := c.Ops.RefDelete(ctx, c.call(reqID), c.Repo, branch)
	var nf client.NotFound
	var un client.Unprocessable
	switch {
	case errors.As(err, &nf):
		return nil
	case errors.As(err, &un) && strings.Contains(strings.ToLower(un.Message), "does not exist"):
		return nil
	}
	return err
}

// SweepRefs removes what a finished requirement left behind (D-670): first its
// remote branch when what that holds is merged, then its refs in the
// integration directory (a cancelled one keeps unique content, DropRefs).
func (c Cleaner) SweepRefs(ctx context.Context, reqID string, cancelled bool, pr int) error {
	if c.Integ == nil || c.Mirror == nil {
		return nil
	}
	if err := c.sweepRemote(ctx, reqID, cancelled, pr); err != nil {
		return err
	}
	return c.Integ.DropRefs(ctx, reqID, cancelled, pr > 0)
}

// sweepRemote deletes foreman/<reqID> on the remote when its tip, asked of the
// remote now, is on the target branch or is the head GitHub merged for the
// requirement's pull request; a squash merge leaves only the latter. Commits
// pushed afterwards fail both, so the branch stays. The mirror says which
// branches to ask about, so a requirement without one costs no network.
func (c Cleaner) sweepRemote(ctx context.Context, reqID string, cancelled bool, pr int) error {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return err
	}
	if _, err := c.Mirror.BranchSHA(ctx, branch); err != nil {
		return nil
	}
	tip, err := c.Mirror.RemoteHead(ctx, branch)
	var ge *git.Error
	if errors.As(err, &ge) && ge.ExitCode == 2 { // ls-remote --exit-code: no such branch
		return nil
	}
	if err != nil {
		return err
	}
	target, err := c.Mirror.TargetBranch(ctx)
	if err != nil {
		return err
	}
	onTarget, err := c.Integ.Contains(ctx, "refs/remotes/mirror/"+target, tip)
	merged := err == nil && onTarget // a tip not fetched here counts as not shown
	if !merged && !cancelled && pr > 0 {
		p, err := c.Ops.PRGet(ctx, c.call(reqID), c.Repo, pr)
		if err != nil {
			return err
		}
		merged = p.Merged && p.Head.Ref == branch && p.Head.SHA == tip
	}
	if !merged {
		return nil
	}
	return c.RefDelete(ctx, reqID, branch)
}
