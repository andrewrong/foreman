package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// refreshToolReport recomputes the project's report of tools its mise.toml does
// not declare (D-383) from the toolchain files and commands at the default
// branch head sha. It runs when the daemon starts and whenever the head moves,
// so a changed mise.toml or lockfile is reflected before the next Run (whose
// mise toolchain is computed from the same head, D-085); a head that was already
// computed costs nothing.
func (a *Project) refreshToolReport(ctx context.Context, cfg Config, sha string) {
	if cfg.ToolReport == nil || a.toolSHA.Load() == sha {
		return
	}
	files, err := a.Mirror.TreeFiles(ctx, sha)
	if err != nil {
		return
	}
	tree := policy.ToolTree{Files: files, Read: func(p string) (string, error) { return a.Mirror.Blob(ctx, sha, p) }}
	cfg.ToolReport.Refresh(a.ProjectID, tree, a.toolCommands(cfg))
	a.toolSHA.Store(sha)
}

// toolCommands are the commands the project runs: its l0, the language l0
// overrides and its [[ci]] rows.
func (a *Project) toolCommands(cfg Config) [][]string {
	var cmds [][]string
	for _, pc := range cfg.projectConfigs() {
		if pc.Name == a.ProjectID {
			cmds = append(cmds, pc.L0...)
			for _, o := range pc.Profile {
				if o.L0 != nil {
					cmds = append(cmds, *o.L0...)
				}
				if o.Full != nil {
					cmds = append(cmds, *o.Full...)
				}
			}
		}
	}
	if cfg.CILive != nil {
		for _, c := range cfg.CILive(a.ProjectID).CI {
			if len(c.L0) > 0 {
				cmds = append(cmds, c.L0)
			}
		}
	}
	return cmds
}
