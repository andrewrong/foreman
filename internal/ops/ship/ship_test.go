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

// test:ship-lock (D-267, D-344): a second real ship waits for the lock while one
// runs, and gets it once the first lets go; the holder is recorded while held.
func TestShipLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ship.lock")
	clk := clock.NewFake(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC))
	say := func(string, ...any) {}
	unlock, err := AcquireLock(context.Background(), path, Holder{Session: "a", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second, say)
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := readHolder(path); !ok || h.Session != "a" {
		t.Errorf("holder = %+v %v", h, ok)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := AcquireLock(ctx, path, Holder{Session: "b", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second, say)
		got <- err
	}()
	clk.BlockUntil(1)
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter = %v, want cancelled while the lock is held", err)
	}
	unlock()
	again, err := AcquireLock(context.Background(), path, Holder{Session: "c", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second, say)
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
