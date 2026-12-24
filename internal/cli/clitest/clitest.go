// Package clitest holds the test fixtures shared by the cli packages' tests:
// a short temp home, config writers and a keeper-ready home. Only tests import it.
package clitest

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// KeeperRuntimeTOML is a valid runtime.toml for a keeper test home.
const KeeperRuntimeTOML = "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
	"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"

// LeakRolesTOML is a roles.toml declaring every role with a timeout.
const LeakRolesTOML = "[role.intake]\ntimeout = \"20m\"\n[role.planner]\ntimeout = \"20m\"\n[role.coder]\ntimeout = \"20m\"\n" +
	"[role.reviewer]\ntimeout = \"20m\"\n[role.rescuer]\ntimeout = \"20m\"\n[role.diagnoser]\ntimeout = \"20m\"\n[role.improver]\ntimeout = \"20m\"\n"

// AppService is a services.toml entry for a host service "web" of the foreman repo.
const AppService = `
[services.web]
way = "host"
repo = "acme/foreman"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
`

// ShortHome is a temp home with a path short enough for a Unix socket.
func ShortHome(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(shorttmp.TestRoot(), "fmk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	home, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// WriteConfig writes files under home/config.
func WriteConfig(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(home, "config", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// KeeperHome is a home with the foreman project, runtime and roles config and
// the given services.toml (none when empty).
func KeeperHome(t *testing.T, servicesTOML string) string {
	t.Helper()
	home := ShortHome(t)
	files := map[string]string{
		"runtime.toml": KeeperRuntimeTOML, "roles.toml": LeakRolesTOML,
		"projects/foreman.toml": "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n",
	}
	if servicesTOML != "" {
		files["services.toml"] = servicesTOML
	}
	WriteConfig(t, home, files)
	return home
}

// HoldKeeperLock takes the keeper's single-instance lock the way a running
// `foreman keeper` holds it, until the test ends.
func HoldKeeperLock(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lf.Close() })
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}

const goodSHA = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"

// ValidResult is a coder result.json that passes foreman result check (with
// a discovery that is reported as dropped); InvalidResult has a bad commit.
const (
	ValidResult = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok","commits":["` + goodSHA + `"],
 "acceptance":[{"id":"A1","result":"pass","evidence":"t"}],
 "discoveries":[{"kind":"answer","text":"x","evidence":{"file":"nope"}}]}`
	InvalidResult = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok","commits":["abc"],
 "acceptance":[{"id":"A1","result":"pass","evidence":"t"}]}`
)

// ServeSource runs a daemon socket for src under home until the test ends.
func ServeSource(t *testing.T, home string, src server.Source) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
}

// WriteWindow writes the window.toml of window id under home/windows.
func WriteWindow(t *testing.T, home, id, kind, project string) {
	t.Helper()
	dir := filepath.Join(home, "windows", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "kind = \"" + kind + "\"\nproject = \"" + project + "\"\ncwd = \"" + dir + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// WriteResult writes body to a fresh result.json and returns its path; an
// empty body leaves the file missing.
func WriteResult(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "result.json")
	if body != "" && os.WriteFile(p, []byte(body), 0o600) != nil {
		t.Fatal("cannot write the fixture")
	}
	return p
}
