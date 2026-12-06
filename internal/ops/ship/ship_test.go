package ship

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func identity() []string {
	return []string{
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
}

func must(t *testing.T, g Git, args ...string) string {
	t.Helper()
	out, err := g.Run(context.Background(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func commit(t *testing.T, g Git, file, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(g.Dir, file), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, g, "add", file)
	must(t, g, "commit", "-m", "edit "+file)
}

// fixture: bare remote with dev/v1, and a work clone on dev/v1.
func fixture(t *testing.T) (work Git, remote Git) {
	t.Helper()
	root := t.TempDir()
	remote = Git{Dir: filepath.Join(root, "remote.git"), Env: identity()}
	if err := os.MkdirAll(remote.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	must(t, remote, "init", "--bare", "-b", "dev/v1")
	work = Git{Dir: filepath.Join(root, "work"), Env: identity()}
	must(t, Git{Dir: root, Env: identity()}, "clone", remote.Dir, work.Dir)
	must(t, work, "checkout", "-b", "dev/v1")
	commit(t, work, "a.txt", "base\n")
	must(t, work, "push", "origin", "dev/v1")
	return work, remote
}

// test:ship-record-latest (D-267): a record is written atomically and the
// latest pointer names the newest one; old records are pruned.
func TestShipRecordLatest(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	rec := NewRecorder(dir, clk)
	if err := rec.Save(Record{ID: "r1", Exit: 10, Phase: "merge", Conflicts: []string{"a.txt"}}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if err := rec.Save(Record{ID: "r2", Exit: 0, Phase: "done", Pushed: "abc"}); err != nil {
		t.Fatal(err)
	}
	got, err := Latest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "r2" || got.Pushed != "abc" {
		t.Fatalf("latest = %+v", got)
	}
	old, err := os.ReadFile(filepath.Join(dir, "r1.json"))
	if err != nil || !strings.Contains(string(old), "a.txt") {
		t.Fatalf("r1 not kept: %v %s", err, old)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
	clk.Advance(8 * 24 * time.Hour)
	if err := Prune(dir, clk.Now(), 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "r1.json")); !os.IsNotExist(err) {
		t.Errorf("r1 should be pruned: %v", err)
	}
	if _, err := Latest(dir); err != nil {
		t.Errorf("latest pointer must survive prune: %v", err)
	}
}

// test:ship-lock (D-267): a second ship cannot take the lock while one runs.
func TestShipLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ship.lock")
	unlock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock = %v, want ErrLocked", err)
	}
	unlock()
	again, err := Lock(path)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again()
}

// test:ship-merge-conflict-files (D-267): a conflicting merge reports the
// conflicting files (captured before the abort) and leaves the tree at BASE.
func TestShipMergeConflictFiles(t *testing.T) {
	work, _ := fixture(t)
	base := must(t, work, "rev-parse", "HEAD")
	must(t, work, "checkout", "-b", "task/x")
	commit(t, work, "a.txt", "from task\n")
	must(t, work, "checkout", "dev/v1")
	commit(t, work, "a.txt", "from dev\n")
	devHead := must(t, work, "rev-parse", "HEAD")

	err := work.Merge(context.Background(), "task/x", devHead)
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want ConflictError", err)
	}
	if len(ce.Files) != 1 || ce.Files[0] != "a.txt" {
		t.Fatalf("conflict files = %v", ce.Files)
	}
	if head := must(t, work, "rev-parse", "HEAD"); head != devHead {
		t.Errorf("HEAD = %s, want restored %s (base was %s)", head, devHead, base)
	}
	if st := must(t, work, "status", "--porcelain"); st != "" {
		t.Errorf("tree not clean after abort: %q", st)
	}
}

// test:ship-push-lease (D-267): the push goes out only when the remote is
// still at BASE and the pushed SHA is the one CI tested.
func TestShipPushLease(t *testing.T) {
	work, remote := fixture(t)
	base := must(t, work, "rev-parse", "HEAD")
	must(t, work, "checkout", "-b", "task/y")
	commit(t, work, "b.txt", "y\n")
	must(t, work, "checkout", "dev/v1")
	if err := work.Merge(context.Background(), "task/y", base); err != nil {
		t.Fatal(err)
	}
	tested := must(t, work, "rev-parse", "HEAD")
	ctx := context.Background()

	// SHA differs from what CI tested: refused, remote untouched.
	if err := work.Push(ctx, "origin", "dev/v1", base, "0000000000000000000000000000000000000000"); !errors.Is(err, ErrNotTested) {
		t.Fatalf("untested sha = %v", err)
	}
	if got := must(t, remote, "rev-parse", "dev/v1"); got != base {
		t.Fatalf("remote moved to %s", got)
	}

	// Remote drifted (someone else pushed): refused with ErrDrift.
	other := Git{Dir: filepath.Join(t.TempDir(), "other"), Env: identity()}
	must(t, Git{Dir: filepath.Dir(other.Dir), Env: identity()}, "clone", "-b", "dev/v1", remote.Dir, other.Dir)
	commit(t, other, "c.txt", "c\n")
	must(t, other, "push", "origin", "dev/v1")
	if err := work.Push(ctx, "origin", "dev/v1", base, tested); !errors.Is(err, ErrDrift) {
		t.Fatalf("drift = %v", err)
	}

	// Remote back at BASE (reset the drift): push succeeds and lands tested.
	must(t, remote, "update-ref", "refs/heads/dev/v1", base)
	if err := work.Push(ctx, "origin", "dev/v1", base, tested); err != nil {
		t.Fatal(err)
	}
	if got := must(t, remote, "rev-parse", "dev/v1"); got != tested {
		t.Errorf("remote = %s, want %s", got, tested)
	}
}
