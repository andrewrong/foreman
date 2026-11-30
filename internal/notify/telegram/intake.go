package telegram

import (
	"context"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/privguard"
)

// Labels of the two buttons under an intake reply that offers a submit
// (D-098 ③).
const (
	submitLabel   = "[提交]"
	continueLabel = "[继续修改]"
)

// SendIntakeReply sends the reply of an intake turn. A non-empty runID adds
// the [提交] and [继续修改] buttons bound to that Run.
func (n *Notifier) SendIntakeReply(ctx context.Context, text privguard.Checked, runID string) error {
	p := &bot.SendMessageParams{ChatID: n.cfg.ChatID, Text: text.String()}
	if runID != "" {
		p.ReplyMarkup = &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
			{Text: submitLabel, CallbackData: ask.IntakeCallbackData(ask.IntakeSubmit, runID)},
			{Text: continueLabel, CallbackData: ask.IntakeCallbackData(ask.IntakeContinue, runID)},
		}}}
	}
	_, err := n.bot.SendMessage(ctx, p)
	return n.scrub(err)
}

// onMessage handles a text message: only the configured chat is heard, /new
// and /cancel are the commands (D-098 ①) and anything else is the owner's next
// turn. Message text is never logged.
func (n *Notifier) onMessage(ctx context.Context, _ *bot.Bot, u *models.Update) {
	m := u.Message
	if m == nil || m.Chat.ID != n.cfg.ChatID || m.Text == "" || n.cfg.Intake == nil {
		return
	}
	var text string
	var err error
	if cmd, arg, isCmd := command(m.Text); !isCmd {
		text, err = n.cfg.Intake.Message(ctx, m.Text)
	} else {
		switch cmd {
		case "/new":
			text, err = n.cfg.Intake.New(ctx, arg)
		case "/cancel":
			text, err = n.cfg.Intake.Cancel(ctx)
		default:
			text = "Unknown command. Use /new to start a draft and /cancel to drop it."
		}
	}
	if err != nil {
		n.logf("telegram: intake message failed: %v", n.scrub(err))
		text = "That did not go through; please send it again."
	}
	if text != "" {
		if c, ok := n.checked(text); ok {
			if err := n.SendText(ctx, c); err != nil {
				n.logf("telegram: intake answer not sent: %v", err)
			}
		}
	}
}

// command splits "/new@bot project" into "/new" and "project". A message that
// does not start with a slash is not a command.
func command(text string) (cmd, arg string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	head, arg, _ := strings.Cut(text, " ")
	head, _, _ = strings.Cut(head, "@")
	return head, strings.TrimSpace(arg), true
}

// onIntakeTap handles the buttons of an intake reply: [提交] submits the draft
// through the scheduler, [继续修改] only closes the buttons so the owner can
// write on. Either way the buttons are replaced so they cannot be tapped again.
func (n *Notifier) onIntakeTap(ctx context.Context, b *bot.Bot, u *models.Update) {
	cq := u.CallbackQuery
	msg := cq.Message.Message
	if cq.Message.Type != models.MaybeInaccessibleMessageTypeMessage || msg == nil || msg.Chat.ID != n.cfg.ChatID || n.cfg.Intake == nil {
		return
	}
	action, runID, ok := ask.ParseIntakeCallback(cq.Data)
	if !ok {
		return
	}
	result := "OK, tell me what to change."
	if action == ask.IntakeSubmit {
		var err error
		if result, err = n.cfg.Intake.Submit(ctx, runID); err != nil {
			n.logf("telegram: submit of %s failed: %v", runID, n.scrub(err))
			_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cq.ID, Text: "Not applied, try again", ShowAlert: true})
			return
		}
	}
	_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cq.ID})
	edited, ok := n.checked(msg.Text + "\n\n" + result)
	if !ok {
		return
	}
	_, err := b.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: msg.Chat.ID, MessageID: msg.ID, Text: edited.String(),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}},
	})
	if err != nil {
		n.logf("telegram: edit message of %s: %v", runID, n.scrub(err))
	}
}
