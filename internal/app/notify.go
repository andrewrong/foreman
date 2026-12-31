package app

import (
	"context"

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
		Store: ask.Store{DB: a.Stores.Work, Clock: cfg.Clock}, Deliver: a.ownerAnswer,
		Fallback: a.tapFallback(cfg, ownerask.AskBook{Dir: ownerask.AskBookDir(cfg.Home)}.Tap),
		Sched:    a.Sched, TelegramURL: cfg.TelegramURL, MinInterval: cfg.TelegramMinInterval,
		Clock: cfg.Clock, Logf: cfg.Logf,
	})
}

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	return flowError(reqID, a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, reqID, askID, option))
}
