package rows

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// MaxInfraNote bounds the note of an infra run in bytes: room for the exit
// reason plus the 4096-byte output tail of D-200.
const MaxInfraNote = 5000

// OutcomeOf maps an event to E-RUN.outcome.
func OutcomeOf(name string) string {
	switch name {
	case model.EventCheckFail, model.EventL1Fail:
		return "check_failed"
	case model.EventReviewChanges:
		return "review_changes"
	case model.EventSpecConflict, model.EventForemanDefect: // no run outcome of its own: the note says foreman_defect
		return "spec_conflict"
	case model.EventInfra, model.EventDeadlinePassed, model.EventSessionSilent, model.EventNeedsAction, model.EventTickError:
		return "infra"
	case model.EventBadResult:
		return "bad_result"
	}
	return "ok"
}

// RunNote is E-RUN.note: the session's own note, and for a bad_result the
// detail, so that what the session said about an unusable result shows in
// status and the issue log.
func RunNote(ev model.Event) string {
	if OutcomeOf(ev.Name) == "infra" {
		_, note := InfraRecord(ev, false)
		return note
	}
	if ev.Name == model.EventBadResult && ev.Detail != "" {
		if ev.Note == "" {
			return ev.Detail
		}
		return ev.Detail + " | note: " + ev.Note
	}
	return ev.Note
}

// InfraRecord is the kind and the run note of an infra-outcome event: the one
// place both are decided. outOfTurns says the machine read the event as
// max_turns (D-251), which is not a crash. session_silent keeps its Detail as
// the note: the next Run of the step is told (Brief.Hint).
func InfraRecord(ev model.Event, outOfTurns bool) (kind, note string) {
	if ev.Name == model.EventSessionSilent {
		return "silent", ev.Detail
	}
	kind = InfraKind(ev)
	if outOfTurns {
		kind = InfraMaxTurns
	}
	return kind, InfraNote(ev, kind)
}

// DrainNote is the run note app writes before the drain kills a session; a run
// that then ends on infra counts no failure (D-658).
const DrainNote = InfraDrain + ": ended by the deploy/restart drain, resumes after the switch"

// Infra kinds (D-277): what an infra run ended on, the first word of its note.
const (
	InfraQuota            = "quota"
	InfraTranscriptLost   = "transcript_lost"
	InfraDrain            = "drain" // the deploy/restart drain ended the session (D-658)
	InfraMaxTurns         = "max_turns"
	InfraL0Timeout        = "l0_timeout"
	InfraToolchainMissing = "toolchain_missing"
	InfraTimeout          = "timeout"
	InfraCrash            = "crash"
	InfraOther            = "other"
)

// Patterns of the text of an infra event, compiled once (MD-13 allows
// package-level regexps); InfraKind tries them in this order.
var (
	reTranscriptLost   = regexp.MustCompile(`(?i)no conversation found`)
	reMaxTurns         = regexp.MustCompile(`(?i)maximum number of turns|error_max_turns|reached max(imum)? turns`)
	reL0Timeout        = regexp.MustCompile(`(?i)l0 command .{0,80}timed out|l0_budget\.timeout`)
	reToolchainMissing = regexp.MustCompile(`(?i)\bmise\b.{0,80}(not found|not installed|not trusted|missing|no such file)|(command|executable file|toolchain) not found|toolchain.{0,40}(missing|not installed)`)
	reTimeout          = regexp.MustCompile(`(?i)timed out|deadline`)
	reCrash            = regexp.MustCompile(`(?i)session exited with code|killed by a signal|ended without`)
)

// InfraKind classes an infra-outcome event by what it says (D-277). A session
// failure's quota class (D-200) wins over whatever its output tail mentions.
func InfraKind(ev model.Event) string {
	if strings.Contains(ev.Detail, "("+string(model.FailQuota)+")") {
		return InfraQuota
	}
	if ev.Name == model.EventDeadlinePassed {
		return InfraTimeout
	}
	text := ev.Detail + "\n" + ev.Note
	switch {
	case reTranscriptLost.MatchString(text):
		return InfraTranscriptLost
	case reMaxTurns.MatchString(text):
		return InfraMaxTurns
	case reL0Timeout.MatchString(text):
		return InfraL0Timeout
	case reToolchainMissing.MatchString(text):
		return InfraToolchainMissing
	case reTimeout.MatchString(text):
		return InfraTimeout
	case reCrash.MatchString(text):
		return InfraCrash
	}
	return InfraOther
}

// InfraNote is the run note of an infra-outcome event (D-277): "<kind>: " and
// the event's own Note (a session failure keeps its exit reason and output
// tail, D-200) or else its Detail, so no infra run ends without a reason;
// redacted (C-09) and cut to MaxInfraNote bytes.
func InfraNote(ev model.Event, kind string) string {
	body := ev.Note
	if body == "" {
		body = ev.Detail
	}
	note := state.Redact(kind + ": " + body)
	if len(note) > MaxInfraNote {
		note = note[:MaxInfraNote]
		for !utf8.ValidString(note) {
			note = note[:len(note)-1]
		}
		note = strings.TrimRight(note, " ")
	}
	return note
}
