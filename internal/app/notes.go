package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/privguard"
)

// NoteHooks is what windows use to leave notes for the main window while it is
// closed (D-378). n is nil when notify is off: the note is saved all the same,
// and the answer says the owner was not told.
func (a *App) NoteHooks(n *notifyRun, clk clock.Clock) *server.NoteHooks {
	store := func() note.Store { return note.Store{DB: a.Stores.Work, Clock: clk} }
	return &server.NoteHooks{
		Add: func(ctx context.Context, from, text, askID string) (string, error) {
			get := ask.Store{DB: a.Stores.Work, Clock: clk}.Get
			row, err := note.Pick(ctx, get, askID, text)
			if errors.Is(err, note.ErrAskUnknown) {
				return "", fmt.Errorf("询问 %s 不存在，留言未保存", askID)
			}
			closed := errors.Is(err, note.ErrAskClosed)
			if err != nil && !closed {
				return "", err
			}
			id, err := store().Add(ctx, from, text)
			if err != nil {
				return "", err
			}
			if n == nil {
				return fmt.Sprintf("已留言 #%d（owner 通知未开启，未通知）", id), nil
			}
			// The whole text goes out: telegram splits what is over its limit.
			notice := fmt.Sprintf("主窗口留言 #%d（来自 %s）：%s", id, from, text)
			if closed {
				row = ask.Row{}
			}
			if err := n.sendNote(ctx, notice, row.Ask); err != nil {
				return fmt.Sprintf("已留言 #%d（通知 owner 失败，未通知：%v）", id, err), nil
			}
			if closed {
				return fmt.Sprintf("已留言 #%d，已通知 owner；询问 %s 已处理，留言不带按钮", id, askID), nil
			}
			if row.ID != "" {
				return fmt.Sprintf("已留言 #%d，已带 %s 的按钮通知 owner；主窗口下次打开时会看到", id, row.ID), nil
			}
			return fmt.Sprintf("已留言 #%d，已通知 owner；主窗口下次打开时会看到", id), nil
		},
		Ask: func(ctx context.Context, from, question string, opts []server.NoteOption) (string, error) {
			return a.decisionNote(ctx, n, clk, from, question, opts)
		},
		List: func(ctx context.Context) (string, error) {
			open, err := store().Open(ctx)
			if err != nil || len(open) == 0 {
				return "", err
			}
			return note.Format(open, time.Local), nil
		},
		Done: func(ctx context.Context, id int64) (string, error) {
			switch err := store().Done(ctx, id); {
			case errors.Is(err, note.ErrUnknown):
				return "", fmt.Errorf("留言 #%d 不存在（用 foreman note list 查看未处理的留言）", id)
			case errors.Is(err, note.ErrDone):
				return "", fmt.Errorf("留言 #%d 已处理", id)
			case err != nil:
				return "", err
			}
			return fmt.Sprintf("留言 #%d 已标记为处理完成", id), nil
		},
	}
}

// sendNote sends a note's notice. With an open ask (a.ID set) the message
// carries that ask's buttons; without one it is plain text (D-516).
func (n *notifyRun) sendNote(ctx context.Context, notice string, a ask.Ask) error {
	if a.ID == "" {
		return n.sendText(ctx, notice)
	}
	text, _, err := privguard.CheckText(n.check, notice)
	if err != nil {
		return err
	}
	labels := make([]privguard.Checked, 0, len(a.Options))
	for _, o := range a.Options {
		l, _, err := privguard.CheckText(n.check, a.ButtonLabel(o))
		if err != nil {
			return err
		}
		labels = append(labels, l)
	}
	return delivered(n.tg.SendNote(ctx, a, text, labels))
}
