package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/clock"
)

// tickMirrors is the idle refresh of the project mirrors (D-190): each
// ordinary project whose mirror is due is fetched in the background, off the
// loop. Rewarm is untouched: it still runs only after a tick that progressed,
// so an idle daemon compiles nothing.
func (a *App) tickMirrors(ctx context.Context, clk clock.Clock, logf func(string, ...any)) {
	for _, p := range a.Projects {
		if p != nil && p.Mirror != nil {
			a.mirrors.Tick(ctx, clk, p.ProjectID, p.Mirror, logf)
		}
	}
}

// waitMirrors returns when no background fetch is left.
func (a *App) waitMirrors() { a.mirrors.Wait() }
