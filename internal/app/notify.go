package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/secrets"
)

// telegramTokenName is the secret file foreman.telegram.token in secrets_dir (D-026).
const telegramTokenName = "telegram.token"

// notifyRun is the owner notification path: the pump that sends asks and the
// poller that turns taps into owner_answer events (D-012).
type notifyRun struct {
	pump  *ask.Pump
	tg    *telegram.Notifier
	check ask.Checker
}

// ownerTextChecker is the owner's privacy check for every outbound message:
// privguard P2 plus the local sensitive-terms list, a hit line replaced by a
// placeholder, an unreadable list sending nothing (D-126 3).
func ownerTextChecker(home string) ask.Checker {
	return textChecker{privguard.TermsChecker{Path: TermsPath(home)}}
}

// textChecker adapts a privguard.Checker to ask.Checker (notify does not import
// privguard).
type textChecker struct{ c privguard.Checker }

func (t textChecker) Check(text string) (string, int, error) {
	c, n, err := privguard.CheckText(t.c, text)
	return c.String(), n, err
}

// sendText is a plain-string notice (digest, resource alerts) made Checked on
// the way out.
func (n *notifyRun) sendText(ctx context.Context, text string) error {
	c, err := ask.Check(n.check, text)
	if err != nil {
		return err
	}
	return n.tg.SendText(ctx, c)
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
		Answerer: ask.Answerer{Store: store, Deliver: a.ownerAnswer}, Logf: cfg.Logf,
		ServerURL: cfg.TelegramURL, Intake: intakeBridge{s: a.Sched}, Check: check,
	})
	if err != nil {
		return nil, recover.Check{}, err
	}
	a.Sched.Drafts().EnableReplies(intakeReplier{tg: tg, check: check})
	pump := &ask.Pump{Store: store, Out: tg, Check: check, Quiet: quiet, Clock: cfg.Clock, Logf: cfg.Logf}
	detail := fmt.Sprintf("on: chat %d", nc.ChatID)
	if nc.QuietStart != "" {
		detail += fmt.Sprintf(", quiet %s-%s", nc.QuietStart, nc.QuietEnd)
	}
	return &notifyRun{pump: pump, tg: tg, check: check}, recover.Check{Name: "notify", OK: true, Detail: detail}, nil
}

// ownerAnswer is ask.Deliver: the owner's tap becomes an owner_answer event,
// and Transition is the only writer of the result (C-01).
func (a *App) ownerAnswer(ctx context.Context, reqID, askID, option string) error {
	out, err := a.Engine.TransitionReq(ctx, a.Stores.Work, reqID,
		state.Event{Name: "owner_answer", Answer: option, AnswerOption: option, AskID: askID,
			DropReason: "owner answered " + option + " to " + askID}) // read only by the drop rows (ACR-05)
	if err == nil && out.Ignored {
		err = errors.New("owner_answer is ignored in the requirement's current state")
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
