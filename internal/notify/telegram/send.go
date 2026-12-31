package telegram

// The sender boundary (D-199): every outbound message goes through deliver,
// which is the one place that knows Telegram's real limits. Callers hand over
// any text; they never see "message is too long" or a flood-control error.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

const (
	// maxMessageUnits is sendMessage's text limit, counted in UTF-16 code units.
	maxMessageUnits = 4096
	// partBudget is the text one part may hold; the rest of the limit is the
	// "（i/n）" header and a safety margin.
	partBudget = 3900
	// maxParts caps how many messages one text may become.
	maxParts = 4
	// maxCallbackBytes is the limit of a button's callback_data.
	maxCallbackBytes = 64
	// maxAnswerUnits is the limit of the text of answerCallbackQuery.
	maxAnswerUnits = 200
	// maxAttempts bounds the sends of one message (first try included).
	maxAttempts = 4
	// maxRetryAfter is the longest flood wait the sender sits out; a longer
	// one is returned as a transient error so the next tick tries again.
	maxRetryAfter = 60 * time.Second

	defaultMinInterval = time.Second
	defaultBackoff     = time.Second

	truncatedTail = "…已截断，完整内容：foreman status"
)

// units counts s in UTF-16 code units, the way Telegram counts message length.
func units(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// cutUnits splits s after at most n UTF-16 units, on a rune boundary.
func cutUnits(s string, n int) (head, rest string) {
	used := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if used+w > n {
			return s[:i], s[i:]
		}
		used += w
	}
	return s, ""
}

// clip cuts s to at most n units, for fields that cannot be split.
func clip(s string, n int) string {
	if units(s) <= n {
		return s
	}
	head, _ := cutUnits(s, n-1)
	return head + "…"
}

// fitOne makes text fit one message: too long text is cut and says where the
// whole is.
func fitOne(text string) string {
	text = strings.ToValidUTF8(text, "�")
	if units(text) <= maxMessageUnits {
		return text
	}
	head, _ := cutUnits(text, partBudget-units(truncatedTail)-1)
	return head + "\n" + truncatedTail
}

// splitMessage cuts text into messages of at most partBudget units on line
// boundaries (a single longer line is cut where it must be). More than
// maxParts parts are cut off with the truncation note on the last one.
func splitMessage(text string) []string {
	text = strings.ToValidUTF8(text, "�")
	if units(text) <= maxMessageUnits {
		return []string{text}
	}
	var parts []string
	var cur strings.Builder
	curU := 0
	flush := func() {
		if s := strings.TrimRight(cur.String(), "\n"); strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
		cur.Reset()
		curU = 0
	}
	for _, line := range strings.SplitAfter(text, "\n") {
		for units(line) > partBudget {
			flush()
			var head string
			head, line = cutUnits(line, partBudget)
			parts = append(parts, head)
		}
		if curU+units(line) > partBudget {
			flush()
		}
		cur.WriteString(line)
		curU += units(line)
	}
	flush()
	if len(parts) > maxParts {
		parts = parts[:maxParts]
		head, _ := cutUnits(parts[maxParts-1], partBudget-units(truncatedTail)-1)
		parts[maxParts-1] = strings.TrimRight(head, "\n") + "\n" + truncatedTail
	}
	return parts
}

// deliver sends text as one or more messages, in order. markup (buttons)
// goes on the last part. When the context carries ask.WithProgress, parts
// already delivered are skipped and each accepted part is reported, so a retry
// resumes at the next part. A permanent failure is logged once and returned
// wrapping ask.ErrPermanent; a transient one is returned after the bounded
// retries.
func (n *Notifier) deliver(ctx context.Context, text string, markup models.ReplyMarkup) error {
	if strings.TrimSpace(text) == "" {
		return n.permanent(errors.New("empty message"))
	}
	if err := checkMarkup(markup); err != nil {
		return n.permanent(err)
	}
	parts := splitMessage(text)
	from, report := ask.ProgressFrom(ctx)
	n.sendMu.Lock()
	defer n.sendMu.Unlock()
	for i := max(from, 0); i < len(parts); i++ {
		part := parts[i]
		if len(parts) > 1 {
			part = fmt.Sprintf("（%d/%d）\n%s", i+1, len(parts), part)
		}
		p := &bot.SendMessageParams{ChatID: n.cfg.ChatID, Text: part}
		if i == len(parts)-1 {
			p.ReplyMarkup = markup
		}
		if err := n.sendOne(ctx, p); err != nil {
			return err
		}
		report(i + 1)
	}
	return nil
}

// checkMarkup refuses buttons Telegram would reject: callback_data over 64 bytes.
func checkMarkup(m models.ReplyMarkup) error {
	kb, ok := m.(*models.InlineKeyboardMarkup)
	if !ok {
		return nil
	}
	for _, row := range kb.InlineKeyboard {
		for _, b := range row {
			if len(b.CallbackData) > maxCallbackBytes {
				return fmt.Errorf("callback data of %d bytes, limit %d", len(b.CallbackData), maxCallbackBytes)
			}
		}
	}
	return nil
}

// sendOne sends one message with the retry rules: 429 waits retry_after,
// 5xx and network errors back off, other 4xx are permanent.
func (n *Notifier) sendOne(ctx context.Context, p *bot.SendMessageParams) error {
	var last error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := n.pace(ctx); err != nil {
			return err
		}
		_, err := n.bot.SendMessage(ctx, p)
		// The interval runs from the answer, not from the start of the request: Telegram
		// counts the moment the request arrives, which lies somewhere inside the call,
		// so a stamp taken before it could let the next request arrive early.
		n.last = n.clk().Now()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return n.scrub(err)
		}
		last = n.scrub(err)
		var tooMany *bot.TooManyRequestsError
		var wait time.Duration
		switch {
		case errors.As(err, &tooMany):
			wait = time.Duration(max(tooMany.RetryAfter, 1)) * time.Second
			if wait > maxRetryAfter {
				return last
			}
		case isPermanent(err):
			return n.permanent(err)
		default:
			wait = n.backoff() << attempt
		}
		if attempt < maxAttempts-1 {
			if err := n.sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
	return last
}

// isPermanent reports a failure that repeating cannot fix: a 4xx other than 429.
func isPermanent(err error) bool {
	var migrate *bot.MigrateError
	return errors.Is(err, bot.ErrorBadRequest) || errors.Is(err, bot.ErrorForbidden) ||
		errors.Is(err, bot.ErrorUnauthorized) || errors.Is(err, bot.ErrorNotFound) ||
		errors.Is(err, bot.ErrorConflict) || errors.As(err, &migrate)
}

// permanent logs a permanent failure once (while it repeats unchanged) and
// returns it wrapping ask.ErrPermanent so callers do not retry it.
func (n *Notifier) permanent(err error) error {
	err = n.scrub(err)
	line := "telegram: not sent, permanent failure (not retried): " + err.Error()
	n.mu.Lock()
	repeat := line == n.lastPerm
	n.lastPerm = line
	n.mu.Unlock()
	if !repeat {
		n.logf("%s", line)
	}
	return fmt.Errorf("%w: %s", ask.ErrPermanent, err.Error())
}

// pace holds a send back until minInterval has passed since the last answer
// (Telegram allows about one message per second to a chat).
func (n *Notifier) pace(ctx context.Context) error {
	if n.last != (time.Time{}) {
		if d := n.last.Add(n.minInterval()).Sub(n.clk().Now()); d > 0 {
			if err := n.sleep(ctx, d); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n *Notifier) sleep(ctx context.Context, d time.Duration) error {
	t := n.clk().NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

func (n *Notifier) minInterval() time.Duration {
	if n.cfg.MinInterval != 0 {
		return n.cfg.MinInterval
	}
	return defaultMinInterval
}

func (n *Notifier) backoff() time.Duration {
	if n.cfg.Backoff > 0 {
		return n.cfg.Backoff
	}
	return defaultBackoff
}

// editText replaces a message's text, cut to fit one message, and its buttons.
func (n *Notifier) editText(ctx context.Context, b *bot.Bot, chat int64, id int, text string, buttons ...[]models.InlineKeyboardButton) error {
	_, err := b.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: chat, MessageID: id, Text: fitOne(text),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: append([][]models.InlineKeyboardButton{}, buttons...)}, // empty, not missing
	})
	return n.scrub(err)
}
