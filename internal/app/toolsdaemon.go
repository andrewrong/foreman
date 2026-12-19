package app

import (
	"context"
	"slices"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/app/toolwire"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// UseTools wires the central tool version work (D-537): the release watch and
// the follow planner run off the scheduler tick in toolwire's runner; the
// returned views serve `foreman tools` and the status line. n is nil when
// notify is off.
func (a *App) UseTools(clk clock.Clock, home string, postInstall []string, n *notifyRun) *toolwire.Views {
	d := toolwire.Deps{Clock: clk, Global: a.Stores.Global, Work: a.Stores.Work, Home: home,
		Mise: toolmise.ExecMise{}, Hook: toolmise.ExecRunner{}, PostInstall: postInstall,
		Projects: func() []string {
			var names []string
			for _, p := range a.Projects {
				names = append(names, p.ProjectID)
			}
			return names
		},
		ReadMise: func(ctx context.Context, project string) ([]byte, bool, error) {
			i := slices.IndexFunc(a.Projects, func(p *Project) bool { return p.ProjectID == project })
			if i < 0 {
				return nil, false, nil
			}
			return toolwire.ReadMise(ctx, a.Projects[i].Mirror)
		},
		Submit: a.Sched.Drafts().SubmitProgram,
		Note:   func(ctx context.Context, text string) error { return a.addMainNote(ctx, clk, text) },
	}
	if n != nil {
		d.Send = func(ctx context.Context, q ask.Ask) error {
			text, labels, err := q.CheckedTexts(n.check)
			if err == nil {
				err = delivered(n.tg.SendAsk(ctx, q, text, labels))
			}
			return err
		}
	}
	var views *toolwire.Views
	a.toolRun, views = toolwire.Assemble(d)
	return views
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
