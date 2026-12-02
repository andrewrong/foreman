package ops

import "log/slog"

// ConclusionClass is what a completed check run or workflow run conclusion means
// for CI (D-196): every value GitHub documents has one class, and a value it
// adds later is Unknown, never a pass.
type ConclusionClass int

const (
	// ConclUnknown is a value this code does not know; it is treated as not yet reported.
	ConclUnknown ConclusionClass = iota
	// ConclPass: success, neutral, skipped.
	ConclPass
	// ConclFail: failure, timed_out, cancelled, startup_failure.
	ConclFail
	// ConclAction: action_required, a person must approve the run in GitHub.
	ConclAction
	// ConclWaiting: stale or empty, GitHub has not given a result yet.
	ConclWaiting
)

// ClassifyConclusion maps a GitHub conclusion to its class.
func ClassifyConclusion(c string) ConclusionClass {
	switch c {
	case "success", "neutral", "skipped":
		return ConclPass
	case "failure", "timed_out", "cancelled", "startup_failure":
		return ConclFail
	case "action_required":
		return ConclAction
	case "stale", "":
		return ConclWaiting
	}
	return ConclUnknown
}

// noteConclusion logs a conclusion value this code does not know, once per value
// for the life of the process, so a new GitHub value is visible without
// flooding the log on every poll.
func (o *Ops) noteConclusion(source, c string) {
	if ClassifyConclusion(c) != ConclUnknown {
		return
	}
	if _, seen := o.unknown.LoadOrStore(c, true); !seen {
		slog.Warn("forge: unknown CI conclusion treated as not yet reported", "conclusion", c, "source", source)
	}
}
