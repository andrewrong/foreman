package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// remoteCleaner is what the cleanup of a dropped requirement needs of GitHub:
// ops.Ops (OP-13, OP-14).
type remoteCleaner interface {
	PRClose(ctx context.Context, call ops.Call, r ops.Repo, n int) error
	RefDelete(ctx context.Context, call ops.Call, r ops.Repo, branch string) error
}

// projectCleaner is lifecycle.Cleaner over the forge and the session
// repositories of one project (reconciler: a dropped requirement with a
// session repo, a pull request or a remote branch, D-110). A resource that is
// already gone counts as cleaned.
type projectCleaner struct {
	ops     remoteCleaner
	project string
	repo    ops.Repo
}

func (c projectCleaner) call(reqID string) ops.Call {
	return ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: c.project, RequirementID: reqID, Role: "foreman"}}
}

func (c projectCleaner) RemoveSessionRepo(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return session.Remove(dir)
}

// PRClose: GitHub answers a close of a closed pull request with success; a
// pull request that does not exist is done.
func (c projectCleaner) PRClose(ctx context.Context, reqID string, number int) error {
	err := c.ops.PRClose(ctx, c.call(reqID), c.repo, number)
	var nf client.NotFound
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// RefDelete: deleting a branch that is not there is 422 "Reference does not
// exist" (404 when the repository is gone).
func (c projectCleaner) RefDelete(ctx context.Context, reqID, branch string) error {
	err := c.ops.RefDelete(ctx, c.call(reqID), c.repo, branch)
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
