package state

import (
	"context"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/pipeline/state/failures"
	"github.com/andrewrong/foreman/internal/privguard"
)

// Repeat guard values (state-machine.yaml, dim repeat): the failure signature
// of an l1_fail / check_fail event is new in the requirement, or was seen
// before (D-138 1).
const (
	RepeatNew  = "new"
	RepeatSeen = "seen"
	// RepeatHeld is a failure with the signature of the foreman defect a
	// requirement was resumed from: the foreman fix did not help (D-138 2).
	RepeatHeld = "held"
	// RepeatPrivacy is a privguard refusal of a file and rule the requirement
	// was already refused for: another coder attempt cannot fix it without the
	// owner (D-160).
	RepeatPrivacy = "privacy"
)

// FailureReason and FailureSignature are the pure computations of the leaf
// package decide (D-099); the names stay here for callers.
func FailureReason(logTail string) string { return decide.FailureReason(logTail) }

// FailureDetail is the failing command and the error lines of a log (D-138 1).
func FailureDetail(log string) (command string, lines []string) { return decide.FailureDetail(log) }

func FailureSignature(failingTests []string, logTail string) string {
	return decide.FailureSignature(failingTests, logTail)
}

// repeatOf computes the repeat guard of an l1_fail / check_fail event from
// the findings already stored for the requirement. The event's own text goes
// through the same redaction and cut as the finding it is about to become, so
// both sides of the comparison see the same text.
func (c *txc) repeatOf() (string, error) {
	prior, err := failures.Of(c.ctx, c.tx, c.req.id)
	if err != nil {
		return "", err
	}
	tests := make([]string, 0, len(c.ev.FailingTests))
	for _, t := range c.ev.FailingTests {
		tests = append(tests, privguard.Redact(t))
	}
	sig := FailureSignature(tests, decide.TailLines(privguard.Redact(c.ev.LogTail)))
	c.failSig = sig
	if f := c.req.foreman; f != nil && f.Resumed && f.Signature == sig {
		return RepeatHeld, nil
	}
	if len(tests) > 0 && tests[0] == failures.PrivacyCheck {
		// Every privguard refusal opens with the same line, so the signature
		// cannot tell two refusals apart: compare the files and rules instead.
		earlier := failures.LivePrivacyTails(prior)
		tail := decide.TailLines(privguard.Redact(c.ev.LogTail))
		if reps := privguard.Repeats(earlier, tail); len(reps) > 0 {
			c.repeatSig = sig
			if c.ev.Ask == nil {
				c.ev.Ask = failures.PrivacyAsk(c.step.id, reps)
			}
			if c.ev.Detail == "" {
				c.ev.Detail = "privguard refused the same file and rule again"
			}
			return RepeatPrivacy, nil
		}
		return RepeatNew, nil
	}
	for _, p := range prior {
		if p.Signature == sig {
			c.repeatSig = sig
			return RepeatSeen, nil
		}
	}
	return RepeatNew, nil
}

// The readers of state/failures keep their state.X names for the scheduler and
// the lifecycle (MD-12: fewer imports there).
type FailureLine = failures.Line

const PrivacyCheck = failures.PrivacyCheck

func RequirementFailures(ctx context.Context, q failures.Querier, reqID string) ([]FailureLine, error) {
	return failures.Of(ctx, q, reqID)
}

func PrivacyRestatement(ctx context.Context, q failures.Querier, reqID, tail string) ([]string, error) {
	return failures.PrivacyRestatement(ctx, q, reqID, tail)
}
