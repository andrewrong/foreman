package ops

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func sweepNow() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }

type sweepRig struct {
	t    *testing.T
	repo string
	opts SweepOptions
}

func (r *sweepRig) git(dir string, args ...string) string {
	r.t.Helper()
	out, err := Git(context.Background(), dir, nil, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func newSweepRig(t *testing.T) *sweepRig {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &sweepRig{t: t, repo: repo}
	r.git(repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.git(repo, "add", ".")
	r.git(repo, "commit", "-q", "-m", "init")
	r.opts = SweepOptions{Repo: repo, Under: ".claude/worktrees", Idle: 6 * time.Hour, Clk: clock.NewFake(sweepNow())}
	return r
}

// add makes a worktree on a new branch under rel (relative to the repo).
func (r *sweepRig) add(rel string) string {
	r.t.Helper()
	p := filepath.Join(r.repo, rel)
	r.git(r.repo, "worktree", "add", "-q", "-b", "br-"+filepath.Base(rel), p)
	return p
}

// age sets every mtime under dir to d before the fake now.
func (r *sweepRig) age(dir string, d time.Duration) {
	r.t.Helper()
	at := sweepNow().Add(-d)
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *sweepRig) sweep() string {
	r.t.Helper()
	var out bytes.Buffer
	if err := SweepWorktrees(context.Background(), r.opts, &out); err != nil {
		r.t.Fatal(err)
	}
	return out.String()
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (r *sweepRig) hasBranch(name string) bool {
	_, err := Git(context.Background(), r.repo, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+name)
	return err == nil
}

// test:worktree-sweep-keeps-locked (D-450)
func TestWorktreeSweepKeepsLocked(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/live")
	r.git(r.repo, "worktree", "lock", w)
	r.age(w, 48*time.Hour)
	r.opts.Apply = true
	out := r.sweep()
	if !exists(w) || !strings.Contains(out, "keep "+w+" (locked)") {
		t.Errorf("locked worktree not kept: exists=%v out=%q", exists(w), out)
	}
}

// test:worktree-sweep-keeps-recently-modified (D-450)
func TestWorktreeSweepKeepsRecentlyModified(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/fresh")
	deep := filepath.Join(w, "pkg", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(deep, "x.go")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.age(w, 48*time.Hour)
	recent := sweepNow().Add(-time.Hour)
	if err := os.Chtimes(f, recent, recent); err != nil {
		t.Fatal(err)
	}
	r.opts.Apply = true
	out := r.sweep()
	if !exists(w) || !strings.Contains(out, "keep "+w+" (modified within 6h0m0s)") {
		t.Errorf("recently modified worktree not kept: out=%q", out)
	}
}

// test:worktree-sweep-removes-idle-clean (D-450)
func TestWorktreeSweepRemovesIdleClean(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/old")
	r.age(w, 48*time.Hour) // HEAD equals the base tip: not a liveness signal
	r.opts.Apply = true
	out := r.sweep()
	if exists(w) || !r.hasBranch("br-old") || !strings.Contains(out, "removed "+w+" (clean)") {
		t.Errorf("idle clean worktree: exists=%v branch=%v out=%q", exists(w), r.hasBranch("br-old"), out)
	}
	if list := r.git(r.repo, "worktree", "list", "--porcelain"); strings.Contains(list, w) {
		t.Errorf("worktree still registered: %s", list)
	}
}

// test:worktree-sweep-saves-dirty-patch (D-450)
func TestWorktreeSweepSavesDirtyPatch(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/dirty")
	if err := os.WriteFile(filepath.Join(w, "a.txt"), []byte("one\nedited-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w, "new.txt"), []byte("brand-new-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.age(w, 73*time.Hour)
	leftovers := filepath.Join(t.TempDir(), "left")
	r.opts.Apply, r.opts.Leftovers = true, leftovers
	out := r.sweep()
	if exists(w) || !r.hasBranch("br-dirty") {
		t.Fatalf("dirty worktree: exists=%v branch=%v out=%q", exists(w), r.hasBranch("br-dirty"), out)
	}
	files, _ := filepath.Glob(filepath.Join(leftovers, "dirty-*.patch"))
	if len(files) != 1 {
		t.Fatalf("patch files = %v, out %q", files, out)
	}
	body, _ := os.ReadFile(files[0])
	for _, want := range []string{"+edited-line", "new.txt", "+brand-new-content", "M a.txt"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("patch lacks %q:\n%s", want, body)
		}
	}
	if !strings.Contains(out, "removed "+w+" (dirty, saved "+files[0]+")") {
		t.Errorf("out = %q", out)
	}
}

// test:worktree-sweep-keeps-dirty-for72h (D-734): unfinished work is a paused
// worker's only copy, so a dirty worktree stays until idle for 72 hours.
func TestWorktreeSweepKeepsDirtyFor72h(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/paused")
	if err := os.WriteFile(filepath.Join(w, "new.txt"), []byte("unfinished\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	leftovers := filepath.Join(t.TempDir(), "left")
	r.opts.Apply, r.opts.Leftovers = true, leftovers
	r.age(w, 71*time.Hour)
	out := r.sweep()
	if !exists(filepath.Join(w, "new.txt")) || exists(leftovers) {
		t.Fatalf("dirty worktree idle 71h was touched: out=%q", out)
	}
	if want := "keep " + w + " (dirty, modified within 72h0m0s)\n"; strings.Count(out, w) != 1 || !strings.Contains(out, want) {
		t.Errorf("out = %q, want one line %q", out, want)
	}
	r.age(w, 73*time.Hour)
	if out = r.sweep(); exists(w) || !strings.Contains(out, "removed "+w+" (dirty, saved ") {
		t.Errorf("dirty worktree idle 73h not removed: out=%q", out)
	}
}

// test:worktree-sweep-only-under-subdir (D-450)
func TestWorktreeSweepOnlyUnderSubdir(t *testing.T) {
	r := newSweepRig(t)
	inside := r.add(".claude/worktrees/in")
	outside := r.add("elsewhere/out")
	r.age(inside, 48*time.Hour)
	r.age(outside, 48*time.Hour)
	r.age(r.repo, 48*time.Hour)
	r.opts.Apply = true
	out := r.sweep()
	if exists(inside) || !exists(outside) || !exists(r.repo) {
		t.Errorf("inside=%v outside=%v main=%v", exists(inside), exists(outside), exists(r.repo))
	}
	if strings.Contains(out, outside) || strings.Contains(out, "keep "+r.repo) {
		t.Errorf("worktrees outside the subdir were considered: %q", out)
	}
}

// test:worktree-sweep-dry-run (D-450)
func TestWorktreeSweepDryRun(t *testing.T) {
	r := newSweepRig(t)
	w := r.add(".claude/worktrees/old")
	d := r.add(".claude/worktrees/dirty")
	if err := os.WriteFile(filepath.Join(d, "u.txt"), []byte("u"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.age(w, 48*time.Hour)
	r.age(d, 73*time.Hour)
	leftovers := filepath.Join(r.repo, ".local", "worktree-leftovers")
	out := r.sweep()
	if !exists(w) || !exists(d) || exists(leftovers) {
		t.Errorf("dry run changed things: %v %v leftovers=%v", exists(w), exists(d), exists(leftovers))
	}
	for _, want := range []string{"would remove " + w + " (clean)", "would remove " + d + " (dirty)"} {
		if !strings.Contains(out, want) {
			t.Errorf("out lacks %q: %q", want, out)
		}
	}
}
