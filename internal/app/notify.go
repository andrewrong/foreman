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
		Store: ask.Store{DB: a.Stores.Work, Clock: cfg.Clock}, Deliver: notifywire.OwnerTap(cfg.Notify.ChatID, a.ownerAnswer), Undo: a.undoAnswer,
		Fallback: a.tapFallback(cfg, ownerask.AskBook{Dir: ownerask.AskBookDir(cfg.Home)}.Tap),
		Sched:    a.Sched, TelegramURL: cfg.TelegramURL, MinInterval: cfg.TelegramMinInterval,
		Clock: cfg.Clock, Logf: cfg.Logf,
	})
}

func (a *App) markAnswers() notifywire.Marks {
	return notifywire.Marks{Store: a.marks(), Life: a.Sched.Drafts().Blueprint()}
}

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	m := a.markAnswers()
	if err := m.Settle(ctx, reqID, askID, option); err != nil {
		return err
	}
	return flowError(reqID, m.Life.OwnerAnswer(ctx, reqID, askID, option))
}

// undoAnswer is ask.Answerer.Undo: the owner takes an answer back (D-720).
func (a *App) undoAnswer(ctx context.Context, reqID, askID, option string) error {
	return flowError(reqID, a.markAnswers().Undo(ctx, reqID, askID, option))
}
