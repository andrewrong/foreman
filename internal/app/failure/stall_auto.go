package failure

import (
	"context"
	"path"
	"strings"
)

// Judge decides the mechanical case of a CI hand-off without a model (D-427).
type Judge interface {
	// Unrelated says whether the failing tests of the requirement's last CI
	// failure are untouched by its diff.
	Unrelated(ctx context.Context, req string) (bool, error)
	// MainAdvanced says whether the default branch has moved past what the
	// requirement's branch contains.
	MainAdvanced(ctx context.Context, req string) (bool, error)
}

// Untouched reports whether no failing test belongs to a file the diff changed.
// A test belongs to a changed file when its name contains the file's stem or
// its directory (a Go package path), the loose match that errs towards "touched"
// so that the retry is only taken when the failure is clearly not the diff's.
// No failing tests at all is not "untouched": nothing says what failed.
func Untouched(failing, changed []string) bool {
	if len(failing) == 0 {
		return false
	}
	for _, f := range changed {
		stem := strings.TrimSuffix(path.Base(f), path.Ext(f))
		stem = strings.TrimSuffix(strings.TrimSuffix(stem, "_test"), ".test")
		dir := path.Dir(f)
		for _, t := range failing {
			if (stem != "" && len(stem) >= 3 && strings.Contains(strings.ToLower(t), strings.ToLower(stem))) || (dir != "." && strings.Contains(t, dir)) {
				return false
			}
		}
	}
	return true
}

// retried records, once per requirement and failure signature, that the
// program retried it; the same signature failing again goes to its actor.
func retryKey(req, sig string) string { return "stall_auto/" + req + "/" + sig }

// tryAuto retries a CI hand-off whose failure signature is unrelated to the
// diff and whose base has advanced. It reports whether the stall was handled.
func (s Stalls) tryAuto(ctx context.Context, st Stall) bool {
	if !s.AutoRetry || s.Judge == nil || s.Retry == nil || !st.CIFailure || st.Signature == "" {
		return false
	}
	if s.meta(ctx, retryKey(st.Req, st.Signature)) != "" {
		return false
	}
	un, err := s.Judge.Unrelated(ctx, st.Req)
	if err != nil || !un {
		return false
	}
	adv, err := s.Judge.MainAdvanced(ctx, st.Req)
	if err != nil || !adv {
		return false
	}
	s.setMeta(ctx, retryKey(st.Req, st.Signature), s.Clock.Now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00"))
	if err := s.Retry(ctx, st.Req, st.AskID); err != nil {
		s.logf("stall auto retry %s: %v", st.Req, err)
		return false
	}
	s.logf("stall: %s retried once on the advanced base (signature %s)", st.Req, st.Signature)
	return true
}
