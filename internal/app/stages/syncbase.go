package stages

import (
	"context"
	"errors"

	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// SyncBase brings the default branch into the coder's session repo before a
// coder round starts (D-413): a prerequisite of the requirement may have merged
// while it was held, and a session repo cut earlier would show the coder the
// repository without it. The default branch is merged into the requirement
// branch (never a rebase: a pushed branch stays a fast-forward) and the session
// repo is re-cloned from the result, the way a merge-back does.
//
// A session repo is left alone when it already holds the default branch, and
// when it holds commits that are not merged back yet (a repair round: they would
// be lost; the base merge before the check, D-154, carries main in). A real
// conflict is returned as *integrate.ConflictError with the default branch put
// into the session repo as refs/foreman/default for the coder to merge.
func (w Workspace) SyncBase(ctx context.Context, reqID, sessionRepo, branch string) error {
	if err := w.Mirror.Update(ctx); err != nil {
		return err
	}
	if err := w.Integ.SyncFromMirror(ctx); err != nil {
		return err
	}
	head, err := w.Integ.FetchFromSession(ctx, sessionRepo, branch, integrate.StepRefPrefix+"sync/"+reqID)
	if err != nil {
		return err
	}
	if behind, err := w.Integ.BehindBase(ctx, head); err != nil || !behind {
		return err
	}
	tip, err := w.Integ.SyncBranch(ctx, reqID)
	var ce *integrate.ConflictError
	if errors.As(err, &ce) {
		if _, serr := w.Integ.SessionDefault(ctx, sessionRepo); serr != nil {
			return errors.Join(err, serr)
		}
		return err
	}
	if err != nil {
		return err
	}
	if ok, err := w.Integ.Contains(ctx, tip, head); err != nil || !ok {
		return err // the session has commits the branch lacks: keep them
	}
	if err := w.Mirror.ImportBranch(ctx, w.Integ.Path, branch); err != nil {
		return err
	}
	_, err = w.Mirror.Refresh(ctx, sessionRepo, session.Spec{ReqID: reqID, BaseBranch: branch, DefaultBranch: w.Integ.Default, Identity: w.Ident})
	return err
}
