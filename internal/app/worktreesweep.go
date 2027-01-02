package app

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/ops"
)

// worktreeSweepLimit bounds one sweep of all configured repositories.
const worktreeSweepLimit = 10 * time.Minute

// startWorktreeSweep sweeps the stale worktrees of the configured repositories
// when the interval is up (D-450), in the background so a walk over big
// checkouts never stalls the loop; at most one runs at a time. Off without
// repos; a zero interval or idle window is off too, since an idle window of 0
// would call every worktree stale.
func (a *App) startWorktreeSweep(ctx context.Context, cfg Config, out io.Writer) {
	w := cfg.WorktreeSweep
	if len(w.Repos) == 0 || w.Interval.D() <= 0 || w.Idle.D() <= 0 {
		return
	}
	now := cfg.Clock.Now()
	if now.UnixNano() < a.sweepNext.Load() || !a.sweepBusy.CompareAndSwap(false, true) {
		return
	}
	a.sweepNext.Store(now.Add(w.Interval.D()).UnixNano())
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.sweepBusy.Store(false)
		for _, repo := range w.Repos {
			var buf bytes.Buffer
			err := ops.SweepWorktrees(ctx, ops.SweepOptions{Repo: repo, Idle: w.Idle.D(), Apply: true, Clk: cfg.Clock}, &buf)
			for _, l := range strings.Split(buf.String(), "\n") {
				// What changed, failed or holds unfinished work (D-734); "keep" is the normal case.
				if strings.HasPrefix(l, "removed ") || strings.Contains(l, "(dirty, ") || strings.Contains(l, "(error:") {
					a.say(out, "worktree sweep: "+l, "repo", repo)
				}
			}
			if err != nil && ctx.Err() == nil {
				a.say(out, "worktree sweep "+repo+": "+err.Error(), "repo", repo, "error", err.Error())
			}
		}
	}()
}
