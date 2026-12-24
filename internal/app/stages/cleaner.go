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
