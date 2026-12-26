package shorttmp

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// oldEntries makes a cache with entries far older than any trim bound and
// returns their paths.
func oldEntries(t *testing.T, cache string, now time.Time) []string {
	t.Helper()
	var paths []string
	for _, c := range []string{"ab", "cd"} {
		paths = append(paths, mkEntry(t, filepath.Join(cache, c), strings.Repeat(c, 32)+"-a", 1<<16, 72*time.Hour, now))
	}
	return paths
}

// test:go-cache-trim-skips-while-in-use (D-599): while any process holds the
// cache's shared in-use lock, the trim deletes nothing, however old and however
// far over the cap the entries are, and says why.
func TestGoCacheTrimSkipsWhileInUse(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	paths := oldEntries(t, cache, now)
	f, err := LockGoCacheShared(cache)
	if err != nil {
		t.Fatal(err)
	}
	files, freed, _, err := TrimGoCache(cache, now, 24*time.Hour, 1)
	if !errors.Is(err, ErrGoCacheInUse) || files != 0 || freed != 0 {
		t.Errorf("trim under a live user: files %d freed %d err %v, want 0 / 0 / ErrGoCacheInUse", files, freed, err)
	}
	for _, p := range paths {
		if !exists(p) {
			t.Errorf("%s was deleted while the cache was in use", p)
		}
	}
	f.Close() // the lock goes with the descriptor
	if files, _, _, err := TrimGoCache(cache, now, 24*time.Hour, 0); err != nil || files != 2 {
		t.Errorf("after the user is gone: files %d err %v, want 2 / nil", files, err)
	}
}

// test:go-cache-trim-runs-when-idle (D-599): with no user the trim takes the
// exclusive lock and trims as before; the lock file is not an entry.
func TestGoCacheTrimRunsWhenIdle(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	paths := oldEntries(t, cache, now)
	files, _, _, err := TrimGoCache(cache, now, 24*time.Hour, 0)
	if err != nil || files != 2 {
		t.Fatalf("idle trim: files %d err %v, want 2 / nil", files, err)
	}
	for _, p := range paths {
		if exists(p) {
			t.Errorf("%s is old and nobody uses the cache, but it stayed", p)
		}
	}
	if !exists(filepath.Join(cache, GoCacheLockName)) {
		t.Error("the in-use lock file must stay in the cache")
	}
	oldEntries(t, cache, now)
	if files, _, _, err := TrimGoCache(cache, now, 24*time.Hour, 0); err != nil || files != 2 {
		t.Errorf("second idle trim: files %d err %v (the lock must be released after a trim)", files, err)
	}
}

// test:launch-holds-go-cache-lock (D-599): a child started through ShareGoCache
// keeps the shared lock for as long as it lives, even after the launcher's own
// copy is closed, and the kernel drops it when the child exits.
func TestLaunchHoldsGoCacheLock(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	oldEntries(t, cache, now)
	cmd := exec.Command("cat")
	cmd.Env = append(os.Environ(), "GOCACHE=/stale", "GOCACHE="+cache) // the last one wins
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.Discard
	release := ShareGoCache(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release() // the launcher lets go; the child still holds the lock
	if _, _, _, err := TrimGoCache(cache, now, 24*time.Hour, 0); !errors.Is(err, ErrGoCacheInUse) {
		t.Errorf("trim while the child runs: err %v, want ErrGoCacheInUse", err)
	}
	in.Close() // cat sees EOF and exits
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if files, _, _, err := TrimGoCache(cache, now, 24*time.Hour, 0); err != nil || files != 2 {
		t.Errorf("after the child exited: files %d err %v, want 2 / nil", files, err)
	}
}

// test:go-cache-hold-runs-command (D-599): the hold wrapper runs the command
// with the caller's streams and returns its exit status (2 for bad usage, 127
// when the program cannot start).
func TestGoCacheHoldRunsCommand(t *testing.T) {
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "gocache"))
	var out, errb strings.Builder
	if code := RunHold([]string{"--", "sh", "-c", "printf hi; exit 3"}, &out, &errb); code != 3 || out.String() != "hi" {
		t.Errorf("hold: exit %d output %q, want 3 / hi (stderr %q)", code, out.String(), errb.String())
	}
	if code := RunHold([]string{"sh"}, &out, &errb); code != 2 {
		t.Errorf("hold without --: exit %d, want 2", code)
	}
	if code := RunHold([]string{"--exclusive", "--", "true"}, &out, &errb); code != 2 {
		t.Errorf("removed --exclusive option (D-629): exit %d, want 2", code)
	}
	if code := RunHold([]string{"--", "/nonexistent/prog"}, &out, &errb); code != 127 {
		t.Errorf("hold of a missing program: exit %d, want 127", code)
	}
}

// test:go-cache-hold-exclusive-yields-to-users (D-599, D-629): an external
// deleter (the RAM disk script) wraps its deletion in the system lockf on the
// lock file: it runs only when no process holds the shared lock, else exits 75
// without running the command, and keeps the lock file.
func TestGoCacheHoldExclusiveYieldsToUsers(t *testing.T) {
	const lockf = "/usr/bin/lockf"
	if !exists(lockf) {
		t.Skip("no system lockf")
	}
	cache := filepath.Join(t.TempDir(), "gocache")
	marker := filepath.Join(t.TempDir(), "ran")
	f, err := LockGoCacheShared(cache)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(cache, GoCacheLockName)
	del := func() int {
		cmd := exec.Command(lockf, "-k", "-s", "-t", "0", lock, "touch", marker)
		_ = cmd.Run()
		return cmd.ProcessState.ExitCode()
	}
	if code := del(); code != 75 || exists(marker) {
		t.Errorf("cache in use: exit %d, command ran %v, want 75 / false", code, exists(marker))
	}
	f.Close()
	if code := del(); code != 0 || !exists(marker) || !exists(lock) {
		t.Errorf("cache idle: exit %d, ran %v, lock kept %v, want 0 / true / true", code, exists(marker), exists(lock))
	}
}
