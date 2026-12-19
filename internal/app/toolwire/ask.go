package toolwire

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// AskDefaultAfter is how long an unanswered follow ask waits before the default
// (follow) applies.
const AskDefaultAfter = 24 * time.Hour

const (
	optFollow = "follow"
	optKeep   = "keep"
)

// Asker asks the owner once per new project whether it follows the central tool
// versions (D-537). The ask lives in the ask book, which survives restarts and is
// answered by the same tap path as the keeper's asks; the time it was first
// asked is kept in global.db's meta table.
type Asker struct {
	Store *toolver.Store
	Book  ownerask.AskBook
	DB    *sqlite.DB // global.db
	Clock clock.Clock
	// Send delivers the ask to the owner; nil when notify is off (the default
	// then applies after AskDefaultAfter).
	Send func(ctx context.Context, q ask.Ask) error
}

// AskID is the ask id of project.
func AskID(project string) string { return "toolfollow-" + project }

func question(project string) ask.Ask {
	return ask.Ask{
		ID: AskID(project), HItem: "toolver", Subject: project,
		What: fmt.Sprintf("新项目 %s 要不要跟随 foreman 的统一工具版本（go、node、python 等，始终取最新版）？", project),
		Changes: "选「跟随」：该项目的 mise.toml 落后于统一版本表时，foreman 自动提一个升级需求；" +
			"选「不跟随」：不会为它提版本升级需求。24 小时内没有回答，按「跟随」处理。",
		Checked: "统一版本表由 foreman 检测 mise 的最新稳定版并先安装再更新；之后可随时用 foreman tools 查看。",
		Options: []ask.Option{
			{ID: optFollow, Label: "跟随（默认）", Effect: "落后时自动提升级需求"},
			{ID: optKeep, Label: "不跟随", Effect: "不提版本升级需求"},
		},
		Recommended: optFollow,
	}
}

func metaKey(project string) string { return "toolfollow-ask/" + project }

// Tick looks at every project that has no answer yet: it asks the owner (once),
// writes the owner's answer, or applies the default after AskDefaultAfter. One
// project's failure does not stop the others.
func (k *Asker) Tick(ctx context.Context, projects []string) error {
	var errs []error
	for _, p := range projects {
		if err := k.project(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("toolwire: ask %s: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

func (k *Asker) project(ctx context.Context, project string) error {
	if _, decided, err := k.Store.Following(project); err != nil || decided {
		return err
	}
	q := question(project)
	needSend, err := k.Book.Open(q)
	if err != nil {
		return err
	}
	asked, err := k.askedAt(ctx, project)
	if err != nil {
		return err
	}
	ans, err := k.Book.Answer(q.ID)
	if err != nil {
		return err
	}
	switch {
	case ans == optFollow || ans == optKeep:
		return k.Store.SetFollow(project, ans == optFollow)
	case k.Clock.Now().Sub(asked) >= AskDefaultAfter:
		return k.Store.SetFollow(project, true)
	case needSend && k.Send != nil:
		if err := k.Send(ctx, q); err != nil {
			return err
		}
		return k.Book.MarkSent(q.ID)
	}
	return nil
}

// askedAt is when project was first asked; the first call records now.
func (k *Asker) askedAt(ctx context.Context, project string) (time.Time, error) {
	now := k.Clock.Now()
	var v string
	err := k.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta (key, value) VALUES (?, ?)`, metaKey(project), now.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, metaKey(project)).Scan(&v)
	})
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, v)
}
