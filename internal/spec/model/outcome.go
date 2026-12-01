package model

import "errors"

// Error classes of a stage handler call (D-151). The handler tags the errors it
// knows are not transient; sched, the single place that turns a handler error
// into an event, treats every untagged error as transient.
//
//   - transient (network, timeout, rate limit, git lock contention): the
//     event is tick_error, which becomes infra with the backoff when the same
//     error comes twice.
//   - needs action (missing toolchain, bad or inconsistent config, no pull
//     request at merge, a privacy or body check that cannot pass, a branch
//     changed outside foreman): the event is needs_action, an immediate hold
//     whose reason names what to fix.
//
// A push refused as non-fast-forward is settled inside the integrate stage,
// which owns the git handle (fetch; fast-forward when the remote tip is a
// descendant of the local one; otherwise needs action); sched never sees git.
type ActionError struct {
	Reason string // Chinese: what the owner has to fix
	Err    error
}

func (e *ActionError) Error() string { return e.Reason + ": " + e.Err.Error() }
func (e *ActionError) Unwrap() error { return e.Err }

// NeedsAction tags err as one only a person can fix; reason is shown to the
// owner in Chinese and names what to change.
func NeedsAction(reason string, err error) error { return &ActionError{Reason: reason, Err: err} }

// ActionReason returns the reason of a needs-action error anywhere in err's chain.
func ActionReason(err error) (string, bool) {
	var a *ActionError
	if errors.As(err, &a) {
		return a.Reason, true
	}
	return "", false
}

// Outcome is what one handler call of a step produced: an event, nothing yet
// (the handler waits on something outside, try again next Tick), or an error
// that sched turns into an event. The error is never returned on its own, so a
// handler error cannot leave a step without a transition (D-151).
type Outcome struct {
	Event *Event
	Err   error
	// Idle marks a call that did no work: the Gate asked to wait, the poll throttle skipped the
	// forge, the breaker is open. Only a call that worked clears the repeat count of handler
	// errors; an idle one leaves it unchanged (D-193).
	Idle bool
}
