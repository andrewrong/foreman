package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/cikit"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// buildCIKit makes the CI coverage kit (D-192). Its notifications go through
// a.ciSend, which AttachCIKit sets once notification is wired; until then (and
// with notification off) they are dropped.
func (a *App) buildCIKit(cfg Config) {
	a.CIKit = &cikit.Kit{DB: a.Stores.Global, Clock: cfg.Clock,
		Notify: func(ctx context.Context, text string) error {
			if a.ciSend == nil {
				return nil
			}
			return a.ciSend(ctx, text)
		},
		Quiet: func() bool { return a.ciQuiet != nil && a.ciQuiet() },
	}
}

// AttachCIKit connects the kit to the owner's chat (nil n: notification off).
func (a *App) AttachCIKit(n *notifywire.Channel) {
	if n == nil {
		return
	}
	a.SetCIKitNotify(n.SendText, func() bool { return n.Quiet(a.CIKit.Clock.Now()) })
}

// SetCIKitNotify sets where the kit's messages go and when it must stay quiet
// (quiet may be nil). The daemon uses the owner's chat; tests use a recorder.
func (a *App) SetCIKitNotify(send func(ctx context.Context, text string) error, quiet func() bool) {
	a.ciSend, a.ciQuiet = send, quiet
}

// ciSource is one project as the kit reads it: the live [[ci]] rows and the
// workflow files of the default branch.
func (a *App) ciSource(cfg Config, name string, repo ops.Repo, m *session.Mirror) (cikit.Source, bool) {
	if a.CIKit == nil || cfg.CILive == nil {
		return cikit.Source{}, false
	}
	call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: name, Role: "foreman"}}
	return cikit.Source{Project: name, Cfg: cfg.CILive(name), Profiles: cfg.Profiles,
		Workflows: func(ctx context.Context) (map[string]string, error) {
			branch, err := m.TargetBranch(ctx)
			if err != nil {
				return nil, err
			}
			return a.Ops.WorkflowsRead(ctx, call, repo, branch)
		}}, true
}

// tickCIKit runs the kit once per scheduler round for every served project:
// the hourly read, the daily reminder and the inventory-change notice. A
// failure is logged and never stops the loop.
func (a *App) tickCIKit(ctx context.Context, cfg Config) {
	for _, p := range a.Projects {
		if !a.Onboard.Served(p.ProjectID) {
			continue
		}
		s, ok := a.ciSource(cfg, p.ProjectID, p.Repo, p.Mirror)
		if !ok {
			return
		}
		if err := a.CIKit.Tick(ctx, s); err != nil && a.log != nil {
			a.log.Warn("ci kit: " + p.ProjectID + ": " + err.Error())
		}
	}
}

// ciObserve is Integrate.CIObs: the first CI result of a requirement.
func (a *App) ciObserve(cfg Config, p *Project) func(ctx context.Context, req string, ev model.Event) {
	return func(ctx context.Context, req string, ev model.Event) {
		s, ok := a.ciSource(cfg, p.ProjectID, p.Repo, p.Mirror)
		if !ok {
			return
		}
		if err := a.CIKit.Observe(ctx, s, req, ev); err != nil && a.log != nil {
			a.log.Warn("ci kit: observe: " + err.Error())
		}
	}
}
