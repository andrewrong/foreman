package failure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// baseRedNoticeAfter is how long a default branch stays red before the owner is
// told (D-371).
const baseRedNoticeAfter = time.Hour

// BaseWatch tells the owner, once per red streak, that a default branch has
// stayed red (D-371). Send nil means there is no chat; Quiet may be nil.
type BaseWatch struct {
	Global, Work *sqlite.DB
	Clock        clock.Clock
	Send         func(ctx context.Context, text string) error
	Quiet        func() bool
}

// Observe records one look at project's default branch. A green branch, with
// every run of its latest commit completed, ends the streak; runs still in
// progress change nothing.
func (w BaseWatch) Observe(ctx context.Context, project string, st ops.BaseStatus) error {
	if st.Red == nil {
		if !st.Settled {
			return nil
		}
		return w.Global.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM base_red WHERE project = ?`, project)
			return err
		})
	}
	now := w.Clock.Now().UTC()
	var since string
	var notified bool
	err := w.Global.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO base_red (project, since) VALUES (?, ?)`,
			project, now.Format(time.RFC3339)); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT since, notified FROM base_red WHERE project = ?`, project).Scan(&since, &notified)
	})
	if err != nil || notified {
		return err
	}
	start, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return err
	}
	age := now.Sub(start)
	if age <= baseRedNoticeAfter || w.Send == nil || w.Quiet != nil && w.Quiet() {
		return nil
	}
	fix, err := w.fix(ctx, project, st.Red.SHA)
	if err != nil || fix.merged {
		return err
	}
	if err := w.Send(ctx, baseRedText(project, *st.Red, age, fix)); err != nil {
		return err
	}
	return w.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE base_red SET notified = 1 WHERE project = ?`, project)
		return err
	})
}

// baseFix is the fix requirement of a red commit as the notice reads it.
type baseFix struct {
	id     string // "" when none was filed
	hold   string
	drop   string
	merged bool
}

func (w BaseWatch) fix(ctx context.Context, project, sha string) (baseFix, error) {
	var f baseFix
	prefix := "R-" + project + "-"
	err := w.Work.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT r.id, r.hold, COALESCE(r.dropped_reason, ''), COALESCE(p.state = 'merged', 0)
			FROM requirements r LEFT JOIN pull_requests p ON p.req_id = r.id
			WHERE r.base_fix_sha = ? AND substr(r.id, 1, ?) = ? LIMIT 1`, sha, len(prefix), prefix).
			Scan(&f.id, &f.hold, &f.drop, &f.merged)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return f, err
}

// owner is what the owner has to do about the fix requirement.
func (f baseFix) owner() string {
	switch {
	case f.id == "":
		return "需要你处理：没有生成修复需求，请查看 foreman 日志"
	case f.drop != "":
		return "需要你处理：修复需求已被放弃"
	case f.hold == "owner" || f.hold == "parked":
		return "需要你处理：修复需求已暂停，等你决定"
	}
	return "你需要做什么：无需操作"
}

func baseRedText(project string, red ops.BaseRed, age time.Duration, f baseFix) string {
	var names []string
	for _, r := range red.Runs {
		if r.Name != "" && !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}
	workflows := strings.Join(names, "、")
	if workflows == "" {
		workflows = "未知"
	}
	id := f.id
	if id == "" {
		id = "无"
	}
	sha := red.SHA[:min(len(red.SHA), 12)]
	m := int(age.Minutes())
	return fmt.Sprintf("默认分支 CI 持续失败\n项目 %s：提交 %s，已红 %d 小时 %d 分钟\n失败的 workflow：%s\n修复需求：%s（尚未合并）\n%s",
		project, sha, m/60, m%60, workflows, id, f.owner())
}
