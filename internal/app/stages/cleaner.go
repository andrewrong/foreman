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
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// remoteCleaner is what the cleanup of a dropped requirement needs of GitHub:
// ops.Ops (OP-13, OP-14).
type remoteCleaner interface {
	PRClose(ctx context.Context, call ops.Call, r ops.Repo, n int) error
	RefDelete(ctx context.Context, call ops.Call, r ops.Repo, branch string) error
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
	// Git and KeepDir keep the branch of a dropped bundle: KeepDir is a local
	// bare repository (projects/<project>/dropped.git), never the remote.
	Git     *wsgit.Runner
	KeepDir string
}

// KeepBranch pushes the requirement branch of the session repository at dir
// into KeepDir as dropped/<reqID>, creating KeepDir on first use. A session
// repository without the branch has nothing to keep. It never touches a
// remote: the destination is the local path.
func (c Cleaner) KeepBranch(ctx context.Context, dir, branch, reqID string) error {
	if err := c.insideSessions(dir); err != nil {
		return err
	}
	if c.Git == nil || c.KeepDir == "" {
		return fmt.Errorf("stages: no keep repository to keep %s of %s in", branch, reqID)
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := c.Git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return nil
	}
	if _, err := os.Stat(c.KeepDir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(c.KeepDir, 0o700); err != nil {
			return err
		}
		if _, err := c.Git.Run(ctx, c.KeepDir, "init", "--bare"); err != nil {
			return err
		}
	}
	_, err := c.Git.Run(ctx, dir, "push", "--force", c.KeepDir, "refs/heads/"+branch+":refs/heads/dropped/"+reqID)
	return err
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
