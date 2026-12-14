package window

import "testing"

// The daemon learns a caller's project from the window registry, never from
// the request: only a requirement window with a project has one.
// test:window-project-of-requirement-window (D-426)
func TestWindowProjectOfRequirementWindow(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req", "--project", "alpha")
	r.ok("add", "main")
	if got, err := ProjectOf(r.home, "p0-req"); err != nil || got != "alpha" {
		t.Errorf("ProjectOf(p0-req) = %q, %v; want alpha", got, err)
	}
	for _, id := range []string{"main", "nope", "../x", ""} {
		if got, err := ProjectOf(r.home, id); err == nil {
			t.Errorf("ProjectOf(%q) = %q, nil; want an error", id, got)
		}
	}
}
