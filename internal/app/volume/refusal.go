package volume

import (
	"context"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// refusedPath finds an absolute path on a line of a session's stream that
// also says "operation not permitted" (what the session could not open).
var refusedPath = regexp.MustCompile(`(?i)(/[^\s"'\\:]+)[^\n]*operation not permitted|operation not permitted[^\n]*?(/[^\s"'\\:]+)`)

// SessionEnd is the scheduler's question after a session ended without output
// (RunWatch.VolumeEnd): did it end on a refusal, and is the daemon itself,
// outside the sandbox, denied too? Only then it is volume loss (D-542 1).
func (m *Monitor) SessionEnd(ctx context.Context, runDir string) (string, bool) {
	tail, _, _ := model.SessionTail(runDir)
	return m.Refused(ctx, tail)
}

// Refused is the same question for any failure text (RunWatch.VolumeText):
// a stage error or an L0 infra detail. It is volume loss when the text says
// "operation not permitted" and the daemon's own direct probe is denied too (a
// loss already declared does not widen this: a genuine failure, such as a
// failing test, is never taken for the volume). Nil-safe.
func (m *Monitor) Refused(ctx context.Context, text string) (string, bool) {
	if m == nil {
		return "", false
	}
	if !strings.Contains(strings.ToLower(text), "operation not permitted") {
		return "", false
	}
	var path string
	if f := refusedPath.FindAllStringSubmatch(text, -1); len(f) > 0 {
		path = f[len(f)-1][1] + f[len(f)-1][2]
	}
	if !m.Confirm(ctx, path, "open") {
		return "", false
	}
	return "operation not permitted at " + state.Redact(path), true
}
