package schema

import (
	"testing"
	"time"
)

// D-443: the session resource limits come from runtime.toml with safe
// defaults, and out-of-range values are refused.
func TestSessionLimitsConfig(t *testing.T) {
	s := Defaults().Runtime.Sandbox
	if s.SessionNice != 10 || s.CPUWatchPercent != 90 || s.CPUWatchAfter.D() != 10*time.Minute {
		t.Fatalf("defaults %d / %d / %v, want 10 / 90 / 10m", s.SessionNice, s.CPUWatchPercent, s.CPUWatchAfter.D())
	}
	home := t.TempDir()
	runtime := func(extra string) {
		write(t, home, RuntimeFile, "secrets_dir = \"/srv/example/secrets\"\n[parallel]\nworkers = 2\n[sandbox]\n"+extra+"srt_path = \"/srv/example/srt\"\nnode_dir = \"/srv/example/node\"\nread_paths = [\"/srv/example/go\"]\ndeny_roots = [\"/srv/example/ownerhome\"]\n[session_git]\nname = \"foreman\"\nemail = \"foreman@users.noreply.example.com\"\n")
	}
	write(t, home, RolesFile, rolesText(nil))
	runtime("session_nice = 5\ncpu_watch_percent = 80\ncpu_watch_after = \"3m\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if g := e.Runtime.Sandbox; g.SessionNice != 5 || g.CPUWatchPercent != 80 || g.CPUWatchAfter.D() != 3*time.Minute {
		t.Fatalf("from the file: %+v", g)
	}
	for _, bad := range []string{"session_nice = 25\n", "session_nice = -1\n", "cpu_watch_percent = 101\n", "cpu_watch_percent = -1\n", "cpu_watch_after = \"-1m\"\n"} {
		runtime(bad)
		if _, err := Load(home); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
