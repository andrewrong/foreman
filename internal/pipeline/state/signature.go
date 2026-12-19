package state

import (
	"context"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/pipeline/state/failures"
	"github.com/andrewrong/foreman/internal/privguard"
)

// Redact is privguard.Redact for callers that write findings outside this
// package and may not import privguard themselves (module dependency cap, D-242).
func Redact(s string) string { return privguard.Redact(s) }

// CutFailure and ReasonLine are faillog.Cut and faillog.Reason for lifecycle,
// which is at its module dependency cap (D-539).
func CutFailure(s string, maxRunes int) string { return faillog.Cut(s, maxRunes, 0) }
func ReasonLine(s string, maxRunes int) string { return faillog.Reason(s, maxRunes) }

// FailureDetail and FailureSignature are the pure computations of the leaf
// package decide (D-099); the names stay here for callers.
// FailureDetail is the failing command and the error lines of a log (D-138 1).
func FailureDetail(log string) (command string, lines []string) { return decide.FailureDetail(log) }

func FailureSignature(failingTests []string, logTail string) string {
	return decide.FailureSignature(failingTests, logTail)
}

// The readers of state/failures keep their state.X names for the scheduler and
// the lifecycle (MD-12: fewer imports there).
type FailureLine = failures.Line

const PrivacyCheck = failures.PrivacyCheck

func PrivacyRestatement(ctx context.Context, q failures.Querier, reqID, tail string) ([]string, error) {
	return failures.PrivacyRestatement(ctx, q, reqID, tail)
}
