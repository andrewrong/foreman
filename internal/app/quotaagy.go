package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// agyEvery is how often foremand asks agy for its quota, and how old a reading
// may get before a status request triggers a poll (D-521).
const agyEvery = 15 * time.Minute

// agyRetry is the wait after a transient failure; a lasting one (agy missing,
// too old, API-key login) waits a full agyEvery.
const agyRetry = 2 * time.Minute

// AgyUsage polls the Antigravity CLI for its per-model-group quota and merges
// it into the model quota as harness "agy" (D-521). It records nothing when agy
// cannot report, and logs each cause once.
type AgyUsage struct {
	app     *App
	consult agy.Consult
	clk     clock.Clock
	logf    func(string, ...any)

	mu       sync.Mutex
	nextAt   time.Time // no attempt before this
	inflight bool
	warned   map[string]bool
}

// UseAgyUsage wires the poller; the daemon calls Tick every loop tick and
// ResourceStatus calls Request.
func (a *App) UseAgyUsage(c agy.Consult, clk clock.Clock, logf func(string, ...any)) *AgyUsage {
	a.agyUsage = &AgyUsage{app: a, consult: c, clk: clk, logf: logf, warned: map[string]bool{}}
	return a.agyUsage
}

// fresh tells whether an agy reading younger than agyEvery exists.
func (p *AgyUsage) fresh() bool {
	for _, w := range p.app.Meters.ModelWindows() {
		if w.Harness == "agy" && p.clk.Now().Sub(w.MeasuredAt) < agyEvery {
			return true
		}
	}
	return false
}

// Request polls in the background when the reading is missing or older than
// agyEvery and no attempt is waiting out its backoff. The returned channel
// closes when the attempt ends (already closed when none starts).
func (p *AgyUsage) Request(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	p.mu.Lock()
	if p.inflight || p.clk.Now().Before(p.nextAt) || p.fresh() {
		p.mu.Unlock()
		close(done)
		return done
	}
	p.inflight = true
	p.mu.Unlock()
	go func() {
		defer close(done)
		p.poll(context.WithoutCancel(ctx))
	}()
	return done
}

func (p *AgyUsage) poll(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute) // real-clock: bounds a hung agy process
	defer cancel()
	readings, err := p.consult.Usage(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inflight = false
	now := p.clk.Now()
	var un *agy.UnavailableError
	switch {
	case errors.As(err, &un):
		p.nextAt = now.Add(agyEvery)
		p.warnOnce(un.Reason)
		return
	case err != nil:
		p.nextAt = now.Add(agyRetry)
		p.warnOnce("poll failed: " + err.Error())
		return
	}
	p.nextAt = now.Add(agyEvery)
	for _, r := range readings {
		// The model group is the account, so two groups never merge into one
		// window; the window stays "5h" or "7d" like claude's.
		p.app.Meters.ObserveModel(meter.ModelWindow{Harness: "agy", Account: r.Group, Window: r.Window,
			UsedPct: r.UsedPct, ResetsAt: r.ResetsAt, MeasuredAt: now, Status: "allowed"})
	}
}

func (p *AgyUsage) warnOnce(cause string) {
	if p.warned[cause] || p.logf == nil {
		return
	}
	p.warned[cause] = true
	p.logf("quota: agy usage: %s", cause)
}
