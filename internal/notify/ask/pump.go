package ask

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/privguard"
)

// Sender carries messages to the owner. Implementations never log message
// text. Every text it takes is privguard.Checked (D-126 3, D-131 3): a raw
// string does not compile. SendAsk gets the ask for its ids and options, the
// checked body, and one checked label per option.
type Sender interface {
	SendAsk(ctx context.Context, a Ask, text privguard.Checked, labels []privguard.Checked) error
	SendText(ctx context.Context, text privguard.Checked) error
}

// ErrPermanent marks a send failure that repeating cannot fix (bot blocked,
// chat not found, a message Telegram refuses): the Sender has logged it once.
// A caller that gets it must not send the same message again; the Pump skips
// that message for good: the Pump marks it failed in the queue, which survives
// a restart (D-199).
var ErrPermanent = errors.New("permanent send failure")

// DefaultEvery is how often the Pump looks for new asks and notices.
const DefaultEvery = 10 * time.Second

// Pump sends open asks and queued notices through Out, outside quiet hours.
// Everything that comes up inside the quiet window waits in the store and goes
// out on the first tick after it ends. A failed send is retried on the next
// tick; nothing is marked sent before the Sender returned nil.
type Pump struct {
	Store Store
	Out   Sender
	// Check makes every message Checked before it goes to Out. Nil, or an
	// error from it, sends nothing and the message is retried on the next tick.
	Check privguard.Checker
	Quiet Quiet
	Clock clock.Clock
	Every time.Duration                    // zero: DefaultEvery
	Logf  func(format string, args ...any) // errors only; may be nil
	// RemindEvery gives how often an unanswered hand-off ask is sent again,
	// read on every tick so a reloaded configuration applies; nil or a value
	// of 0 or less means never (D-265).
	RemindEvery func() time.Duration

	lastErr string
	bad     map[string]bool // asks refused by Validate, logged once
}

// Tick sends what is due and returns how many messages went out.
func (p *Pump) Tick(ctx context.Context) (int, error) {
	if p.Quiet.Active(p.Clock.Now()) {
		return 0, nil
	}
	sent := 0
	asks, err := p.Store.Unsent(ctx)
	if err != nil {
		return sent, err
	}
	for _, a := range asks {
		if p.bad["ask "+a.ID] {
			continue
		}
		if verr := a.Validate(); verr != nil {
			p.refuse(a.ID, verr)
			continue
		}
		text, labels, err := a.CheckedTexts(p.Check)
		if err != nil {
			return sent, fmt.Errorf("check ask %s: %w", a.ID, err)
		}
		from, err := p.Store.AskParts(ctx, a)
		if err != nil {
			return sent, err
		}
		sctx := WithProgress(ctx, from, p.remember(func(done int) error { return p.Store.SetAskParts(ctx, a, done) }))
		err = p.Out.SendAsk(sctx, a, text, labels)
		if errors.Is(err, ErrPermanent) {
			if err := p.Store.MarkAskFailed(ctx, a); err != nil {
				return sent, err
			}
			continue
		}
		if err != nil {
			return sent, fmt.Errorf("send ask %s: %w", a.ID, err)
		}
		if err := p.Store.MarkAskSent(ctx, a); err != nil {
			return sent, err
		}
		sent++
	}
	again, err := p.tickReminders(ctx)
	sent += again
	if err != nil {
		return sent, err
	}
	more, err := p.tickNotices(ctx)
	return sent + more, err
}

// tickReminders sends again every unanswered hand-off ask that is due (D-265),
// with the same buttons. The count and time are recorded after the send, so a
// restart in between at worst repeats one reminder.
func (p *Pump) tickReminders(ctx context.Context) (int, error) {
	if p.RemindEvery == nil {
		return 0, nil
	}
	every := p.RemindEvery()
	if every <= 0 {
		return 0, nil
	}
	asks, err := p.Store.DueReminders(ctx, every)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, a := range asks {
		if verr := a.Validate(); verr != nil {
			p.refuse(a.ID, verr)
			continue
		}
		text, labels, err := a.CheckedTexts(p.Check)
		if err != nil {
			return sent, fmt.Errorf("check reminder of ask %s: %w", a.ID, err)
		}
		err = p.Out.SendAsk(ctx, a, text, labels)
		if errors.Is(err, ErrPermanent) {
			p.logf("notify: reminder of ask %s refused for good: %v", a.ID, err)
			continue
		}
		if err != nil {
			return sent, fmt.Errorf("send reminder of ask %s: %w", a.ID, err)
		}
		if err := p.Store.MarkReminded(ctx, a); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// tickNotices sends the queued notices and returns how many went out.
func (p *Pump) tickNotices(ctx context.Context) (int, error) {
	sent := 0
	notices, err := p.Store.Notices(ctx)
	if err != nil {
		return sent, err
	}
	for _, n := range notices {
		if n.Kind == "handoff" {
			handled, ok, err := p.sendHandoff(ctx, n)
			if err != nil {
				return sent, err
			}
			if ok {
				sent++
			}
			if handled {
				continue
			}
		}
		text, _, err := privguard.CheckText(p.Check, fmt.Sprintf("%s: %s (%s)", n.Kind, n.Msg, n.Subject))
		if err != nil {
			return sent, fmt.Errorf("check notice %d: %w", n.ID, err)
		}
		sctx := WithProgress(ctx, n.Parts, p.remember(func(done int) error { return p.Store.SetNoticeParts(ctx, n.ID, done) }))
		err = p.Out.SendText(sctx, text)
		if errors.Is(err, ErrPermanent) {
			if err := p.Store.MarkNoticeFailed(ctx, n.ID); err != nil {
				return sent, err
			}
			continue
		}
		if err != nil {
			return sent, fmt.Errorf("send notice %d: %w", n.ID, err)
		}
		if err := p.Store.MarkNoticeSent(ctx, n.ID); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// sendHandoff sends the hand-off notice of a requirement as one message with
// the buttons of its open ask (D-271). It reports false, having sent nothing,
// when there is no usable ask: the notice then goes out as plain text. The
// notice row keeps the part progress and the sent marker, so a restart neither
// loses nor repeats the message. handled is false when the plain path must take
// over; sent is true only when a message really went out (a refused one is
// marked failed and left to the ask's reminder).
func (p *Pump) sendHandoff(ctx context.Context, n Notice) (handled, sent bool, err error) {
	a, ok, err := p.Store.HandoffAsk(ctx, n.ReqID)
	if err != nil || !ok {
		return false, false, err
	}
	if a.Validate() != nil {
		return false, false, nil
	}
	_, labels, err := a.CheckedTexts(p.Check)
	if err != nil {
		return false, false, fmt.Errorf("check hand-off ask %s: %w", a.ID, err)
	}
	text, _, err := privguard.CheckText(p.Check, n.Msg)
	if err != nil {
		return false, false, fmt.Errorf("check notice %d: %w", n.ID, err)
	}
	sctx := WithProgress(ctx, n.Parts, p.remember(func(done int) error { return p.Store.SetNoticeParts(ctx, n.ID, done) }))
	err = p.Out.SendAsk(sctx, a, text, labels)
	if errors.Is(err, ErrPermanent) {
		return true, false, p.Store.MarkHandoffFailed(ctx, n.ID, a.ID)
	}
	if err != nil {
		return false, false, fmt.Errorf("send notice %d: %w", n.ID, err)
	}
	return true, true, p.Store.MarkHandoffSent(ctx, n.ID, a.ID)
}

func (p *Pump) refuse(id string, err error) {
	if p.bad == nil {
		p.bad = map[string]bool{}
	}
	if !p.bad[id] {
		p.bad[id] = true
		p.logf("notify: not sending %v", err)
	}
}

// remember turns a store write into the progress report of WithProgress. A
// write that fails is logged; the worst case is one part sent twice.
func (p *Pump) remember(write func(done int) error) func(int) {
	return func(done int) {
		if err := write(done); err != nil {
			p.logf("notify: cannot record sent part %d: %v", done, err)
		}
	}
}

func (p *Pump) logf(format string, args ...any) {
	if p.Logf != nil {
		p.Logf(format, args...)
	}
}

// Run ticks every p.Every on p.Clock until ctx is done. A failing tick is
// logged once for as long as it repeats unchanged.
func (p *Pump) Run(ctx context.Context) {
	every := p.Every
	if every <= 0 {
		every = DefaultEvery
	}
	t := p.Clock.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		_, err := p.Tick(ctx)
		switch {
		case err == nil:
			p.lastErr = ""
		case errors.Is(err, context.Canceled):
			return
		case err.Error() != p.lastErr:
			p.lastErr = err.Error()
			p.logf("notify: %v", err)
		}
		t.Reset(every)
	}
}
