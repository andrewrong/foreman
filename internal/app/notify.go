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
		Store: ask.Store{DB: a.Stores.Work, Clock: cfg.Clock}, Deliver: a.OwnerTap,
		Fallback: a.tapFallback(cfg, ownerask.AskBook{Dir: ownerask.AskBookDir(cfg.Home)}.Tap),
		Sched:    a.Sched, TelegramURL: cfg.TelegramURL, MinInterval: cfg.TelegramMinInterval,
		Clock: cfg.Clock, Logf: cfg.Logf,
	})
}

// ownerKey marks a context as the owner's own channel.
type ownerKey struct{}

// OwnerTap is the answer from the owner himself: a tap on Telegram, or the web
// console. `foreman answer` is not one: the FOREMAN_CALLER that names a window
// can be unset by any session (D-709).
func (a *App) OwnerTap(ctx context.Context, reqID, askID, option string) error {
	return a.ownerAnswer(context.WithValue(ctx, ownerKey{}, true), reqID, askID, option)
}

// settleMark lets only the owner answer an allow-mark question, and records
// what he lets through before the requirement moves on.
func (a *App) settleMark(ctx context.Context, reqID, option string) error {
	if option != bpapply.OptionMarkOK && option != bpapply.OptionMarkReal {
		return nil
	}
	if ctx.Value(ownerKey{}) == nil {
		return errors.New("放行标记的询问只认 owner 本人：请在 Telegram 按钮或 web 控制台回答（命令行与窗口的回答不算）")
	}
	if option == bpapply.OptionMarkOK {
		return a.marks().Approve(ctx, reqID)
	}
	return nil
}

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	if err := a.settleMark(ctx, reqID, option); err != nil {
		return err
	}
	return flowError(reqID, a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, reqID, askID, option))
}
