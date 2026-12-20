package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/app/toolwire"
	"github.com/andrewrong/foreman/internal/clock"
)

// UseTools wires the central tool version work (D-559): the release watch runs
// off the scheduler tick in toolwire's runner and only records an available
// version; the returned views serve `foreman tools` and the status line.
func (a *App) UseTools(clk clock.Clock, home string, postInstall []string, logf func(string, ...any)) *toolwire.Views {
	d := toolwire.Deps{Clock: clk, Global: a.Stores.Global, Home: home,
		Mise: toolmise.ExecMise{}, Hook: toolmise.ExecRunner{}, PostInstall: postInstall, Logf: logf,
		Note: func(ctx context.Context, text string) error { return a.addMainNote(ctx, clk, text) },
	}
	var views *toolwire.Views
	a.toolRun, views = toolwire.Assemble(d)
	views.Projects = a.toolSources
	return views
}

// toolSources are the mirrors the tool version table reads (D-560): each wired
// project's target branch and each tracking-only project's tracked branch.
func (a *App) toolSources() []toolwire.ProjectSource {
	var out []toolwire.ProjectSource
	for _, p := range a.Projects {
		if p.Mirror == nil {
			continue
		}
		out = append(out, toolwire.SourceOf(p.ProjectID, p.Mirror, p.Mirror.DefaultHead))
	}
	for _, t := range a.Tracked {
		if t.Mirror == nil {
			continue
		}
		out = append(out, toolwire.SourceOf(t.Name, t.Mirror, func(ctx context.Context) (string, error) { return t.Mirror.BranchSHA(ctx, t.Branch) }))
	}
	return out
}

// startTools starts the tool version run in the background; it never blocks the loop.
func (a *App) startTools(ctx context.Context) {
	if a.toolRun != nil {
		a.toolRun.Start(ctx)
	}
}

// waitTools waits for a run in flight; it ends with ctx.
func (a *App) waitTools() {
	if a.toolRun != nil {
		a.toolRun.Wait()
	}
}
