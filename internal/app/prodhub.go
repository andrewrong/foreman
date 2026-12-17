package app

import (
	"context"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/prod/audit"
	"github.com/andrewrong/foreman/internal/prod/tools"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/secrets"
)

// prodLeakKind is the notify_queue kind of a leak notice (D-335 PR-13). It is
// not a pushed kind, so the owner sees it in foreman status only (D-290).
const prodLeakKind = "prod_leak"

// ProdHooks wires the production broker (D-335) to the stores of the App.
// project resolves a project name to its current settings.
func (a *App) ProdHooks(cfg Config, project func(string) (*schema.Project, bool)) *server.ProdHooks {
	b := tools.New(tools.Deps{
		Project: project,
		Health:  func(name string) map[string]string { return prodHealth(cfg, project, name) },
		Keeper:  func(name string) []tools.KeeperLog { return prodKeeperLogs(cfg, project, name) },
		Audit:   audit.New(a.Stores.Work),
		Clock:   cfg.Clock,
		Notice: func(ctx context.Context, subject, text string) error {
			_, err := a.Engine.QueueOwnerNotice(ctx, a.Stores.Work, prodLeakKind, subject, text)
			return err
		},
		Secrets:     secrets.Checker{},
		Own:         cfg.OwnSecrets(),
		Exec:        cfg.DockerExec,
		BrowserPath: cfg.BrowserPath, BrowserCache: cfg.BrowserCache,
	})
	return &server.ProdHooks{Do: func(ctx context.Context, r server.ProdRequest) (string, error) {
		return b.Do(ctx, tools.Request{
			Project: r.Project, Tool: r.Tool, Target: r.Target, Stmt: r.Stmt, Path: r.Path, ToFile: r.ToFile, Since: r.Since,
			Grep: r.Grep, Tail: r.Tail, Width: r.Width, Run: r.Run, As: r.As,
		})
	}}
}

// SessionPolicy is the sandbox policy inputs of model sessions and L0 (D-335
// PR-11 denies the secret directories in it).
func SessionPolicy(cfg Config, integDir, mirrorDir, defaultBranch string) policy.Inputs {
	return sessionPolicy(cfg, integDir, mirrorDir, defaultBranch)
}

// prodHealth maps the service names of a project to health URLs from the
// keeper's services.toml: the services whose repo is the project's repo.
func prodHealth(cfg Config, project func(string) (*schema.Project, bool), name string) map[string]string {
	p, ok := project(name)
	if !ok {
		return nil
	}
	all, err := services.Load(cfg.Home, filepath.Join(cfg.Home, "config", "services.toml"))
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, s := range all {
		if s.Repo == p.GitHubRepo && s.Health != "" {
			out[s.Name] = s.Health
		}
	}
	return out
}

// prodKeeperLogs gives the log targets of the keeper services of a project (the
// ones whose repo is the project's repo); for the keeper pseudo-project, of
// every service, external ones included (D-473). A host or external service
// logs to <dir>/logs/<name>.log; a docker service has no file; an install
// service has no process and so no log.
func prodKeeperLogs(cfg Config, project func(string) (*schema.Project, bool), name string) []tools.KeeperLog {
	p, known := project(name)
	if !known && name != tools.KeeperProject {
		return nil
	}
	all, err := services.Load(cfg.Home, filepath.Join(cfg.Home, "config", "services.toml"))
	if err != nil {
		return nil
	}
	var out []tools.KeeperLog
	for _, s := range all {
		if known && (p.GitHubRepo == "" || s.Repo != p.GitHubRepo) || s.IsInstall() {
			continue
		}
		out = append(out, tools.KeeperLog{Name: s.Name, Path: supervise.Spec{Name: s.Name, Dir: s.Dir}.LogPath(), Docker: s.Way == "docker"})
	}
	return out
}

// prodSockets is the one set of per-session prod sockets of the App (D-337).
func (a *App) ProdSockets() *server.ProdSockets {
	if a.prodSocks == nil {
		a.prodSocks = server.NewProdSockets(nil)
	}
	return a.prodSocks
}

// UseProdHooks lets the per-session sockets serve h; call it once the daemon
// has its configuration. Sessions started before have no prod socket.
func (a *App) UseProdHooks(h *server.ProdHooks) { a.ProdSockets().Use(h) }
