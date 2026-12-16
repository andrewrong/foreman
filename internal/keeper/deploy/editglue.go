package deploy

import (
	"context"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// editor is the keeper's config-edit runner (D-377) over its current wiring.
func (k *Keeper) editor() *configedit.Editor {
	return &configedit.Editor{Home: k.Home, Clock: k.Clock, Owner: k.Owner, Notify: func(format string, a ...any) { k.notify(format, a...) },
		Services: k.Services, CheckServices: k.CheckServices,
		RestartKeep: func(ctx context.Context, s *services.Service) configedit.Result {
			return editResult(k.Dep.RestartKeep(ctx, s))
		},
		Restart: func(ctx context.Context, s *services.Service) { k.Dep.Restart(ctx, s) }, Docker: k.Dep.Docker}
}

func editResult(r Result) configedit.Result {
	return configedit.Result{Service: r.Service, Status: r.Result, OK: r.Result == ResultOK, Draining: r.Result == ResultDraining, Detail: r.Detail}
}

// processEdits hands the poll to the editor; it reports whether services.toml
// changed.
func (k *Keeper) processEdits(ctx context.Context, rs []Result) bool {
	out := make([]configedit.Result, 0, len(rs))
	for _, r := range rs {
		out = append(out, editResult(r))
	}
	return k.editor().Process(ctx, out)
}
