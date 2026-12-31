package app

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// runWatch builds the Run lifecycle of D-141 from the configuration: silence
// limits, the rerun after a retryable API error and the kept streams. Both harnesses print claude's
// stream-json, so one reader serves them. A zero Config.Run (tests that do
// not set it) leaves silence detection and kept streams off.
func (a *App) runWatch(cfg Config) sched.RunWatch {
	w := sched.RunWatch{
		SilentAfter: cfg.Run.SilentAfter.D(), BashGrace: cfg.Run.SilentBashGrace.D(), KeepOK: cfg.Run.KeepOKStreams,
		Activity: claude.ActivityOf, RetryableEnd: claude.RetryableEnd,
		Delivered: func(j sched.SessionJob) bool { // the Stop hook's check (D-689)
			return claude.Delivered(j.RunDir, api.ResultContext{RunID: j.RunID, Role: api.Role(j.Role), AcceptanceIDs: j.Acceptance})
		},
	}
	w.Windows = a.observeQuota(cfg)
	a.wireVolume(cfg)
	w.VolumeEnd = a.volume.SessionEnd
	w.VolumeText = a.volume.Refused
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

// attachQuotaNotice sends the notice of the usage limit through the owner
// notification path; without notify it stays in the log.
func (a *App) attachQuotaNotice(n *notifywire.Channel) {
	if n != nil && a.quota != nil {
		a.quota.Send = func(ctx context.Context, text string) error { return n.SendText(ctx, text) }
	}
}

// quotaAccount names the Claude account the readings belong to: foreman runs
// one subscription, so the name only keeps the resource id stable (D-515).
const quotaAccount = "default"

// wireQuota restores the last quota reading of each window from the work DB
// and persists every later one, so the home page keeps a reading across
// restarts and deploys (D-515). Failures are logged, never fatal.
func (a *App) wireQuota(ctx context.Context, cfg Config) {
	if a.Stores == nil || a.Stores.Work == nil {
		return
	}
	logf := failure.LogfOr(cfg.Logf)
	q := history.NewQuota(a.Stores.Work)
	rows, err := q.Load(ctx)
	if err != nil {
		logf("quota: load saved readings: %v", err)
	}
	a.Meters.RestoreModel(rows)
	a.Meters.SetModelSink(func(w meter.ModelWindow) {
		if err := q.Save(context.WithoutCancel(ctx), w); err != nil {
			logf("quota: save %s: %v", w.Resource(), err)
		}
	})
}

// observeQuota reads the newest rate_limit_event of a Run's stream into the
// meter store (D-515).
func (a *App) observeQuota(cfg Config) func(runDir string) {
	logf := failure.LogfOr(cfg.Logf)
	return func(runDir string) {
		info, at, ok, err := claude.LastRateLimit(runDir)
		if err != nil {
			logf("quota: read rate limit of %s: %v", runDir, err)
			return
		}
		if !ok {
			return
		}
		if at.IsZero() {
			at = cfg.Clock.Now()
		}
		a.Meters.IngestClaude(quotaAccount, info, at)
	}
}
