package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/app/volume"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/procid"
)

// wireVolume builds the volume-loss monitor (D-542): it watches the home and
// every project checkout, saves evidence outside the volume, holds dispatch
// while access is denied and leaves one main-window note when it does not heal.
func (a *App) wireVolume(cfg Config) {
	logf := failure.LogfOr(cfg.Logf)
	dir := filepath.Join(os.TempDir(), "foreman-volume-evidence")
	if h, err := os.UserHomeDir(); err == nil {
		dir = filepath.Join(h, "Library", "Logs", "foreman-volume-evidence")
	}
	ev := &volume.Evidence{Dir: dir, Clock: cfg.Clock, Procs: procid.Executables, Logf: logf}
	a.volume = &volume.Monitor{
		Clock: cfg.Clock, Logf: logf, Evidence: ev.Collect,
		Paths: func() []string {
			paths := []string{cfg.Home}
			for _, p := range cfg.projectConfigs() {
				paths = append(paths, p.RepoPath)
			}
			return paths
		},
		// The error goes back: the monitor retries while the loss lasts.
		Note: func(ctx context.Context, text string) error {
			if a.Stores == nil || a.Stores.Work == nil {
				return nil
			}
			return a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
				return state.AddMainNote(ctx, tx, "foreman", text, "", "", 2000, cfg.Clock.Now().UTC().Format(time.RFC3339Nano))
			})
		},
	}
}
