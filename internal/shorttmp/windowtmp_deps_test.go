package shorttmp

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

// deps writes an entry that is in use, holding three dependency directories
// idle for idle, and returns a file in each.
func (r *winRig) deps(entry string, idle time.Duration) (node, venv, uv string) {
	r.t.Helper()
	node = r.file(entry+"/node_modules/left-pad/index.js", idle)
	venv = r.file(entry+"/.venv/lib/mod.py", idle)
	r.file(entry+"/.venv/pyvenv.cfg", idle)
	uv = r.file(entry+"/uvc/archive-v0/x/f", idle)
	r.file(entry+"/uvc/CACHEDIR.TAG", idle)
	r.file(entry+"/package.json", time.Minute)
	return node, venv, uv
}

func (r *winRig) inode(p string) {
	r.t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		r.t.Fatal(err)
	}
	ino := uint64(fi.Sys().(*syscall.Stat_t).Ino)
	r.pass.Open = func() (map[uint64]bool, error) { return map[uint64]bool{ino: true}, nil }
}

// test:window-tmp-prunes-dependency-dirs (D-736)
func TestWindowTmpPrunesDependencyDirs(t *testing.T) {
	r := newWinRig(t)
	node, venv, uv := r.deps("proj", 3*time.Hour)
	fresh, _, _ := r.deps("busy", time.Hour)
	// names alone prove nothing
	noManifest := r.file("bare/node_modules/f", 3*time.Hour)
	noCfg := r.file("bare/.venv/f", 3*time.Hour)
	noUV := r.file("bare/other/CACHEDIR.TAG/archive-v0/f", 3*time.Hour)
	r.file("bare/src", time.Minute)

	if names, _ := r.run(); len(names) != 0 {
		t.Fatalf("with room: %v", names)
	}
	there(t, true, node, venv, uv)
	r.pass.Pressed = true
	names, _ := r.run()
	slices.Sort(names)
	want := []string{"proj/.venv", "proj/node_modules", "proj/uvc"} // busy was used too lately
	if !slices.Equal(names, want) {
		t.Fatalf("short of space: %v", names)
	}
	there(t, false, node, venv, uv)
	there(t, true, fresh, noManifest, noCfg, noUV, filepath.Join(r.dir, "proj", "package.json"))
}

// test:window-tmp-deps-follow-no-link (D-736): pnpm fills node_modules with links.
func TestWindowTmpDepsFollowNoLink(t *testing.T) {
	r := newWinRig(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	testkit.WriteFile(t, victim, "keep")
	r.file("proj/node_modules/.pnpm/a/index.js", 3*time.Hour)
	link := filepath.Join(r.dir, "proj", "node_modules", "a")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	r.file("proj/package.json", time.Minute)
	// node_modules that is itself a link
	r.file("linked/package.json", time.Minute)
	top := filepath.Join(r.dir, "linked", "node_modules")
	if err := os.Symlink(outside, top); err != nil {
		t.Fatal(err)
	}
	r.pass.Pressed = true
	r.pass.Now = r.pass.Now.Add(3 * time.Hour)

	r.run()
	there(t, true, victim, top)
	there(t, false, filepath.Join(r.dir, "proj", "node_modules"))
}

// test:window-tmp-deps-keep-open (D-736)
func TestWindowTmpDepsKeepOpen(t *testing.T) {
	r := newWinRig(t)
	node, venv, _ := r.deps("proj", 3*time.Hour)
	r.pass.Pressed = true
	r.inode(node)
	r.run()
	there(t, true, node)
	there(t, false, venv)
}

// test:window-tmp-deps-keep-tracked (D-736): what git tracks stays, and reading
// that runs nothing the repository configures.
func TestWindowTmpDepsKeepTracked(t *testing.T) {
	r := newWinRig(t)
	node, venv, uv := r.deps("proj", 3*time.Hour)
	repo := filepath.Join(r.dir, "proj")
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "hook.sh")
	testkit.WriteFileMode(t, script, "#!/bin/sh\ntouch "+marker+"\n", 0o755)
	testkit.Git(t, repo, "init", "-q")
	testkit.Git(t, repo, "add", "node_modules/left-pad/index.js", "package.json")
	testkit.Git(t, repo, "config", "core.fsmonitor", script)
	broken, _, _ := r.deps("broken", 3*time.Hour)
	testkit.Git(t, filepath.Join(r.dir, "broken"), "init", "-q")
	testkit.WriteFile(t, filepath.Join(r.dir, "broken", ".git", "index"), "not an index")
	lost, _, _ := r.deps("lost", 3*time.Hour)
	testkit.WriteFile(t, filepath.Join(r.dir, "lost", ".git"), "gitdir: /nonexistent/x\n")
	r.pass.Pressed = true

	r.run()
	there(t, true, node, broken, lost)
	there(t, false, venv, uv, marker)
}

// test:window-tmp-empty-git-file (D-736): the marker uv leaves is no repository.
func TestWindowTmpEmptyGitFile(t *testing.T) {
	r := newWinRig(t)
	r.file("uvc/sdists-v9/f", 5*days)
	testkit.WriteFile(t, filepath.Join(r.dir, "uvc", "sdists-v9", ".git"), "")
	r.date(filepath.Join(r.dir, "uvc", "sdists-v9", ".git"), 5*days)
	r.run()
	there(t, false, filepath.Join(r.dir, "uvc"))
}

// test:window-tmp-pnpm-store (D-736)
func TestWindowTmpPnpmStore(t *testing.T) {
	r := newWinRig(t)
	store := filepath.Join(r.root, ".pnpm-store")
	file := filepath.Join(store, "v11", "files", "00", "f")
	write := func(age time.Duration) {
		testkit.WriteFile(t, file, "data")
		for q := file; q != r.root; q = filepath.Dir(q) {
			when := r.pass.Now.Add(-age)
			if err := os.Chtimes(q, when, when); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(71 * time.Hour)
	r.pass.OnVolume = true
	r.run()
	there(t, true, file) // used within 72h
	r.inode(file)
	r.pass.Pressed = true
	r.run()
	there(t, true, file) // held
	r.pass.Open = func() (map[uint64]bool, error) { return map[uint64]bool{}, nil }
	r.pass.OnVolume = false
	r.run()
	there(t, true, file) // not the root of a volume
	r.pass.OnVolume = true
	r.run()
	there(t, false, store)
	r.pass.Pressed = false
	write(73 * time.Hour)
	r.run()
	there(t, false, store)
	// something else under that name
	other := filepath.Join(store, "notes")
	testkit.WriteFile(t, other, "x")
	r.pass.Now = r.pass.Now.Add(100 * days)
	r.run()
	there(t, true, other)
}

// test:window-tmp-report-splits (D-736): a report-only pass deletes nothing and
// says apart what goes any time and what goes only when space is short.
func TestWindowTmpReportSplits(t *testing.T) {
	r := newWinRig(t)
	node, venv, uv := r.deps("proj", 3*time.Hour)
	stale := r.file("stale/f", 5*days)
	store := filepath.Join(r.root, ".pnpm-store", "v3", "files", "f")
	testkit.WriteFile(t, store, "data")
	r.pass.Apply, r.pass.OnVolume = false, true
	r.pass.Now = r.pass.Now.Add(3 * time.Hour)

	log := strings.Join(r.pass.Due(r.pass.Now), "\n")
	there(t, true, node, venv, uv, stale, store)
	for _, want := range []string{
		"window tmp demo: would remove any time 1 entries (0 MiB), only when short of space 3 more (0 MiB)",
		"window tmp demo: would remove proj/node_modules (0 MiB, idle 6h) when short of space",
		"window tmp demo: would remove stale (0 MiB, idle 123h)",
		".pnpm-store",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	status := WindowTmpStatus(r.pass.Home, time.UTC)
	if want := "demo：占用 0 MiB；平时会删 1 项（0 MiB），紧张时另删 3 项（0 MiB）"; !strings.Contains(status, want) {
		t.Errorf("status lacks %q:\n%s", want, status)
	}
}

// test:window-tmp-test-dirs-swept (D-736): what a killed test binary leaves has
// a name of foreman's own, which the sweep knows.
func TestWindowTmpTestDirsSwept(t *testing.T) {
	const env = "SHORTTMP_TEST_FIXTURES"
	t.Setenv(env, "")
	var dir string
	testkit.RunCounted(env, 0, func() int { dir = os.Getenv(env); return 0 })
	if kind, _, _ := Classify(filepath.Base(dir)); kind != KindTest {
		t.Errorf("%s: kind %v", filepath.Base(dir), kind)
	}
	there(t, false, dir)
	if kind, _, _ := Classify("foreman-mg-126793535"); kind != KindTest {
		t.Errorf("merge gate dir: kind %v", kind)
	}
	for _, name := range []string{"tpl1039563372", "mg126793535", "foreman-tpl-old", "diag683"} {
		if kind, _, _ := Classify(name); kind != KindUnknown {
			t.Errorf("%s: kind %v, want unknown", name, kind)
		}
	}
}
