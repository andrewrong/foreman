package recover

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

func ageTree(t *testing.T, dir string, when time.Time) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, when, when) })
}

func agedDir(t *testing.T, root, name string, age time.Duration, now time.Time) string {
	t.Helper()
	p := filepath.Join(root, name)
	mkfile(t, filepath.Join(p, "f"))
	ageTree(t, p, now.Add(-age))
	return p
}

// test:tmp-reclaim-ignores-home-tag (D-569): the directory of a Run that is not
// live is reclaimed whatever home's tag it carries; a live Run's directory is
// kept under any tag; a young one waits out the grace.
func TestTmpReclaimIgnoresHomeTag(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	two := 2 * time.Hour
	gone := []string{tmpName("r1", "/other-home"), tmpName("r2", tmpHome), "fm-r9-0a1b2c"}
	for _, n := range gone {
		agedDir(t, root, n, two, now)
	}
	kept := []string{tmpName("r3", "/other-home"), tmpName("r3", tmpHome), "fm-hl-0a1b2c"}
	for _, n := range kept {
		agedDir(t, root, n, two, now)
	}
	young := tmpName("r4", "/other-home")
	agedDir(t, root, young, 10*time.Minute, now)
	removed, err := ReclaimTmp(root, tmpHome, map[string]bool{"r3": true}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != len(gone) {
		t.Errorf("removed %v, want %v", removed, gone)
	}
	for _, n := range gone {
		if exists(filepath.Join(root, n)) {
			t.Errorf("%s of a Run that is not live must be reclaimed", n)
		}
	}
	for _, n := range append(kept, young) {
		if !exists(filepath.Join(root, n)) {
			t.Errorf("%s must be kept", n)
		}
	}
}

// test:tmp-reclaim-keeps-registered-windows (D-569): a window's TMPDIR is kept
// while the window is in the registry and goes once it is not and is old.
func TestTmpReclaimKeepsRegisteredWindows(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	if err := os.MkdirAll(filepath.Join(home, "windows", "dev"), 0o700); err != nil {
		t.Fatal(err)
	}
	week := 7 * 24 * time.Hour
	registered := shorttmp.WindowName(home, "dev")
	stale := shorttmp.WindowName(home, "removed-window")
	agedDir(t, root, registered, week, now)
	agedDir(t, root, stale, week, now)
	if _, err := ReclaimTmp(root, home, nil, now); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(root, registered)) {
		t.Error("the TMPDIR of a registered window must be kept")
	}
	if exists(filepath.Join(root, stale)) {
		t.Error("the TMPDIR of a window that is gone must be reclaimed")
	}
}

// test:tmp-reclaim-clamps-clock-to-wall-time (D-569): a clock ahead of the
// file system's times (a test's fake one) does not age young directories into
// leftovers.
func TestTmpReclaimClampsClockToWallTime(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "fmw123456789")
	mkfile(t, filepath.Join(p, "f"))
	far := fsNowT(t, root).Add(30 * 24 * time.Hour)
	if removed, err := ReclaimTmp(root, tmpHome, nil, far); err != nil || len(removed) != 0 || !exists(p) {
		t.Fatalf("removed %v, err %v, exists %v: a directory made just now was reclaimed", removed, err, exists(p))
	}
}

// fsNowT is the file system's now: the mtime of a file made this instant.
func fsNowT(t *testing.T, dir string) time.Time {
	t.Helper()
	p := filepath.Join(dir, "now-probe")
	mkfile(t, p)
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
	return fi.ModTime()
}
