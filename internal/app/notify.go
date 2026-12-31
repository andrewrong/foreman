package app

import (
	"context"
	"errors"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"

	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// SetupNotify wires the owner chat to the composed daemon (notifywire.Setup).
// It returns a nil channel and a check line saying why when notify is off.
func (a *App) SetupNotify(cfg Config) (*notifywire.Channel, recover.Check, error) {
	return notifywire.Setup(notifywire.Options{
		Home: cfg.Home, SecretsDir: cfg.SecretsDir, Notify: cfg.Notify, OwnSecrets: cfg.OwnSecrets(),
		Store: ask.Store{DB: a.Stores.Work, Clock: cfg.Clock}, Deliver: a.tapDeliver(cfg.Notify.ChatID),
		Fallback: a.tapFallback(cfg, ownerask.AskBook{Dir: ownerask.AskBookDir(cfg.Home)}.Tap),
		Sched:    a.Sched, TelegramURL: cfg.TelegramURL, MinInterval: cfg.TelegramMinInterval,
		Clock: cfg.Clock, Logf: cfg.Logf,
	})
}

// ownerKey marks a context as the owner's own channel.
type ownerKey struct{}

// OwnerTap is the owner's tap on Telegram, the only channel that can let a
// marked line through: any process of this user can post to the daemon's socket
// or the web console, and unset the FOREMAN_CALLER that names a window (D-709).
func (a *App) OwnerTap(ctx context.Context, reqID, askID, option string) error {
	return a.ownerAnswer(context.WithValue(ctx, ownerKey{}, true), reqID, askID, option)
}

// tapDeliver is what a tap counts as: the owner's own only in his private chat,
// whose id is positive. Anyone in a group can press a button (D-709).
func (a *App) tapDeliver(chat int64) func(context.Context, string, string, string) error {
	if chat > 0 {
		return a.OwnerTap
	}
	return a.ownerAnswer
}

// settleMark records what the owner lets through before the requirement moves
// on; only his Telegram tap may say so.
func (a *App) settleMark(ctx context.Context, reqID, option string) error {
	switch option {
	case bpapply.OptionMarkReal: // only stricter; it takes back what a failed "fake" left
		return a.marks().Revoke(ctx, reqID)
	case bpapply.OptionMarkOK:
	default:
		return nil
	}
	if ctx.Value(ownerKey{}) == nil {
		return errors.New("放行只认 owner 在 Telegram 里点的按钮，请在 Telegram 回答（命令行、web 控制台和窗口的回答不算）")
	}
	return a.marks().Approve(ctx, reqID)
}

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	if err := a.settleMark(ctx, reqID, option); err != nil {
		return err
	}
	return flowError(reqID, a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, reqID, askID, option))
}
