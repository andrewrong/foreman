package privguard

import "testing"

// A path-only gitleaks rule (no regex) can never produce a line hit, so no
// line may be handed to it: its empty regexp would otherwise run on every
// line of every file.
func TestPrivguardPathOnlyRuleSkipsLines(t *testing.T) {
	sc := defaultScanner()
	n := 0
	for _, r := range sc.gl.blocking {
		if r.raw.Regex != "" {
			continue
		}
		n++
		if r.hasKeyword("any line at all") {
			t.Errorf("rule %s has no regex but is offered lines", r.id)
		}
	}
	if n == 0 {
		t.Fatal("no path-only rule in the embedded set; the test lost its subject")
	}
}
