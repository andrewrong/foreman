package app

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// backupRetry is how long after a failed automatic backup the next try waits.
const backupRetry = 10 * time.Minute

// BackupDir is where the automatic database backups go (D-047 2).
func BackupDir(home string) string { return filepath.Join(home, "backups") }

// tickBackup makes the hourly backup set (D-047 2) when the newest one is at
// least an hour old, measured from the set itself so a restarted daemon does
// not make one each time. A failure never stops the loop: it is logged,
// entered in the issue log (shown by `foreman status`, D-105 1) and tried
// again after backupRetry; the last good set is untouched.
func (a *App) tickBackup(ctx context.Context, cfg Config, out io.Writer) {
	if a.Stores == nil {
		return
	}
	now := cfg.Clock.Now()
	if now.Before(a.backupNext) {
		return
	}
	dir := BackupDir(cfg.Home)
	due, err := sqlite.BackupDue(dir, now, sqlite.BackupEvery)
	if err == nil && !due {
		return
	}
	var name string
	if err == nil {
		name, err = a.Stores.Backup(ctx, dir, now, sqlite.BackupKeep)
	}
	if err != nil {
		a.backupNext = now.Add(backupRetry)
		a.say(out, fmt.Sprintf("backup: %v", err), "error", err.Error())
		if a.issues != nil {
			_ = a.issues.Add(failure.IssueEntry{Project: foremanProject, Where: "backup", Class: failure.ClassEnv,
				Command: "database backup", Reason: err.Error()})
		}
		return
	}
	a.backupNext = now.Add(sqlite.BackupEvery) // in-process floor, whatever the sets' names say
	if a.log != nil {                          // an idle daemon writes no line to out
		a.log.Info("backup: wrote "+name, "set", name)
	}
}
