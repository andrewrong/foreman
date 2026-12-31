// Package notifywire is the daemon's owner chat over Telegram: the checked
// sends, the ask pump and poller, and the intake conversation. It does not
// import internal/app, which passes in what it needs.
package notifywire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/secrets"
	"github.com/andrewrong/privguard"
)

// TokenName is the secret file foreman.telegram.token in secrets_dir (D-026).
const TokenName = "telegram.token"

// Channel is the owner notification path: the pump that sends asks, the poller
// that turns taps into owner_answer events (D-012) and the sends of everything
// else the daemon tells the owner.
type Channel struct {
	pump  *ask.Pump
	tg    *telegram.Notifier
	check privguard.Checker
}

// New is a channel over tg that checks every message with check. It has no ask
// pump: Setup makes the whole path.
func New(tg *telegram.Notifier, check privguard.Checker) *Channel {
	return &Channel{tg: tg, check: check}
}

// TextChecker is the check for every outbound Telegram message: only the owner
// reads them, so only secrets are stopped (D-132); paths and account names stay
// visible.
func TextChecker(own ...string) privguard.Checker {
	return privguard.SecretsChecker{OwnSecrets: own}
}

// SendText is a plain-string notice (digest, resource alerts) made Checked on
// the way out.
func (n *Channel) SendText(ctx context.Context, text string) error {
	c, _, err := privguard.CheckText(n.check, text)
	if err != nil {
		return err
	}
	return delivered(n.tg.SendText(ctx, c))
}

// SendNote sends a note's notice. With an open ask (a.ID set) the message
// carries that ask's buttons; without one it is plain text (D-516).
func (n *Channel) SendNote(ctx context.Context, notice string, a ask.Ask) error {
	if a.ID == "" {
		return n.SendText(ctx, notice)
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

// SendAsk sends q with its option buttons.
func (n *Channel) SendAsk(ctx context.Context, q ask.Ask) error {
	text, labels, err := q.CheckedTexts(n.check)
	if err != nil {
		return err
	}
	return delivered(n.tg.SendAsk(ctx, q, text, labels))
}

// Quiet says whether now is inside the owner's quiet hours.
func (n *Channel) Quiet(now time.Time) bool { return n.pump.Quiet.Active(now) }

// delivered turns a permanent send failure (already logged once by the
// sender) into success: the caller must not send the same notice again on
// every tick (D-199).
func delivered(err error) error {
	if errors.Is(err, ask.ErrPermanent) {
		return nil
	}
	return err
}

// OffsetFile keeps the last handled Telegram update id under home.
func OffsetFile(home string) string { return filepath.Join(home, "telegram.offset") }

// Options is what Setup needs from the composed daemon. Deliver and Fallback
// are the answerer's (ask.Answerer); Sched takes the intake conversation.
type Options struct {
	Home, SecretsDir string
	Notify           schema.Notify
	OwnSecrets       []string
	Store            ask.Store
	Deliver          func(ctx context.Context, reqID, askID, option string) error
	Fallback         func(ctx context.Context, askID, option string) (ask.Result, error)
	Sched            *sched.Scheduler
	TelegramURL      string
	MinInterval      time.Duration
	Clock            clock.Clock
	Logf             func(format string, args ...any)
}

// Setup reads the Telegram token and wires the channel. It returns a nil
// *Channel and a check line saying why when notify is off: no chat id, or no
// token file. A token file that breaks the secret rules, or a bad notify.toml,
// is an error.
func Setup(o Options) (*Channel, recover.Check, error) {
	off := func(why string) (*Channel, recover.Check, error) {
		return nil, recover.Check{Name: "notify", OK: true, Detail: "off: " + why}, nil
	}
	nc := o.Notify
	if nc.ChatID == 0 {
		return off("no chat_id in config/notify.toml")
	}
	tok, err := secrets.Read(o.SecretsDir, TokenName, secrets.Token)
	if errors.Is(err, os.ErrNotExist) {
		return off("no foreman." + TokenName + " in secrets_dir")
	}
	if err != nil {
		return nil, recover.Check{}, err
	}
	quiet, err := ask.ParseQuiet(nc.QuietStart, nc.QuietEnd, nc.Timezone)
	if err != nil {
		return nil, recover.Check{}, err
	}
	check := TextChecker(append(o.OwnSecrets, tok.Reveal())...)
	tg, err := telegram.New(telegram.Config{
		Token: tok.Reveal(), ChatID: nc.ChatID, OffsetFile: OffsetFile(o.Home),
		Answerer: ask.Answerer{Store: o.Store, Deliver: o.Deliver, Fallback: o.Fallback}, Logf: o.Logf,
		ServerURL: o.TelegramURL, Intake: intakeBridge{s: o.Sched}, Check: check, Clock: o.Clock,
		MinInterval: o.MinInterval,
	})
	if err != nil {
		return nil, recover.Check{}, err
	}
	o.Sched.Drafts().EnableReplies(intakeReplier{tg: tg, check: check})
	pump := &ask.Pump{Store: o.Store, Out: tg, Check: check, Quiet: quiet, Clock: o.Clock, Logf: o.Logf}
	detail := fmt.Sprintf("on: chat %d", nc.ChatID)
	if nc.QuietStart != "" {
		detail += fmt.Sprintf(", quiet %s-%s", nc.QuietStart, nc.QuietEnd)
	}
	return &Channel{pump: pump, tg: tg, check: check}, recover.Check{Name: "notify", OK: true, Detail: detail}, nil
}

// Pump is the ask pump, for tests that tick it by hand.
func (n *Channel) Pump() *ask.Pump { return n.pump }

// Start runs the pump and the poller until ctx is done; the returned function
// waits for both. On a nil receiver it does nothing.
func (n *Channel) Start(ctx context.Context) (wait func()) {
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
