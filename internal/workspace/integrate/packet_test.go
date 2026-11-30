package integrate

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func frobnicate(mid string) string {
	var b strings.Builder
	b.WriteString("package lib\n\nfunc Frobnicate() int {\n")
	for i := 0; i < 30; i++ {
		line := fmt.Sprintf("\tv%d := %d\n", i, i)
		if i == 15 {
			line = "\t" + mid + "\n"
		}
		b.WriteString(line)
	}
	b.WriteString("\treturn 0\n}\n")
	return b.String()
}

// test:review-packet-complete (D-155): the packet carries the stat, the whole
// changed function as diff context, and the lines outside the changed files
// that use the changed symbol; the base is the last reviewed head, so only
// the increment is in it.
func TestReviewPacketComplete(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"lib.go": frobnicate("mid := 15"), "use.go": "package lib\n\nvar _ = Frobnicate()\n"}, "first")
	first := w.fetchStep("foreman/r1", "S1")
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"lib.go": frobnicate("mid := 99")}, "second")
	head := w.fetchStep("foreman/r1", "S1")

	p := w.integ.ReviewPacket(ctx, first, head, 100<<10)
	if !strings.Contains(p.Stat, "lib.go") || strings.Contains(p.Stat, "use.go") {
		t.Errorf("stat should list only the increment:\n%s", p.Stat)
	}
	if p.Mode != "whole changed functions" || !strings.Contains(p.Diff, "func Frobnicate() int {") || !strings.Contains(p.Diff, "v29 := 29") || !strings.Contains(p.Diff, "+\tmid := 99") {
		t.Errorf("mode %q; diff lacks the whole function:\n%s", p.Mode, p.Diff)
	}
	if !strings.Contains(p.Refs, "Frobnicate") || !strings.Contains(p.Refs, "use.go:3:var _ = Frobnicate()") {
		t.Errorf("refs lack the use outside the changed files:\n%s", p.Refs)
	}
	if strings.Contains(p.Refs, "lib.go") {
		t.Errorf("a changed file is listed as a use:\n%s", p.Refs)
	}
}

// test:review-packet-bounded (D-155): a diff over the cap falls back to less
// context and, as the last resort, is cut with a note.
func TestReviewPacketBounded(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"lib.go": frobnicate("mid := 15")}, "first")
	first := w.fetchStep("foreman/r1", "S1")
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"lib.go": frobnicate("mid := 99")}, "second")
	head := w.fetchStep("foreman/r1", "S1")

	whole := w.integ.ReviewPacket(ctx, first, head, 100<<10)
	p := w.integ.ReviewPacket(ctx, first, head, len(whole.Diff)-1)
	if p.Mode == "whole changed functions" || strings.Contains(p.Diff, "v29 := 29") {
		t.Errorf("mode %q: context was not reduced:\n%s", p.Mode, p.Diff)
	}
	small := w.integ.ReviewPacket(ctx, first, head, 80)
	if len(small.Diff) > 80+120 || !strings.Contains(small.Diff, "diff cut here") {
		t.Errorf("a diff over the cap must be cut with a note (%d bytes):\n%s", len(small.Diff), small.Diff)
	}
}
