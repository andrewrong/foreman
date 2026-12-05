package schema

import (
	"strings"
	"testing"
)

// base is the required keys of a project file.
func base(repo, slug string) string {
	return "repo_path = \"" + repo + "\"\ngithub_repo = \"" + slug + "\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n"
}

// admission.rectify_until (D-323) is a YYYY-MM-DD date: a malformed value is
// refused naming the key, a valid one is loaded, and a project without the key
// loads with it empty (the rectification deadline then defaults to the first
// admission check plus 30 days).
func TestConfigAdmissionRectifyUntil(t *testing.T) {
	for _, bad := range []string{"2026-13-01", "tomorrow", "2026/12/31", "2026-12-31T00:00:00Z"} {
		err := ValidateFile("projects/p.toml", []byte(base("/r", "a/b")+"[admission]\nrectify_until = \""+bad+"\"\n"))
		if err == nil || !strings.Contains(err.Error(), "admission.rectify_until") {
			t.Errorf("rectify_until %q: err = %v, want it to name admission.rectify_until", bad, err)
		}
	}

	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/with.toml", base("/r1", "a/b")+"[admission]\nrectify_until = \"2027-01-31\"\n")
	write(t, home, "projects/without.toml", base("/r2", "a/c"))
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Projects["with"].Admission.RectifyUntil; got != "2027-01-31" {
		t.Errorf("with: RectifyUntil = %q", got)
	}
	if got := e.Projects["without"].Admission.RectifyUntil; got != "" {
		t.Errorf("without: RectifyUntil = %q, want empty (default applies)", got)
	}
}
