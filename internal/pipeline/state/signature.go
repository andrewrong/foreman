package state

import (
	"context"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/pipeline/state/failures"
	"github.com/andrewrong/privguard"
)

// Redact is privguard.Redact for callers that write findings outside this
// package and may not import privguard themselves (module dependency cap, D-242).
func Redact(s string) string { return privguard.Redact(s) }

// CutFailure and ReasonLine are faillog.Cut and faillog.Reason for lifecycle,
// which is at its module dependency cap (D-539).
func CutFailure(s string, maxRunes int) string { return faillog.Cut(s, maxRunes, 0) }
func ReasonLine(s string, maxRunes int) string { return faillog.Reason(s, maxRunes) }

// The readers of state/failures keep their state.X names for the scheduler and
// the lifecycle (MD-12: fewer imports there).
type FailureLine = failures.Line

const PrivacyCheck = failures.PrivacyCheck

func PrivacyRestatement(ctx context.Context, q failures.Querier, reqID, tail string) ([]string, error) {
	return failures.PrivacyRestatement(ctx, q, reqID, tail)
}
