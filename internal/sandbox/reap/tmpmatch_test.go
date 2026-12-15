package reap

import "testing"

// kill_run finds the processes whose TMPDIR is the Run's short directory (and
// still those inside the run directory), and only that Run's.
func TestTmpMatcherCoversShortTmp(t *testing.T) {
	m := tmpMatcher{runDir: "/h/runs/r1", short: "/rt/fm-r1-0a1b2c"}
	for kv, want := range map[string]bool{
		"TMPDIR=/h/runs/r1":           true,
		"TMPDIR=/h/runs/r1/x":         true,
		"TMPDIR=/h/runs/r10":          false,
		"TMPDIR=/rt/fm-r1-0a1b2c":     true,
		"TMPDIR=/rt/fm-r1-0a1b2c/go1": true,
		"TMPDIR=/rt/fm-r1-0a1b2cd":    false,
		"TMPDIR=/rt/fm-r1-ffffff":     false,
		"TMPDIR=/rt/other":            false,
		"HOME=/rt/fm-r1-0a1b2c":       false,
	} {
		if got := m.match(kv); got != want {
			t.Errorf("match(%q) = %v, want %v", kv, got, want)
		}
	}
}
