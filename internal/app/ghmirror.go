package app

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/mirror"
)

// ghMirrorLimit bounds one pass over every served repository.
const ghMirrorLimit = 10 * time.Minute

// StartGHMirror (exported for the end-to-end tests) copies the served projects' pull requests into work.db for the
// web console (D-494). It runs in the background so GitHub never stalls the
// loop; at most one pass runs at a time. The mirror keeps its own 5 minute
// schedule per repository, so calling it on every tick costs only a table read.
// Tracking-only projects are not in a.Projects and are not mirrored.
func (a *App) StartGHMirror(ctx context.Context, cfg Config) {
	if !a.ghBusy.CompareAndSwap(false, true) {
		return
	}
	force := a.ghForce.Swap(false) // a sync-now request (D-506) is taken by the pass it starts
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.ghBusy.Store(false)
		var targets []mirror.Target
		for _, p := range a.Projects {
			if a.Onboard.Served(p.ProjectID) {
				targets = append(targets, mirror.Target{Project: p.ProjectID, Repo: p.Repo})
			}
		}
		m := mirror.Mirror{DB: a.Stores.Work, Ops: a.Ops, Clock: cfg.Clock, Force: force}
		clock.Bounded(ctx, cfg.Clock, ghMirrorLimit, func(c context.Context) {
			_ = a.Ops.EnsureFresh(c) // a stale GraphQL reading would gate every read as unmeasured
			m.Sync(c, targets)
		})
	}()
}
