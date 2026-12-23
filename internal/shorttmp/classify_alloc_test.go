package shorttmp

import (
	"regexp"
	"testing"
)

// TestClassifyDoesNotRecompile pins the sweep's per-entry cost: the serve loop
// classifies every entry of the tmp root on every sweep, so the rules must be
// compiled once, not per call (CI budget C-06 on the e2e loop package).
func TestClassifyDoesNotRecompile(t *testing.T) {
	if k, id, tag := Classify("fm-abc-0a1b2c"); k != KindRun || id != "abc" || tag != "0a1b2c" {
		t.Fatalf("Classify run dir = %v %q %q", k, id, tag)
	}
	if k, _, _ := Classify("unrelated"); k != KindUnknown {
		t.Fatalf("Classify unrelated = %v", k)
	}
	// Relative, so it holds under -race and -cover instrumentation: one
	// Classify call must cost less than compiling a single rule once.
	classify := testing.AllocsPerRun(20, func() { Classify("unrelated-entry-name") })
	compile := testing.AllocsPerRun(20, func() { regexp.MustCompile(reRun.String()) })
	if classify >= compile {
		t.Fatalf("Classify allocates %.0f per call, one regexp compile %.0f; the rules are recompiled", classify, compile)
	}
}
