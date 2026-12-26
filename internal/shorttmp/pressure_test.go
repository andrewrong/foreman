package shorttmp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// test:tmp-held-dir-not-deleted (D-629): a directory under the shared in-use
// lock survives the pressure sweep; once released it goes, even while a child
// started during the hold is still alive.
func TestTmpHeldDirNotDeleted(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "fm-hl-0a0a0a")
	sweep := func() []string {
		t.Helper()
		now, ok := FSNow(root)
		if !ok {
			t.Fatal("no file time")
		}
		removed, err := SweepPressure(root, now.Add(3*time.Hour), 10, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		return removed
	}
	release := HoldDir(dir) // creates the missing directory
	child := exec.Command("cat")
	stdin, err := child.StdinPipe()
	if err == nil {
		err = child.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = child.Wait() })
	if removed := sweep(); len(removed) != 0 {
		t.Fatalf("held: removed %v", removed)
	}
	release()
	if removed := sweep(); len(removed) != 1 {
		t.Fatalf("released: removed %v, want the directory", removed)
	}
}

// test:tmp-hold-during-removal-recreates-dir (D-629): a check that takes its
// lock while a sweep deletes the directory waits, then gets it anew.
func TestTmpHoldDuringRemovalRecreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fm-hl-0a0a0a")
	if err := os.MkdirAll(filepath.Join(dir, "old"), 0o700); err != nil {
		t.Fatal(err)
	}
	held := make(chan func())
	gone, err := removeUnheld(dir, func() bool {
		go func() { held <- HoldDir(dir) }()
		return true
	})
	if !gone || err != nil {
		t.Fatalf("removed %v err %v", gone, err)
	}
	release := <-held
	defer release()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the holder has no directory: %v", err)
	}
	if gone, _ := removeUnheld(dir, func() bool { return true }); gone {
		t.Fatal("the recreated directory is not held")
	}
}

// test:go-cache-trim-clears-pressure-backlog-in-one-pass (D-629): a full cache
// holds about 60000 files; one pass must be able to take the 50000 that the
// lowest cap needs gone.
func TestGoCacheTrimClearsPressureBacklogInOnePass(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "ab")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	now, ok := FileTimeNow(dir, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok {
		t.Fatal("no file system time")
	}
	const n = 20001
	for i := range n {
		p := filepath.Join(sub, fmt.Sprintf("%s%08x-a", strings.Repeat("ab", 28), i))
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, _, _, err := TrimGoCache(dir, now.Add(2*GoCacheMaxAge), GoCacheMaxAge, 0)
	if err != nil || files != n {
		t.Fatalf("removed %d of %d in one pass (err %v)", files, n, err)
	}
}
