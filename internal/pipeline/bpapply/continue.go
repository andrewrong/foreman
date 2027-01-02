package bpapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
)

// Continue is `foreman continue` of a handed_off requirement (D-223 4, D-243):
// when the owner fixed the branch by hand the requirement goes back to checking
// (B97); when the head did not move foreman starts a fresh repair round (B101).
func (b *Blueprint) Continue(ctx context.Context, reqID string) (string, error) {
	if err := b.checkFlow(ctx, reqID); err != nil {
		return "", err
	}
	head, err := b.continueHead(ctx, reqID)
	if err != nil {
		return "", err
	}
	out, err := b.ApplyWith(ctx, reqID, blueprint.Event{Name: "owner_continue", Head: head}, func(tx *sql.Tx) error { // D-441: --reason lands with the transition
		_, e := tx.ExecContext(ctx, `UPDATE requirements SET guidance = ?1, guidance_at = ?2 WHERE id = ?3 AND ?1 <> ''`, guidanceOf(ctx), b.Clock.Now().UTC().Format(TimeLayout), reqID)
		return e
	})
	switch {
	case errors.Is(err, blueprint.ErrNotApplicable):
		return "", fmt.Errorf("%s 现在不能 continue：只有已转人工接手或在等 CI 额度的需求可以（%w）", reqID, ErrNotHandedOff)
	case err != nil:
		return "", err
	}
	if out.RowID == "B120" { // D-684 6
		return fmt.Sprintf("已继续 %s：马上重跑 CI；如果额度还没恢复，会继续等", reqID), nil
	}
	if out.RowID == "B135" { // D-741
		return fmt.Sprintf("已继续 %s：取改写后的分支重跑 CI 与门禁，不派 coder", reqID), nil
	}
	if out.RowID == "B101" { // D-243: the branch did not move, foreman retries by itself
		return fmt.Sprintf("已重试 %s：分支没有前进，修复轮重新计数，coder 会带着上次的失败原因再修一轮", reqID), nil
	}
	if out.RowID == "B102" { // D-291: the coder never produced an accepted result, so a coder runs again
		return fmt.Sprintf("已继续 %s：回到 coding，重新派 coder 会话（接着上次的会话，带着上次停下的原因）；修复轮不清零", reqID), nil
	}
	return fmt.Sprintf("已继续 %s：回到 %s，重新走 check、review、CI（修复轮不清零，再失败直接转人工）", reqID, out.To), nil
}

func (b *Blueprint) head(ctx context.Context, reqID string) (string, error) {
	if b.Head == nil {
		return "", errors.New("the branch head cannot be read here")
	}
	return b.Head(ctx, reqID)
}

// continueHead is the head an owner_continue carries (D-318). The hand-off
// recorded the head its event reported: the remote's PR head for a CI failure
// (it can be a merge-main commit integrate pushed and the session repository
// never saw), the session repository's branch head for a check or review
// failure. The branch is unchanged when either source still shows the recorded
// head; only a head neither shows is a human's push. Neither readable, or no
// match, gives the session head (or the remote's when that is all there is).
func (b *Blueprint) continueHead(ctx context.Context, reqID string) (string, error) {
	local, lerr := b.head(ctx, reqID)
	var handoff, repo string
	if lerr == nil || b.RemoteHead != nil {
		err := b.DB.Read(ctx, func(tx *sql.Tx) error {
			m, e := fx.Load(ctx, tx, reqID)
			handoff = m.HandoffHead
			if e == nil {
				e = tx.QueryRowContext(ctx, `SELECT COALESCE(session_repo, '') FROM requirements WHERE id = ?`, reqID).Scan(&repo)
			}
			return e
		})
		if err != nil {
			return "", err
		}
	}
	if lerr == nil && local == handoff {
		return local, nil
	}
	if b.RemoteHead != nil {
		if remote, rerr := b.RemoteHead(ctx, reqID); rerr == nil && remote != "" && (remote == handoff || lerr != nil) {
			return remote, nil
		}
	}
	// Handed off before any coder run (D-368): there is no branch anybody could
	// have moved, so the continue carries no head and the work is dispatched anew.
	if lerr != nil && handoff == "" && repo == "" && b.RemoteHead != nil {
		return "", nil
	}
	return local, lerr
}

// grantHead is the head an owner_grant approves (D-624, amends D-318). The merge
// step compares the grant with the PR head on the remote, which after
// update-branch is a merge-main commit the session repository never saw, so the
// remote head is recorded; the session head is the fallback when the remote's
// is unknown (not wired, unreadable or empty).
func (b *Blueprint) grantHead(ctx context.Context, reqID string) (string, error) {
	if b.RemoteHead != nil {
		if remote, err := b.RemoteHead(ctx, reqID); err == nil && remote != "" {
			return remote, nil
		}
	}
	return b.head(ctx, reqID)
}
