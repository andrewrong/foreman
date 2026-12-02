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
// that message for the rest of the process.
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
		if err := p.Out.SendAsk(ctx, a, text, labels); err != nil {
			return sent, fmt.Errorf("send ask %s: %w", a.ID, err)
		}
		if err := p.Store.MarkAskSent(ctx, a); err != nil {
			return sent, err
		}
		sent++
	}
	notices, err := p.Store.Notices(ctx)
	if err != nil {
		return sent, err
	}
	for _, n := range notices {
		key := fmt.Sprintf("notice %d", n.ID)
		if p.bad[key] {
			continue
		}
		text, _, err := privguard.CheckText(p.Check, fmt.Sprintf("%s: %s (%s)", n.Kind, n.Msg, n.Subject))
		if err != nil {
			return sent, fmt.Errorf("check notice %d: %w", n.ID, err)
		}
		err = p.Out.SendText(ctx, text)
		if errors.Is(err, ErrPermanent) {
			p.skip(key, err)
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

func (p *Pump) refuse(id string, err error) {
	if p.bad == nil {
		p.bad = map[string]bool{}
	}
	if !p.bad[id] {
		p.bad[id] = true
		p.logf("notify: not sending %v", err)
	}
}

// skip drops a message for good (until restart) after a permanent send
// failure; the Sender has logged the cause, so this only keeps the tick from
// trying it again.
func (p *Pump) skip(key string, _ error) {
	if p.bad == nil {
		p.bad = map[string]bool{}
	}
	p.bad[key] = true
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
