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

// test:review-packet-complete (D-155, D-162): the packet carries the stat and
// the diff with 3 lines of context (no whole-function context, no symbol usage
// section) and is not truncated when it fits; the base is the last reviewed
// head, so only the increment is in it.
func TestReviewPacketComplete(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"lib.go": frobnicate("mid := 15"), "use.go": "package lib\n\nvar _ = Frobnicate()\n"}, "first")
	first := w.fetchStep("foreman/r1", "S1")
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"lib.go": frobnicate("mid := 99")}, "second")
	head := w.fetchStep("foreman/r1", "S1")

	p := w.integ.ReviewPacket(ctx, first, head, 40<<10)
	if !strings.Contains(p.Stat, "lib.go") || strings.Contains(p.Stat, "use.go") {
		t.Errorf("stat should list only the increment:\n%s", p.Stat)
	}
	if !strings.Contains(p.Diff, "+\tmid := 99") || !strings.Contains(p.Diff, "v14 := 14") || !strings.Contains(p.Diff, "v18 := 18") {
		t.Errorf("diff lacks the change or its 3 context lines:\n%s", p.Diff)
	}
	if strings.Contains(p.Diff, "v29 := 29") || strings.Contains(p.Diff, "v10 := 10") {
		t.Errorf("diff has more than 3 lines of context:\n%s", p.Diff)
	}
	if want := first[:12] + "..." + head[:12]; p.Range != want {
		t.Errorf("range %q, want %q: the reviewer must not have to guess the base", p.Range, want)
	}
	if p.Truncated || len(p.Omitted) != 0 || p.DiffBytes != len(p.Diff) || p.DiffBytes == 0 {
		t.Errorf("a diff that fits is whole: truncated=%v omitted=%v bytes=%d/%d", p.Truncated, p.Omitted, p.DiffBytes, len(p.Diff))
	}
}

func lines(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "line %d of a long generated file\n", i)
	}
	return b.String()
}

// test:review-packet-bounded (D-162): a diff over the cap keeps whole files
// that fit, says it was cut and lists every omitted file with its changed
// lines, so the reviewer reads those itself; it never presents a partial diff
// as the whole.
func TestReviewPacketBounded(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"lib.go": frobnicate("mid := 15")}, "first")
	first := w.fetchStep("foreman/r1", "S1")
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"big.go": lines(400), "lib.go": frobnicate("mid := 99"), "small.txt": "one line\n"}, "second")
	head := w.fetchStep("foreman/r1", "S1")

	whole := w.integ.ReviewPacket(ctx, first, head, 1<<20)
	if whole.Truncated {
		t.Fatalf("a generous cap must not cut: %+v", whole.Omitted)
	}
	p := w.integ.ReviewPacket(ctx, first, head, 3<<10)
	if !p.Truncated || p.DiffBytes != len(whole.Diff) || len(p.Diff) > 3<<10 {
		t.Fatalf("truncated=%v bytes=%d (want %d) shown=%d", p.Truncated, p.DiffBytes, len(whole.Diff), len(p.Diff))
	}
	if strings.Contains(p.Diff, "big.go") || !strings.Contains(p.Diff, "small.txt") || !strings.Contains(p.Diff, "mid := 99") {
		t.Errorf("whole files that fit stay, the big one goes:\n%s", p.Diff)
	}
	if len(p.Omitted) != 1 || p.Omitted[0].Path != "big.go" || p.Omitted[0].Added != 400 || p.Omitted[0].Deleted != 0 {
		t.Errorf("omitted = %+v, want big.go +400 -0", p.Omitted)
	}
	none := w.integ.ReviewPacket(ctx, first, head, 10)
	if !none.Truncated || none.Diff != "" || len(none.Omitted) != 3 {
		t.Errorf("with no room every file is omitted and listed: %+v", none)
	}
}

// test:step-diff-starts-at-requirement-branch (D-046 5, D-162): the first
// review of a step shows the step's own change, not the steps already merged
// into the requirement branch; an explicit base (a re-review) is kept.
func TestStepDiffStartsAtRequirementBranch(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"one.go": "package one\n"}, "step one")
	w.fetchStep("foreman/r1", "r1/S1")
	// The requirement branch of the integration directory holds step one.
	mustErr(t, w.integ.ensureBranch(ctx, "foreman/r1"))
	one := w.integLine("rev-parse", StepRefPrefix+"steps/r1/S1")
	_ = must(w.r.Run(ctx, w.integ.Path, "update-ref", "refs/heads/foreman/r1", one))
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"two.go": "package two\n"}, "step two")
	w.fetchStep("foreman/r1", "r1/S2")

	base, head := w.integ.StepRange(ctx, "r1/S2", "", "")
	p := w.integ.ReviewPacket(ctx, base, head, 40<<10)
	if !strings.Contains(p.Diff, "two.go") || strings.Contains(p.Diff, "one.go") {
		t.Errorf("first review of step two must show only its change (base %s):\n%s", base, p.Diff)
	}
	if b, h := w.integ.StepRange(ctx, "r1/S2", "foreman/r1", ""); b != "refs/remotes/mirror/main" || h != "refs/heads/foreman/r1" {
		t.Errorf("the integrate review reads the whole requirement branch against the default branch, got %s...%s", b, h)
	}
	if b, _ := w.integ.StepRange(ctx, "r1/S2", "", "abc"); b != "abc" {
		t.Errorf("an explicit base is kept, got %s", b)
	}
	if b, _ := w.integ.StepRange(ctx, "r9/S1", "", ""); b != "refs/remotes/mirror/main" {
		t.Errorf("without a requirement branch the default branch is the base, got %s", b)
	}
}

// test:review-packet-names-new-gitleaks-allow (D-704): a line the step adds
// with gitleaks:allow is skipped by the secret scan, so the reviewer is told
// where it is, also when the diff is cut.
func TestReviewPacketNamesNewGitleaksAllow(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"old.go": "// gitleaks:allow already there\n"}, "before")
	first := w.fetchStep("foreman/r1", "S1")
	w.commitOnBranch("foreman/r1", "foreman/r1", map[string]string{"z_new.go": "package x\n\nvar k = 1 // gitleaks:allow\n"}, "allow")
	head := w.fetchStep("foreman/r1", "S1")

	p := w.integ.ReviewPacket(ctx, first, head, 40)
	if !p.Truncated {
		t.Fatal("want a cut diff")
	}
	if !strings.Contains(p.Stat, "gitleaks:allow") || !strings.Contains(p.Stat, "z_new.go:3") || strings.Contains(p.Stat, "old.go:1") {
		t.Errorf("the reviewer is not told of the new marker:\n%s", p.Stat)
	}
}
