package bpexec

import "testing"

// test:spec-conflict-names-merged-prerequisite (D-512): a coder's note names a
// prerequisite by its full id or by the short R-<number> form, never by a longer
// id or a word that merely contains it.
func TestSpecConflictNamesMergedPrerequisite(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text, id string
		want     bool
	}{
		{"R-optdesk-299 is not in the git history", "R-optdesk-299", true},
		{"R-299 is not in the git history of this branch. Rerun after R-299 merges.", "R-optdesk-299", true},
		{"waiting for (R-299).", "R-optdesk-299", true},
		{"R-2990 changes the schema", "R-optdesk-299", false},
		{"R-optdesk-2991 changes the schema", "R-optdesk-299", false},
		{"see SR-299 for details", "R-optdesk-299", false},
		{"R-pre-extra changes the API", "R-pre", false},
		{"R-pre is not in the history", "R-pre", true},
		{"the schema differs from the spec", "R-pre", false},
	} {
		if got := namedIn(c.text, c.id); got != c.want {
			t.Errorf("namedIn(%q, %q) = %v, want %v", c.text, c.id, got, c.want)
		}
	}
}
