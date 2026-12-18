package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/andrewrong/foreman/internal/ops/window"
)

// test:window-follower-wired (D-517): the Env production builds carries this
// process's pid into the follower's argv, and its liveness probe lets
// `window _report` run instead of failing with usage.
func TestWindowFollowerWired(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, user, proj, bin := filepath.Join(root, "fh"), filepath.Join(root, "user"), filepath.Join(root, "proj"), filepath.Join(root, "bin")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(user, ".keep"), "")
	write(filepath.Join(proj, ".keep"), "")
	write(filepath.Join(bin, "claude"), "#!/bin/sh\necho '[]'\n")
	write(filepath.Join(bin, "safehouse"), "#!/bin/sh\n")
	write(filepath.Join(bin, "herdr"), "#!/bin/sh\necho '{\"result\":{}}'\n")
	write(filepath.Join(home, "windows", "config.toml"), "claude = \""+bin+"/claude\"\nsafehouse = [\""+bin+"/safehouse\"]\nherdr = \""+bin+"/herdr\"\n")
	write(filepath.Join(home, "config", "runtime.toml"), "secrets_dir = \""+root+"/secrets\"\ntmp_root = \"/tmp\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \""+bin+"/srt\"\n"+
		"node_dir = \""+bin+"\"\nread_paths = [\""+bin+"\"]\ndeny_roots = [\"/var/empty\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n")
	write(filepath.Join(home, "config", "roles.toml"), leakRolesTOML)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("HOME", user)
	t.Setenv("HERDR_PANE_ID", "w1:p9")

	env, err := windowEnv(io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var started [][]string
	env.Start = func(path string, argv, env []string, dir string) error {
		started = append(started, argv)
		return nil
	}
	env.Exec = func(path string, argv, env []string, dir string) error { return nil }
	if env.Alive == nil || !env.Alive(os.Getpid()) {
		t.Fatal("production Env has no working Alive probe")
	}

	if code := window.Main([]string{"add", "p0-req", "--cwd", proj}, env); code != 0 {
		t.Fatalf("window add: exit %d", code)
	}
	if code := window.Main([]string{"_exec", "p0-req"}, env); code != 0 {
		t.Fatalf("window _exec: exit %d", code)
	}
	if len(started) != 1 {
		t.Fatalf("followers started: %q", started)
	}
	if got := started[0]; !slices.Contains(got, "_report") || got[len(got)-1] != strconv.Itoa(os.Getpid()) {
		t.Errorf("follower argv %q does not end with this process's pid %d", got, os.Getpid())
	}

	// The follower itself: a pid that is already gone ends it at once with 0.
	dead := []string{"_report", "p0-req", "w1:p9", "-", strconv.Itoa(1 << 22)}
	if code := window.Main(dead, env); code != 0 {
		t.Errorf("window _report with the production Env: exit %d, want 0", code)
	}
}
