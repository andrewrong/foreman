package ask

import "context"

type progressKey struct{}

type progress struct {
	from   int
	report func(done int)
}

// WithProgress tells a Sender that the message about to go out was already
// delivered up to part from (zero: nothing yet), and where to report each
// further part once it is accepted. A message that does not fit one Telegram
// message goes out as several parts; with this a retry after a transient
// failure, or after a restart, resumes at the next part instead of sending the
// delivered ones again (D-199).
func WithProgress(ctx context.Context, from int, report func(done int)) context.Context {
	return context.WithValue(ctx, progressKey{}, progress{from: from, report: report})
}

// ProgressFrom returns how many parts of the message are already delivered and
// the function to report one more. Without WithProgress: zero and a no-op.
func ProgressFrom(ctx context.Context) (int, func(done int)) {
	p, ok := ctx.Value(progressKey{}).(progress)
	if !ok || p.report == nil {
		return 0, func(int) {}
	}
	return p.from, p.report
}
