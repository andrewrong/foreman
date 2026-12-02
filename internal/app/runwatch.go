package app

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// runWatch builds the Run lifecycle of D-141 from the configuration: silence
// limits, the rerun after a retryable API error, the kept streams and the
// report of failures that Runs share. Both harnesses print claude's
// stream-json, so one reader serves them. A zero Config.Run (tests that do
// not set it) leaves silence detection and kept streams off.
func (a *App) runWatch(cfg Config) sched.RunWatch {
	a.systemic = &failure.Systemic{Logf: failure.LogfOr(cfg.Logf)}
	w := sched.RunWatch{
		SilentAfter: cfg.Run.SilentAfter.D(), BashGrace: cfg.Run.SilentBashGrace.D(), KeepOK: cfg.Run.KeepOKStreams,
		Activity: claude.ActivityOf, RetryableEnd: claude.RetryableEnd, Failed: a.systemic.Observe,
	}
	if a.breaker != nil { // the usage limit pauses dispatch through the breaker's halt (D-173)
		fallback := cfg.Run.QuotaFallback.D()
		if fallback <= 0 {
			fallback = 30 * time.Minute
		}
		a.quota = &failure.Quota{B: a.breaker, Clock: cfg.Clock, Fallback: fallback, ScarceFor: cfg.Run.QuotaScarceFor.D(), Logf: failure.LogfOr(cfg.Logf)}
		w.QuotaEnd, w.QuotaHit = claude.QuotaEnd, a.quota.Hit
	}
	return w
}

// attachSystemic sends the report of a systemic failure through the owner
// notification path; without notify it stays in the log.
func (a *App) attachSystemic(n *notifyRun) {
	if n != nil && a.systemic != nil {
		a.systemic.Send = func(ctx context.Context, text string) error { return n.sendText(ctx, text) }
	}
	if n != nil && a.quota != nil {
		a.quota.Send = func(ctx context.Context, text string) error { return n.sendText(ctx, text) }
	}
}
