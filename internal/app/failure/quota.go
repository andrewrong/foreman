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
	// ScarceFor is how long after a pause ends the quota counts as scarce
	// (run.quota_scarce_for, D-210); zero switches the window off.
	ScarceFor time.Duration
	// Send delivers the notice (the notify path); nil keeps it to the log.
	Send func(ctx context.Context, text string) error
	Logf func(format string, args ...any)

	wg sync.WaitGroup

	mu       sync.Mutex
	pausedTo time.Time // end of the latest pause this Quota started (D-210)
	streak   int       // pauses in a row that named no reset time and came while the quota was still scarce
}

// maxBackoff bounds the pause for hits that name no reset time (D-210): the
// fallback doubles with every such hit in a row, never beyond this.
const maxBackoff = 6 * time.Hour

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
	q.mu.Lock()
	streak := 0
	if resetAt.IsZero() {
		// No reset time is known: back off, doubling while the limit keeps
		// coming back within the scarce window of the last pause (D-210).
		streak = 1
		if q.streak > 0 && q.scarceAt(now) {
			streak = q.streak + 1
		}
		d := q.Fallback
		for i := 1; i < streak && d < maxBackoff; i++ {
			d *= 2
		}
		resetAt = now.Add(min(d, max(maxBackoff, q.Fallback)))
	}
	until := resetAt.Add(resumeMargin)
	text := fmt.Sprintf("额度用完，预计 %s 恢复派发", resetAt.Format("15:04"))
	started := q.B.Pause(until, text)
	if started {
		q.pausedTo, q.streak = until, streak
	}
	q.mu.Unlock()
	if !started {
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

// Scarce reports whether the quota counts as scarce: a pause of this Quota
// ended less than ScarceFor ago, so the next limit window may still be nearly
// used up and only P0 and P1 work should take a session (D-210). It is false
// while the pause lasts (everything is held then) and after a restart (the
// state is in memory; the next hit sets it again).
func (q *Quota) Scarce() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.scarceAt(q.Clock.Now())
}

func (q *Quota) scarceAt(now time.Time) bool {
	return q.ScarceFor > 0 && !q.pausedTo.IsZero() && !now.Before(q.pausedTo) && now.Before(q.pausedTo.Add(q.ScarceFor))
}

func (q *Quota) logf(format string, args ...any) {
	if q.Logf != nil {
		q.Logf(format, args...)
	}
}
