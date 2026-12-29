package app

import (
	"context"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// eachProject runs one warm step per project and folds the answers into one
// check line (a single project answers as itself).
func (a *App) eachProject(f func(*Project) (recover.Check, bool)) (recover.Check, bool) {
	if len(a.Projects) <= 1 {
		return f(a.Project)
	}
	ok, ran := true, false
	var details []string
	for _, p := range a.Projects {
		c, r := f(p)
		ran = ran || r
		if r || !c.OK {
			ok = ok && c.OK
			details = append(details, p.ProjectID+": "+c.Detail)
		}
	}
	if !ran && ok {
		return recover.Check{Name: warmCheck, OK: true, Detail: "up to date"}, false
	}
	return recover.Check{Name: warmCheck, OK: ok, Detail: strings.Join(details, "; ")}, ran
}

// WarmCache warms the project cache cache/<p>/ of every project (access.yaml
// R0) from the default branch when its head differs from the commit the cache
// was last warmed from. It runs in foremand, outside the sandbox, so the steps
// only download and compile (launch.WarmCache): no project binary is started,
// no go generate. It returns a startup check line; it never fails the daemon.
func (a *App) WarmCache(ctx context.Context, cfg Config) recover.Check {
	c, _ := a.eachProject(func(p *Project) (recover.Check, bool) {
		_ = p.Mirror.Update(ctx) // best effort: offline, the mirror's last head is warmed
		return p.warmIfAdvanced(ctx, cfg)
	})
	return c
}

// Rewarm is the D-088 re-warm trigger of the running daemon: for every
// project it compares the mirror's default branch head, as the stages left it
// (they fetch the mirror themselves; nothing is fetched here), with the commit
// the cache was warmed from and warms again when it moved. ran is false when
// nothing was done: every cache is current, or the very head already failed to
// warm.
func (a *App) Rewarm(ctx context.Context, cfg Config) (c recover.Check, ran bool) {
	return a.eachProject(func(p *Project) (recover.Check, bool) { return p.warmIfAdvanced(ctx, cfg) })
}

// rewarmIdle is the D-315 re-warm of a tick that did not progress: the mirror
// may have moved on its own (background refresh, D-190), and the health check
// waits for the warm-up of the head. A project is warmed only when its head is
// neither warmed nor already failed (readyHead), so a quiet daemon does not
// compile, and a head that failed is not retried until it moves, unless it
// failed by the time limit and its pause is over (D-687).
func (a *App) rewarmIdle(ctx context.Context, cfg Config) (c recover.Check, ran bool) {
	return a.eachProject(func(p *Project) (recover.Check, bool) {
		if sha, ready, err := p.readyHead(ctx); err != nil || ready && !p.retryDue(sha, cfg.Clock) {
			return recover.Check{Name: warmCheck, OK: true}, false
		}
		return p.warmIfAdvanced(ctx, cfg)
	})
}
