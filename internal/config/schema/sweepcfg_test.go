package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D-450: worktree_sweep is off by default (no repos), every 1h with a 6h idle
// window, read from runtime.toml and range checked.
// test:worktree-sweep-config
func TestWorktreeSweepConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	w := e.Runtime.Sweep
	if err != nil || len(w.Repos) != 0 || w.Interval.D() != time.Hour || w.Idle.D() != 6*time.Hour || w.WindowTmpApply {
		t.Fatalf("defaults: %+v, %v; want no repos, 1h, 6h", w, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	b, _ := os.ReadFile(p)
	os.WriteFile(p, append(b, []byte("[worktree_sweep]\nrepos = [\"/srv/proj\"]\ninterval = \"30m\"\nidle = \"12h\"\nwindow_tmp_apply = true\n")...), 0o600)
	e, err = Load(home)
	w = e.Runtime.Sweep
	if err != nil || len(w.Repos) != 1 || w.Repos[0] != "/srv/proj" || w.Interval.D() != 30*time.Minute || w.Idle.D() != 12*time.Hour || !w.WindowTmpApply {
		t.Fatalf("from the file: %+v, %v", w, err)
	}
	for _, bad := range []string{"interval = \"10s\"", "idle = \"0s\"", "repos = [\"rel/dir\"]"} {
		writeOwner(t, home, nil)
		b, _ := os.ReadFile(p)
		os.WriteFile(p, append(b, []byte("[worktree_sweep]\n"+bad+"\n")...), 0o600)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "worktree_sweep") {
			t.Errorf("%s: %v, want a worktree_sweep error", bad, err)
		}
	}
}
