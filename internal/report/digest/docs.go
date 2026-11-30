package digest

import (
	"fmt"
	"strings"
)

// DocStatus is what the digest says about foreman's own documents (D-143).
// The composition root reads it from the tracked branch; this package only
// shows it, and only when there is something to say.
type DocStatus struct {
	// Lag is the number of merges on the tracked branch since the last
	// commit that touched docs/dev/plan.md: the compaction that is due.
	Lag int
	// Drift lists documents that name a missing path or a superseded
	// decision (spec/lint DocDrift), one message each.
	Drift []string
}

// docsText is the "文档" section; empty when plan.md is current and nothing
// drifted, so a quiet day adds nothing to the digest.
func docsText(s *DocStatus) string {
	if s == nil || (s.Lag <= 0 && len(s.Drift) == 0) {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n文档\n")
	if s.Lag > 0 {
		fmt.Fprintf(&b, "  plan.md 落后 %d 次合并\n", s.Lag)
	}
	section(&b, "文档与代码脱节", len(s.Drift), func(i int) string { return oneLine(s.Drift[i], 160) })
	return b.String()
}
