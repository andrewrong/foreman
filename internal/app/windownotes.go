package app

import (
	"context"
	"database/sql"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// kindWindowNote is the notify_queue kind lifecycle writes for the requirement
// window of a project (D-414). It is not an owner kind: the ask pump never sends it.
const kindWindowNote = "window_note"

// tickWindowNotes leaves each queued window note in the mailbox of the project's
// requirement window, the channel foreman answer uses (D-387). A project with no
// such window gets the note in the development window's notes instead, so the
// owner's "go look" never points at nothing. A note whose delivery failed stays
// queued for the next tick.
func (a *App) tickWindowNotes(ctx context.Context, cfg Config) {
	if a.Stores == nil {
		return
	}
	type queued struct {
		id        int64
		req, text string
	}
	var rows []queued
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id, COALESCE(req_id, ''), message FROM notify_queue
			WHERE kind = ? AND sent_at IS NULL AND failed_at IS NULL ORDER BY id`, kindWindowNote)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var q queued
			if err := rs.Scan(&q.id, &q.req, &q.text); err != nil {
				return err
			}
			rows = append(rows, q)
		}
		return rs.Err()
	})
	if err != nil {
		return
	}
	env := window.Env{Home: cfg.Home, Environ: []string{"FOREMAN_CALLER=foreman"}}
	for _, q := range rows {
		project := model.ProjectOf(q.req)
		ids, err := window.LeaveForProject(env, project, q.text)
		if err != nil {
			if cfg.Logf != nil {
				cfg.Logf("window note for %s: %v", q.req, err)
			}
			continue
		}
		if len(ids) == 0 && !a.leaveMainNote(ctx, cfg.Clock, project, q.text) {
			continue
		}
		_ = a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE notify_queue SET sent_at = ? WHERE id = ?`, cfg.Clock.Now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00"), q.id)
			return err
		})
	}
}

// leaveMainNote is the fallback when the project has no requirement window.
func (a *App) leaveMainNote(ctx context.Context, clk clock.Clock, project, text string) bool {
	text = "项目 " + project + " 没有需求窗口，owner 已被告知去那边看；请代为处理或转交：\n" + text
	if len(text) > note.MaxText {
		text = strings.ToValidUTF8(text[:note.MaxText], "")
	}
	_, err := note.Store{DB: a.Stores.Work, Clock: clk}.Add(ctx, "foreman", text)
	return err == nil
}
