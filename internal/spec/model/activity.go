package model

import "time"

// Activity is what the scheduler learns from a live session's event stream to
// judge whether it went silent (D-141 2). The harness adapter reads it; the
// scheduler only compares it with its own clock.
type Activity struct {
	// LastEventAt is the latest timestamp any event of the stream carries;
	// zero when none does (only some events carry one).
	LastEventAt time.Time
	// Last summarises the last event of the stream in one short line.
	Last string
	// PendingBashTimeout is the largest timeout parameter among the Bash
	// tool calls that have not returned yet; zero when none is pending or
	// the pending call set no timeout.
	PendingBashTimeout time.Duration
}
