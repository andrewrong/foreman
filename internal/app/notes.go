package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
)

// noteSummaryRunes is how much of a note the owner's phone notice shows.
const noteSummaryRunes = 60

// NoteHooks is what windows use to leave notes for the main window while it is
// closed (D-378). n is nil when notify is off: the note is saved all the same,
// and the answer says the owner was not told.
func (a *App) NoteHooks(n *notifyRun, clk clock.Clock) *server.NoteHooks {
	store := func() note.Store { return note.Store{DB: a.Stores.Work, Clock: clk} }
	return &server.NoteHooks{
		Add: func(ctx context.Context, from, text string) (string, error) {
			id, err := store().Add(ctx, from, text)
			if err != nil {
				return "", err
			}
			if n == nil {
				return fmt.Sprintf("已留言 #%d（owner 通知未开启，未通知）", id), nil
			}
			notice := fmt.Sprintf("主窗口留言 #%d（来自 %s）：%s", id, from, note.Summary(text, noteSummaryRunes))
			if err := n.sendText(ctx, notice); err != nil {
				return fmt.Sprintf("已留言 #%d（通知 owner 失败，未通知：%v）", id, err), nil
			}
			return fmt.Sprintf("已留言 #%d，已通知 owner；主窗口下次打开时会看到", id), nil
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
