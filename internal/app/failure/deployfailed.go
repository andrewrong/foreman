package failure

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// DeployFailed tells the owner windows that a service stays behind its merged
// target because its deploy failed (D-415): the main window and the
// requirement windows of the project that owns the repo get the reason and
// the command the owner would run. A failure is told once: it is identified
// by the time of its first failed try, and the last one told is in the global
// database, so a restart of the daemon or a repeated call of the keeper does
// not repeat it.
type DeployFailed struct {
	Global *sqlite.DB
	Home   string
	// Main leaves a note for the main window.
	Main func(ctx context.Context, text string) error
	// Project is the project that owns repo.
	Project func(repo string) (string, bool)
}

func deployFailedKey(service string) string { return "deployfail_told/" + service }

// Tell is KeeperHooks.DeployFailed.
func (d DeployFailed) Tell(ctx context.Context, f server.KeeperDeployFailed) error {
	key := f.Since.UTC().Format(time.RFC3339Nano)
	var told string
	_ = d.Global.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, deployFailedKey(f.Service)).Scan(&told)
	})
	if told == key {
		return nil
	}
	how := fmt.Sprintf("已重试 %d 次仍失败，网络恢复后", f.Attempts)
	if f.Permanent {
		how = "重试不会修复它，改好后"
	}
	text := fmt.Sprintf("服务 %s 的新版本部署失败（未切换，旧版本仍在运行，已合并的改动还没上线）：%s\n%s请执行：%s", f.Service, f.Reason, how, f.Command)
	if err := d.Main(ctx, text); err != nil {
		return err
	}
	if project, ok := d.Project(f.Repo); ok {
		env := window.Env{Home: d.Home, Environ: []string{"FOREMAN_CALLER=foreman"}}
		if _, err := window.LeaveForProject(env, project, text); err != nil {
			return err
		}
	}
	return d.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, deployFailedKey(f.Service), key)
		return err
	})
}
