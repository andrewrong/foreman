package rows

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// RunWatch configures the Run lifecycle (D-141): silent sessions, the rerun
// after a retryable API error, failure reports and kept streams. The zero
// value switches all of it off.
type RunWatch struct {
	// SilentAfter is how long stdout.log may stay unchanged; zero disables
	// silence detection. BashGrace is added to the timeout of a pending Bash
	// call, which may legitimately keep the stream quiet for that long.
	SilentAfter, BashGrace time.Duration
	// Activity reads what a live session's stream shows (the harness adapter).
	Activity func(runDir string) (model.Activity, error)
	// Delivered says whether a live coder or reviewer session has ended its
	// last turn with a result.json that passes the result check (the harness
	// adapter, D-689); such a session is ended after a short grace.
	Delivered func(job SessionJob) bool
	// RetryableEnd says whether a session that left no result ended on a
	// retryable API error (the harness adapter); reason is the error line.
	RetryableEnd func(runDir string) (reason string, ok bool)
	// QuotaEnd says whether a session that left no result ended on the usage
	// limit of the model subscription, and when it resets (zero: unknown); now
	// resolves a clock time (the harness adapter, D-173).
	QuotaEnd func(runDir string, now time.Time) (resetAt time.Time, ok bool)
	// QuotaHit is told of such a session: it pauses all model dispatch until
	// resetAt (or for a fallback when zero) and tells the owner once.
	QuotaHit func(ctx context.Context, resetAt time.Time)
	// VolumeEnd says whether a session that left no result ended because the
	// OS denied foreman the volume it works on (D-542): the adapter reads the
	// stream and confirms by a direct probe outside the session's sandbox. why
	// is the refusal, redacted.
	VolumeEnd func(ctx context.Context, runDir string) (why string, ok bool)
	// VolumeText is the same question for a stage that is not a session (L0
	// check, merge, session repo setup): text is what it failed with. A stage
	// that failed for a confirmed volume loss is requeued, not failed.
	VolumeText func(ctx context.Context, text string) (why string, ok bool)
	// Windows reads the quota windows the session's stream reports (the harness
	// adapter, D-515); the scheduler calls it when the stream of a live session
	// has grown, and once when the session has ended.
	Windows func(runDir string)
	// KeepOK is how many streams of Runs that ended well are kept (D-141 5).
	KeepOK int
}

// SilentNotePrefix starts the note of a Run that was ended for going silent;
// the next Run of the step is told the rest (Brief.Hint).
const SilentNotePrefix = "previous attempt went silent after "
