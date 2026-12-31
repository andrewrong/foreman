// Package telegram is the Telegram side of the owner notifications (D-012):
// it sends asks as messages with one button per option and turns a tap into
// an answer, and carries the intake conversation (D-098): the owner's text
// and commands in, the intake's replies and its submit buttons out. HTTP, long polling, keyboards and callbacks are done by
// github.com/go-telegram/bot (D-096: nothing here speaks the Bot API by hand).
package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/privguard"
)

// Config configures a Notifier.
type Config struct {
	Token string
	// ChatID is the only chat that may answer; taps from any other are
	// ignored.
	ChatID int64
	// ServerURL overrides https://api.telegram.org (tests point it at a fake).
	ServerURL string
	// OffsetFile keeps the id of the last handled update, so a restart does
	// not handle the same taps again. Empty: not persisted.
	OffsetFile string
	Answerer   ask.Answerer
	// Intake handles the owner's text messages and the buttons of intake
	// replies (D-098). Nil: text messages are ignored.
	Intake ask.Intake
	// Check is the owner's privacy check (D-126 3). Every message the
	// Notifier composes itself (command replies, the text of an edited message)
	// goes through it; the messages it is handed are already ask.Checked.
	// Required: New refuses a Config without one.
	Check privguard.Checker
	// Clock times the pacing and the retry waits. Nil: the real clock.
	Clock clock.Clock
	// MinInterval is the least gap between two sends (Telegram allows about
	// one message per second to a chat). Zero: one second; negative: no pacing.
	MinInterval time.Duration
	// Backoff is the first wait after a 5xx or network error; it doubles per
	// retry. Zero: one second.
	Backoff time.Duration
	// Logf receives errors. It never gets the token or message text.
	Logf func(format string, args ...any)
}

// Notifier is an ask.Sender and the poller that receives the taps.
type Notifier struct {
	cfg Config
	bot *bot.Bot

	mu      sync.Mutex
	offset  int64
	lastErr string
	// lastPerm is the last permanent send failure logged (guarded by mu).
	lastPerm string

	sendMu sync.Mutex // one send sequence at a time: order and pacing
	last   time.Time  // end of the last send attempt (guarded by sendMu)
}

func (n *Notifier) clk() clock.Clock {
	if n.cfg.Clock != nil {
		return n.cfg.Clock
	}
	return clock.Real()
}

// New builds a Notifier. It does not touch the network.
func New(cfg Config) (*Notifier, error) {
	if cfg.Check == nil {
		return nil, privguard.ErrNoChecker
	}
	n := &Notifier{cfg: cfg}
	if cfg.OffsetFile != "" {
		raw, err := os.ReadFile(cfg.OffsetFile)
		if err == nil {
			n.offset, _ = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("telegram offset file: %w", err)
		}
	}
	opts := []bot.Option{
		bot.WithSkipGetMe(),
		bot.WithNotAsyncHandlers(),
		bot.WithWorkers(1),
		bot.WithInitialOffset(n.offset),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"callback_query", "message"}),
		bot.WithMiddlewares(n.recordOffset),
		bot.WithErrorsHandler(n.logLibError),
		// The library's default handler logs the whole update (message text included);
		// this one hands text messages to the intake and drops everything else silently.
		bot.WithDefaultHandler(n.onMessage),
		bot.WithCallbackQueryDataHandler(ask.CallbackPrefix(), bot.MatchTypePrefix, n.onTap),
		bot.WithCallbackQueryDataHandler(ask.IntakeCallbackPrefix(), bot.MatchTypePrefix, n.onIntakeTap),
	}
	if cfg.ServerURL != "" {
		opts = append(opts, bot.WithServerURL(cfg.ServerURL))
	}
	b, err := bot.New(cfg.Token, opts...)
	if err != nil {
		return nil, errors.New("telegram: cannot create bot (empty token?)")
	}
	n.bot = b
	return n, nil
}

// Run polls for taps until ctx is done. The library backs off and retries on
// errors by itself.
func (n *Notifier) Run(ctx context.Context) { n.bot.Start(ctx) }

// SendAsk sends the ask with one button per option.
func (n *Notifier) SendAsk(ctx context.Context, a ask.Ask, text privguard.Checked, labels []privguard.Checked) error {
	if len(labels) != len(a.Options) {
		return errors.New("telegram: one checked label per option is required")
	}
	row := make([]models.InlineKeyboardButton, 0, len(labels))
	for i, o := range a.Options {
		row = append(row, models.InlineKeyboardButton{Text: labels[i].String(), CallbackData: ask.CallbackData(a.ID, o.ID)})
	}
	return n.deliver(ctx, text.String(), &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{row}})
}

// SendNote sends a main-window note (text already checked) with the buttons of
// the ask it is about; a tap answers the ask like the ask's own message (D-516).
// When a note button's callback data would not fit, the plain ask button is used.
func (n *Notifier) SendNote(ctx context.Context, a ask.Ask, text privguard.Checked, labels []privguard.Checked) error {
	if len(labels) != len(a.Options) {
		return errors.New("telegram: one checked label per option is required")
	}
	row := make([]models.InlineKeyboardButton, 0, len(labels))
	for i, o := range a.Options {
		row = append(row, models.InlineKeyboardButton{Text: labels[i].String(), CallbackData: cbData(true, a.ID, o.ID)})
	}
	return n.deliver(ctx, text.String(), &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{row}})
}

// cbData is the callback data of a button on a note or on an ask's own message.
func cbData(note bool, askID, option string) string {
	if data := ask.NoteCallbackData(askID, option); note && len(data) <= maxCallbackBytes {
		return data
	}
	return ask.CallbackData(askID, option)
}

// SendText sends a plain message; text over the Telegram limit is split
// (see deliver). An error wrapping ask.ErrPermanent will not succeed on a retry.
func (n *Notifier) SendText(ctx context.Context, text privguard.Checked) error {
	return n.deliver(ctx, text.String(), nil)
}

// checked is the privacy check for text the Notifier composes itself. On a
// failure it logs (no text) and reports false: nothing is sent.
func (n *Notifier) checked(text string) (privguard.Checked, bool) {
	c, _, err := privguard.CheckText(n.cfg.Check, text)
	if err != nil {
		n.logf("telegram: message not sent, privacy check failed: %v", err)
		return privguard.Checked{}, false
	}
	return c, true
}

// onTap handles a button press: ignore other chats and, in a private chat (its
// id is the user's), other users, apply the answer, close
// the callback, and replace the message so it cannot be tapped again, except on
// the button that takes the answer back while that is possible (D-720).
func (n *Notifier) onTap(ctx context.Context, b *bot.Bot, u *models.Update) {
	cq := u.CallbackQuery
	msg := cq.Message.Message
	if cq.Message.Type != models.MaybeInaccessibleMessageTypeMessage || msg == nil || msg.Chat.ID != n.cfg.ChatID || n.cfg.ChatID > 0 && cq.From.ID != n.cfg.ChatID {
		return
	}
	askID, option, isNote, ok := ask.ParseCallbackNote(cq.Data)
	if !ok {
		return
	}
	res, err := n.cfg.Answerer.Answer(ctx, askID, option)
	if err != nil {
		n.logf("telegram: answer %s failed: %v", askID, err)
		_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cq.ID, Text: "Not applied, try again", ShowAlert: true})
		return
	}
	summary, _ := n.checked(res.Summary()) // on a failed check the zero Checked shows nothing
	_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cq.ID, Text: clip(summary.String(), maxAnswerUnits)})
	shown := res.Ask.Text()
	if isNote {
		shown = msg.Text // the note stays; only the buttons give way
	}
	edited, ok := n.checked(shown + "\n\n" + res.Summary())
	if !ok {
		return
	}
	var buttons [][]models.InlineKeyboardButton
	if undo, ok := res.Undo(); ok {
		if label, ok := n.checked(undo.Label); ok {
			buttons = append(buttons, []models.InlineKeyboardButton{{Text: label.String(), CallbackData: cbData(isNote, askID, undo.ID)}})
		}
	}
	if err = n.editText(ctx, b, msg.Chat.ID, msg.ID, edited.String(), buttons...); err != nil {
		n.logf("telegram: edit message of %s: %v", askID, err)
	}
}

// recordOffset persists the update id after its handler ran (at-least-once:
// a crash in between replays the tap, which then finds the ask closed).
func (n *Notifier) recordOffset(next bot.HandlerFunc) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, u *models.Update) {
		next(ctx, b, u)
		n.mu.Lock()
		defer n.mu.Unlock()
		if u.ID <= n.offset {
			return
		}
		n.offset = u.ID
		if n.cfg.OffsetFile == "" {
			return
		}
		tmp := n.cfg.OffsetFile + ".tmp"
		err := os.WriteFile(tmp, []byte(strconv.FormatInt(u.ID, 10)+"\n"), 0o600)
		if err == nil {
			err = os.Rename(tmp, n.cfg.OffsetFile)
		}
		if err != nil {
			n.logf("telegram: offset not saved: %v", err)
		}
	}
}

// logLibError logs a library error without its text: the text can hold the
// request URL (with the token) or the raw update (with message content). Only
// the library's own prefix and the root error type are kept.
func (n *Notifier) logLibError(err error) {
	prefix, _, _ := strings.Cut(err.Error(), ",")
	root := err
	for u := errors.Unwrap(root); u != nil; u = errors.Unwrap(root) {
		root = u
	}
	line := fmt.Sprintf("telegram: %s (%T)", prefix, root)
	n.mu.Lock()
	repeat := line == n.lastErr
	n.lastErr = line
	n.mu.Unlock()
	if !repeat {
		n.logf("%s", line)
	}
}

// scrub removes the token from an error before it is returned or logged.
func (n *Notifier) scrub(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.ReplaceAll(err.Error(), n.cfg.Token, "***"))
}

func (n *Notifier) logf(format string, args ...any) {
	if n.cfg.Logf != nil {
		n.cfg.Logf(format, args...)
	}
}
