package shorttmp

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// noneOpen is a process listing with nothing held.
func noneOpen() (map[uint64]bool, error) { return map[uint64]bool{}, nil }

// winRig is a tmp root with the TMPDIR of one registered window.
type winRig struct {
	t    *testing.T
	root string
	dir  string
	pass WindowTmp
}

func newWinRig(t *testing.T) *winRig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "windows", "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := &winRig{t: t, root: root, dir: filepath.Join(root, WindowName(home, "demo"))}
	now, ok := FSNow(root)
	if !ok {
		t.Fatal("no file system time")
	}
	// Change times cannot be dated by a test, so they are switched off here.
	r.pass = WindowTmp{Root: root, Home: home, Apply: true, Now: now,
		Open: noneOpen, Changed: func(string) time.Time { return time.Time{} }}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return r
}

// file writes rel under the window's directory and dates it, and every
// directory above it inside the window, age ago.
func (r *winRig) file(rel string, age time.Duration) string {
	r.t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.date(p, age)
	return p
}

func (r *winRig) date(p string, age time.Duration) {
	r.dateBelow(r.dir, p, age)
}

// dateBelow dates p, and every directory above it below top, age ago.
func (r *winRig) dateBelow(top, p string, age time.Duration) {
	r.t.Helper()
	when := r.pass.Now.Add(-age)
	for q := p; q != top; q = filepath.Dir(q) {
		if err := os.Chtimes(q, when, when); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *winRig) run() (names []string, rep WindowTmpReport) {
	r.t.Helper()
	rep = r.pass.Run()
	for _, w := range rep.Windows {
		for _, it := range w.Items {
			if it.Short && !r.pass.Pressed {
				continue
			}
			names = append(names, it.Name)
		}
	}
	return names, rep
}

func there(t *testing.T, want bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); (err == nil) != want {
			t.Errorf("%s: present=%v, want %v", p, err == nil, want)
		}
	}
}

const days = 24 * time.Hour

// test:window-tmp-keeps-recent (D-736)
func TestWindowTmpKeepsRecent(t *testing.T) {
	r := newWinRig(t)
	old := r.file("stale/a/f", 5*days)
	oldFile := r.file("book.epub", 4*days)
	deep := r.file("mixed/a/b/old", 10*days)
	r.file("mixed/a/b/new", 71*time.Hour)
	// read, not written: the access time alone keeps it
	read := r.file("read/f", 10*days)
	if err := os.Chtimes(read, r.pass.Now.Add(-time.Hour), r.pass.Now.Add(-10*days)); err != nil {
		t.Fatal(err)
	}

	names, rep := r.run()
	there(t, false, filepath.Join(r.dir, "stale"), old, oldFile)
	there(t, true, r.dir, deep, read)
	slices.Sort(names)
	if !slices.Equal(names, []string{"book.epub", "stale"}) {
		t.Fatalf("removed %v", names)
	}
	it := rep.Windows[0].Items
	if rep.Windows[0].ID != "demo" || it[0].Bytes <= 0 || it[0].Idle < 96*time.Hour || rep.Windows[0].Bytes <= 0 {
		t.Fatalf("report %+v", rep.Windows)
	}

	// The real change time counts: a tree unpacked now with old mtimes is new.
	r.pass.Changed = nil
	unpacked := r.file("unpacked/f", 30*days)
	r.run()
	there(t, true, unpacked)
}

// test:window-tmp-stays-inside (D-736)
func TestWindowTmpStaysInside(t *testing.T) {
	r := newWinRig(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.file("tree/f", 5*days)
	for _, link := range []string{filepath.Join(r.dir, "tree", "out"), filepath.Join(r.dir, "top-link")} {
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
	}
	r.date(filepath.Join(r.dir, "tree"), 5*days)
	// a directory of no registered window, and a window whose TMPDIR is a link
	other := filepath.Join(r.root, "fw-00000000", "f")
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.pass.Home, "windows", "linked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.root, WindowName(r.pass.Home, "linked"))); err != nil {
		t.Fatal(err)
	}
	r.pass.Now = r.pass.Now.Add(100 * days)

	r.run()
	there(t, true, victim, other, r.dir)
	there(t, false, filepath.Join(r.dir, "tree"))
}

// test:window-tmp-keeps-open (D-736): what the listing names stays, and without
// a listing nothing goes.
func TestWindowTmpKeepsOpen(t *testing.T) {
	r := newWinRig(t)
	held := r.file("open/f", 9*days)
	idle := r.file("idle/f", 9*days)
	r.inode(held)
	r.run()
	there(t, true, held)
	there(t, false, idle)

	again := r.file("later/f", 9*days)
	r.pass.Open = func() (map[uint64]bool, error) { return nil, errors.New("boom") }
	if _, rep := r.run(); !strings.Contains(rep.Error, "boom") {
		t.Errorf("error = %q", rep.Error)
	}
	there(t, true, again)
}

// test:window-tmp-keeps-open-real (D-736): with the real process listing.
func TestWindowTmpKeepsOpenReal(t *testing.T) {
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof")
	}
	r := newWinRig(t)
	open := r.file("open/f", 9*days)
	cwd := r.file("cwd/f", 9*days)
	idle := r.file("idle/f", 9*days)
	f, err := os.Open(open)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// a process whose working directory is inside, until its stdin closes
	cmd := exec.Command("cat")
	cmd.Dir = filepath.Dir(cwd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	// a program running out of a dependency directory holds it, short of space too
	exe := r.file("proj/node_modules/.bin/tool", 9*days)
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, self, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exe, 0o700); err != nil {
		t.Fatal(err)
	}
	r.file("proj/package.json", time.Minute) // the entry is in use: only its dependencies are judged
	spare := r.file("proj/.venv/pyvenv.cfg", 9*days)
	tool := exec.Command(exe, "-test.run=TestWindowTmpHelperHold")
	tool.Env = append(os.Environ(), "SHORTTMP_HOLD=1")
	tin, err := tool.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	tout, err := tool.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tin.Close(); _ = tool.Wait() }()
	if _, err := tout.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	r.date(exe, 9*days)
	r.date(open, 9*days)
	r.pass.Open = nil
	r.pass.Pressed = true
	r.pass.Now = r.pass.Now.Add(3 * time.Hour)

	_, rep := r.run()
	if rep.Error != "" {
		t.Skipf("process listing unavailable here: %s", rep.Error)
	}
	there(t, true, open, cwd, exe)
	there(t, false, idle, spare)
}

// test:window-tmp-keeps-git-trees (D-736)
func TestWindowTmpKeepsGitTrees(t *testing.T) {
	r := newWinRig(t)
	repo := filepath.Join(r.dir, "work", "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	dirty := r.file("work/repo/uncommitted", 9*days)
	linked := r.file("tree/.git", 9*days) // a linked worktree
	plain := r.file("plain/f", 9*days)
	r.pass.Now = r.pass.Now.Add(100 * days)

	r.run()
	there(t, false, plain)
	there(t, true, dirty, linked)
}

// test:window-tmp-report-only-deletes-nothing (D-736)
func TestWindowTmpReportOnlyDeletesNothing(t *testing.T) {
	r := newWinRig(t)
	r.file("stale/a/f", 5*days)
	r.file("ro/f", 5*days)
	r.file("node-compile-cache/f", 5*days)
	if err := os.Chmod(filepath.Join(r.dir, "ro"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(r.dir, "ro"), 0o700) })
	list := func() (out []string) {
		_ = filepath.WalkDir(r.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			fi, _ := d.Info()
			out = append(out, p+" "+fi.Mode().String()+" "+fi.ModTime().String())
			return nil
		})
		return out
	}
	before := list()
	r.pass.Apply, r.pass.Pressed = false, true

	names, rep := r.run()
	if len(names) != 3 || rep.Apply {
		t.Fatalf("would remove %v, apply %v", names, rep.Apply)
	}
	if after := list(); !slices.Equal(before, after) {
		t.Errorf("report-only changed the tree:\n%v\n%v", before, after)
	}
}

// test:window-tmp-pressure-caches-first (D-736)
func TestWindowTmpPressureCachesFirst(t *testing.T) {
	r := newWinRig(t)
	caches := []string{
		r.file("node-compile-cache/f", 3*time.Hour),
		r.file("go-build12345/f", 3*time.Hour),
		r.file("target/CACHEDIR.TAG", 3*time.Hour),
	}
	young := r.file("tsx-501/f", time.Hour)
	plain := r.file("results/f", 71*time.Hour)
	stale := r.file("aaa/f", 5*days)

	if names, _ := r.run(); !slices.Equal(names, []string{"aaa"}) {
		t.Fatalf("with room: %v", names)
	}
	there(t, true, caches...)
	stale = r.file("aaa/f", 5*days)
	r.pass.Pressed = true
	names, _ := r.run()
	if !slices.Equal(names, []string{"go-build12345", "node-compile-cache", "target", "aaa"}) {
		t.Fatalf("short of space: %v", names)
	}
	there(t, false, append(caches, stale)...)
	there(t, true, young, plain)
}

// test:window-tmp-log-lines (D-736): a report-only pass logs the largest entries
// of a window and counts the rest; a deleting pass names every one.
func TestWindowTmpLogLines(t *testing.T) {
	for _, apply := range []bool{false, true} {
		r := newWinRig(t)
		for i := range 25 {
			r.file(fmt.Sprintf("f%02d", i), 5*days)
		}
		if err := os.WriteFile(filepath.Join(r.dir, "f24"), make([]byte, 5<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		r.date(filepath.Join(r.dir, "f24"), 5*days)
		r.pass.Apply = apply
		lines := r.pass.Due(r.pass.Now)
		if !strings.Contains(lines[0], "f24 (5 MiB, idle 120h)") {
			t.Errorf("apply=%v: largest is not first: %q", apply, lines[0])
		}
		switch {
		case apply && len(lines) != 25:
			t.Errorf("deleting: %d lines", len(lines))
		case !apply && (len(lines) != 22 || !strings.Contains(lines[20], "and 5 more") || !strings.Contains(lines[21], "any time 25 entries")):
			t.Errorf("report-only: %d lines, last %q", len(lines), lines[len(lines)-1])
		}
	}
}

// TestWindowTmpHelperHold is the program of TestWindowTmpKeepsOpenReal: it says
// it runs and stays until its input closes.
func TestWindowTmpHelperHold(t *testing.T) {
	if os.Getenv("SHORTTMP_HOLD") == "" {
		t.Skip("helper")
	}
	_, _ = os.Stdout.WriteString("x")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
