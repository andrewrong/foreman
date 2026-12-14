package schema

import (
	"strings"
	"testing"
	"time"
)

// A project's [window] says whether its requirement windows may use Agy
// through the daemon and within which limits; nothing is on by default and out
// of range values are refused (D-426).
// test:project-window-config (D-426)
func TestProjectWindowConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/p.toml", "repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n")
	write(t, home, "projects/q.toml", "repo_path = \"/r2\"\ngithub_repo = \"a/c\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n[window]\nagy_enabled = true\nagy_max_prompt_bytes = 5000\nagy_timeout = \"90s\"\nagy_per_hour = 7\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	d := e.Projects["p"].Window
	if d.AgyEnabled || d.AgyMaxPromptBytes != 100000 || d.AgyTimeout.D() != 300*time.Second || d.AgyPerHour != 20 {
		t.Errorf("defaults %+v", d)
	}
	q := e.Projects["q"].Window
	if !q.AgyEnabled || q.AgyMaxPromptBytes != 5000 || q.AgyTimeout.D() != 90*time.Second || q.AgyPerHour != 7 {
		t.Errorf("from the file %+v", q)
	}
	for _, c := range []struct{ body, key string }{
		{"agy_max_prompt_bytes = 0", "window.agy_max_prompt_bytes"},
		{"agy_max_prompt_bytes = 921601", "window.agy_max_prompt_bytes"},
		{"agy_timeout = \"0s\"", "window.agy_timeout"},
		{"agy_timeout = \"16m\"", "window.agy_timeout"},
		{"agy_per_hour = 0", "window.agy_per_hour"},
		{"agy_per_hour = 601", "window.agy_per_hour"},
	} {
		err := ValidateFile("projects/p.toml", []byte("repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n[window]\n"+c.body+"\n"))
		if err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: err = %v, want %s named", c.body, err, c.key)
		}
	}
}

// runtime.toml names the agy executable foremand runs for windows: "agy"
// on its PATH unless the owner sets a path, since foremand has no mise PATH.
// test:runtime-agy-command (D-426)
func TestRuntimeAgyCommand(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Runtime.Window.AgyCommand; got != "agy" {
		t.Errorf("default %q, want agy", got)
	}
	write(t, home, RuntimeFile, "secrets_dir = \"/srv/example/secrets\"\n[parallel]\nworkers = 2\n[sandbox]\nsrt_path = \"/srv/example/srt\"\nnode_dir = \"/srv/example/node\"\nread_paths = [\"/srv/example/go\"]\ndeny_roots = [\"/srv/example/ownerhome\"]\n[session_git]\nname = \"foreman\"\nemail = \"foreman@users.noreply.example.com\"\n[window]\nagy_command = \"/srv/example/node/bin/agy\"\nagy_home = \"/srv/example/agy-home\"\n")
	if e, err = Load(home); err != nil || e.Runtime.Window.AgyCommand != "/srv/example/node/bin/agy" || e.Runtime.Window.AgyHome != "/srv/example/agy-home" {
		t.Errorf("from the file: %+v, %v", e.Runtime.Window, err)
	}
}
