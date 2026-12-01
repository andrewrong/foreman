package failure

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Quota is sched.RunWatch.QuotaHit (D-173): a session ended on the usage limit
// of the model subscription. That is not a failure of the step or of foreman,
// so nothing is counted and nobody is asked; all dispatch pauses until the
// limit resets, and the owner is told once per pause. It reuses the global
// breaker's halt (D-110 1) with a time limit instead of a manual reset.
type Quota struct {
	B     *Breaker
	Clock clock.Clock
	// Fallback is how long to pause when the message names no reset time
	// (run.quota_fallback).
	Fallback time.Duration
	// Send delivers the notice (the notify path); nil keeps it to the log.
	Send func(ctx context.Context, text string) error
	Logf func(format string, args ...any)

	wg sync.WaitGroup
}

// resumeMargin is added to the reset time so that the first session of the new
// window is not started on the second the limit lifts.
const resumeMargin = time.Minute

// Wait blocks until the notices sent so far are delivered (tests, shutdown).
func (q *Quota) Wait() { q.wg.Wait() }

// Hit pauses dispatch until resetAt (zero: now plus Fallback) and sends the
// notice when this started the pause, so that the sessions that ended on the
// same limit together send one.
func (q *Quota) Hit(ctx context.Context, resetAt time.Time) {
	now := q.Clock.Now()
	if resetAt.IsZero() {
		resetAt = now.Add(q.Fallback)
	}
	until := resetAt.Add(resumeMargin)
	text := fmt.Sprintf("额度用完，预计 %s 恢复派发", resetAt.Format("15:04"))
	if !q.B.Pause(until, text) {
		return
	}
	if q.Send == nil {
		q.logf("model usage limit (not sent, notify is off): %s", text)
		return
	}
	ctx = context.WithoutCancel(ctx)
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		if err := q.Send(ctx, text); err != nil {
			q.logf("usage limit notice not sent: %v", err)
		}
	}()
}

func (q *Quota) logf(format string, args ...any) {
	if q.Logf != nil {
		q.Logf(format, args...)
	}
}
