package schema

import (
	"strings"
	"testing"
	"time"
)

// A project's [window] says whether its requirement windows may use Gemini
// through the daemon and within which limits; nothing is on by default and out
// of range values are refused (D-426).
// test:project-window-config (D-426)
func TestProjectWindowConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/p.toml", "repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n")
	write(t, home, "projects/q.toml", "repo_path = \"/r2\"\ngithub_repo = \"a/c\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n[window]\ngemini_enabled = true\ngemini_max_prompt_bytes = 5000\ngemini_timeout = \"90s\"\ngemini_per_hour = 7\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	d := e.Projects["p"].Window
	if d.GeminiEnabled || d.GeminiMaxPromptBytes != 100000 || d.GeminiTimeout.D() != 300*time.Second || d.GeminiPerHour != 20 {
		t.Errorf("defaults %+v", d)
	}
	q := e.Projects["q"].Window
	if !q.GeminiEnabled || q.GeminiMaxPromptBytes != 5000 || q.GeminiTimeout.D() != 90*time.Second || q.GeminiPerHour != 7 {
		t.Errorf("from the file %+v", q)
	}
	for _, c := range []struct{ body, key string }{
		{"gemini_max_prompt_bytes = 0", "window.gemini_max_prompt_bytes"},
		{"gemini_max_prompt_bytes = 1000001", "window.gemini_max_prompt_bytes"},
		{"gemini_timeout = \"0s\"", "window.gemini_timeout"},
		{"gemini_timeout = \"16m\"", "window.gemini_timeout"},
		{"gemini_per_hour = 0", "window.gemini_per_hour"},
		{"gemini_per_hour = 601", "window.gemini_per_hour"},
	} {
		err := ValidateFile("projects/p.toml", []byte("repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n[window]\n"+c.body+"\n"))
		if err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: err = %v, want %s named", c.body, err, c.key)
		}
	}
}
