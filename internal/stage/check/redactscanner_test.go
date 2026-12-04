package check

import (
	"strings"
	"testing"
)

// A Run builds its privacy scanner once and every redaction of its logs reuses
// it: rebuilding it per call decoded the embedded rule set again (about 20k
// allocations a call), which dominated this package's time under -race.
func TestRunRedactsWithOneScanner(t *testing.T) {
	env := Env{}.withScanner()
	line := "ok  \texample.test/sum\t0.01s"
	env.redact(line)
	if allocs := testing.AllocsPerRun(20, func() { env.redact(line) }); allocs > 200 {
		t.Fatalf("redact allocates %v per call: the scanner is rebuilt each time", allocs)
	}
	// Built at runtime so no source line is itself token-shaped.
	token := "gh" + "p_" + strings.Repeat("a1B2c3D4e5", 4)
	if got := env.redact("token " + token); strings.Contains(got, token[:10]) {
		t.Errorf("secret not redacted: %q", got)
	}
}
