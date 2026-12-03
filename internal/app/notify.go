package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/secrets"
)

// telegramTokenName is the secret file foreman.telegram.token in secrets_dir (D-026).
const telegramTokenName = "telegram.token"

// notifyRun is the owner notification path: the pump that sends asks and the
// poller that turns taps into owner_answer events (D-012).
type notifyRun struct {
	pump  *ask.Pump
	tg    *telegram.Notifier
	check privguard.Checker
}

// ownerTextChecker is the check for every outbound Telegram message: only
// the owner reads them, so only secrets are stopped (D-132); paths and account
// names stay visible.
func ownerTextChecker(string) privguard.Checker {
	return privguard.SecretsChecker{}
}

// sendText is a plain-string notice (digest, resource alerts) made Checked on
// the way out.
func (n *notifyRun) sendText(ctx context.Context, text string) error {
	c, _, err := privguard.CheckText(n.check, text)
	if err != nil {
		return err
	}
	return delivered(n.tg.SendText(ctx, c))
}

// delivered turns a permanent send failure (already logged once by the
// sender) into success: the caller must not send the same notice again on
// every tick (D-199).
func delivered(err error) error {
	if errors.Is(err, ask.ErrPermanent) {
		return nil
	}
	return err
}

// TelegramOffsetFile keeps the last handled Telegram update id under home.
func TelegramOffsetFile(home string) string { return filepath.Join(home, "telegram.offset") }

// SetupNotify reads notify.toml and the Telegram token and wires the ask
// pump to the state machine. It returns a nil *notifyRun and a check line
// saying why when notify is off: no chat id, or no token file. A token file
// that breaks the secret rules, or a bad notify.toml, is an error.
func (a *App) SetupNotify(cfg Config) (*notifyRun, recover.Check, error) {
	off := func(why string) (*notifyRun, recover.Check, error) {
		return nil, recover.Check{Name: "notify", OK: true, Detail: "off: " + why}, nil
	}
	nc := cfg.Notify
	if nc.ChatID == 0 {
		return off("no chat_id in config/notify.toml")
	}
	tok, err := secrets.Read(cfg.SecretsDir, telegramTokenName, secrets.Token)
	if errors.Is(err, os.ErrNotExist) {
		return off("no foreman." + telegramTokenName + " in secrets_dir")
	}
	if err != nil {
		return nil, recover.Check{}, err
	}
	quiet, err := ask.ParseQuiet(nc.QuietStart, nc.QuietEnd, nc.Timezone)
	if err != nil {
		return nil, recover.Check{}, err
	}
	store := ask.Store{DB: a.Stores.Work, Clock: cfg.Clock}
	check := ownerTextChecker(cfg.Home)
	tg, err := telegram.New(telegram.Config{
		Token: tok.Reveal(), ChatID: nc.ChatID, OffsetFile: TelegramOffsetFile(cfg.Home),
		Answerer: ask.Answerer{Store: store, Deliver: a.ownerAnswer, Fallback: deploy.AskBook{Dir: deploy.AskBookDir(cfg.Home)}.Tap}, Logf: cfg.Logf,
		ServerURL: cfg.TelegramURL, Intake: intakeBridge{s: a.Sched}, Check: check, Clock: cfg.Clock,
		MinInterval: cfg.TelegramMinInterval,
	})
	if err != nil {
		return nil, recover.Check{}, err
	}
	a.Sched.Drafts().EnableReplies(intakeReplier{tg: tg, check: check})
	remind := func() time.Duration { // read on every tick: the interval is hot-reloadable (D-265)
		if cfg.NotifyLive != nil {
			return cfg.NotifyLive().AskRemindEvery.D()
		}
		return nc.AskRemindEvery.D()
	}
	pump := &ask.Pump{Store: store, Out: tg, Check: check, Quiet: quiet, Clock: cfg.Clock, Logf: cfg.Logf, RemindEvery: remind}
	detail := fmt.Sprintf("on: chat %d", nc.ChatID)
	if nc.QuietStart != "" {
		detail += fmt.Sprintf(", quiet %s-%s", nc.QuietStart, nc.QuietEnd)
	}
	return &notifyRun{pump: pump, tg: tg, check: check}, recover.Check{Name: "notify", OK: true, Detail: detail}, nil
}

// Pump is the ask pump, for tests that tick it by hand.
func (n *notifyRun) Pump() *ask.Pump { return n.pump }

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	if err := a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, reqID, askID, option); !errors.Is(err, lifecycle.ErrLegacyFlow) {
		return err
	}
	out, err := a.Engine.TransitionReq(ctx, a.Stores.Work, reqID,
		state.Event{Name: "owner_answer", Answer: option, AnswerOption: option, AskID: askID,
			DropReason: "owner answered " + option + " to " + askID}) // read only by the drop rows (ACR-05)
	if err == nil && out.Ignored {
		err = errors.New("owner_answer is ignored in the requirement's current state")
	}
	if err == nil {
		a.traceOwner(ctx, reqID, runrecord.ActionFor(option), askID)
	}
	return err
}

// Start runs the pump and the poller until ctx is done; the returned function
// waits for both. On a nil receiver it does nothing.
func (n *notifyRun) Start(ctx context.Context) (wait func()) {
	if n == nil {
		return func() {}
	}
	var wg sync.WaitGroup
	for _, run := range []func(context.Context){n.pump.Run, n.tg.Run} {
		wg.Add(1)
		go func() { defer wg.Done(); run(ctx) }()
	}
	return wg.Wait
}
