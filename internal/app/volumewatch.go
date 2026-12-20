package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/spec/model"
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
	ev := &failure.VolumeEvidence{Dir: dir, Clock: cfg.Clock, Procs: procid.Executables, Logf: logf}
	a.volume = &failure.Volume{
		Clock: cfg.Clock, Logf: logf, Evidence: ev.Collect,
		Paths: func() []string {
			paths := []string{cfg.Home}
			for _, p := range cfg.projectConfigs() {
				paths = append(paths, p.RepoPath)
			}
			return paths
		},
		Note: func(ctx context.Context, text string) {
			if a.Stores == nil || a.Stores.Work == nil {
				return
			}
			err := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
				return state.AddMainNote(ctx, tx, "foreman", text, "", "", 2000, cfg.Clock.Now().UTC().Format(time.RFC3339Nano))
			})
			if err != nil {
				logf("volume note not saved: %v", err)
			}
		},
	}
}

// refusedPath finds an absolute path on a line of a session's stream that
// also says "operation not permitted" (what the session could not open).
var refusedPath = regexp.MustCompile(`(?i)(/[^\s"'\\:]+)[^\n]*operation not permitted|operation not permitted[^\n]*?(/[^\s"'\\:]+)`)

// volumeEnd is RunWatch.VolumeEnd: a session that ended on a refusal is only
// volume loss when the daemon itself, outside the sandbox, is denied too.
func (a *App) volumeEnd(ctx context.Context, runDir string) (string, bool) {
	tail, _, _ := model.SessionTail(runDir)
	if !strings.Contains(strings.ToLower(tail), "operation not permitted") {
		return "", false
	}
	var path string
	if m := refusedPath.FindAllStringSubmatch(tail, -1); len(m) > 0 {
		path = m[len(m)-1][1] + m[len(m)-1][2]
	}
	if !a.volume.Confirm(ctx, path, "open") {
		return "", false
	}
	return "operation not permitted at " + state.Redact(path), true
}
