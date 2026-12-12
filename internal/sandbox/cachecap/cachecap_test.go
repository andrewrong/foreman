package cachecap

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

func now() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) }

const day = 24 * time.Hour

// fakeMaster builds master/v-0 with the live link warm -> v-0.
func fakeMaster(t *testing.T) (master, ver string) {
	t.Helper()
	master = t.TempDir()
	ver = filepath.Join(master, "v-0")
	if err := os.MkdirAll(ver, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("v-0", filepath.Join(master, "warm")); err != nil {
		t.Fatal(err)
	}
	return master, ver
}

// entry writes the Go cache file <64 hex>-<kind> of n bytes below gocache with
// the given atime and mtime, and returns its path.
func entry(t *testing.T, gocache string, i int, kind string, n int, atime, mtime time.Time) string {
	t.Helper()
	name := fmt.Sprintf("%064x-%s", i, kind)
	p := filepath.Join(gocache, name[:2], name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, atime, mtime); err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestCacheCapTrimsLeastRecentlyUsedToEightyPercent(t *testing.T) {
	master, ver := fakeMaster(t)
	gc := filepath.Join(ver, "gocache")
	var paths []string
	for i := 1; i <= 10; i++ { // 10 files of 100 bytes, all older than 5 days, entry 1 the oldest
		at := now().Add(-time.Duration(40-i) * day)
		paths = append(paths, entry(t, gc, i, "d", 100, at, at))
	}
	rep := Trim(master, Options{CapBytes: 900, Now: now()})
	if rep.Before != 1000 || rep.After != 700 || rep.Files != 3 {
		t.Fatalf("report = %+v, want before 1000 after 700 (under 80%% of 900) files 3", rep)
	}
	for i, p := range paths {
		if want := i >= 3; exists(p) != want {
			t.Errorf("entry %d kept = %v, want %v", i+1, exists(p), want)
		}
	}
}

func TestCacheCapKeepsEntriesUsedWithinFiveDays(t *testing.T) {
	master, ver := fakeMaster(t)
	gc := filepath.Join(ver, "gocache")
	old := now().Add(-20 * day)
	oldP := entry(t, gc, 1, "d", 100, old, old)
	var recent []string
	for i := 2; i <= 9; i++ { // newer than 5 days, by atime or by mtime (the fallback)
		at := now().Add(-4 * day)
		if i%2 == 0 {
			recent = append(recent, entry(t, gc, i, "d", 100, at, old)) // read recently
		} else {
			recent = append(recent, entry(t, gc, i, "d", 100, old, at)) // written recently, atime not updated
		}
	}
	rep := Trim(master, Options{CapBytes: 500, Now: now()})
	if exists(oldP) {
		t.Error("the one old entry should have been trimmed")
	}
	for _, p := range recent {
		if !exists(p) {
			t.Errorf("%s used within 5 days was removed", filepath.Base(p))
		}
	}
	if rep.Files != 1 || rep.After != 800 {
		t.Errorf("report = %+v, want 1 file removed and 800 bytes left above the target", rep)
	}
}

func TestCacheCapUnderCapRemovesNothing(t *testing.T) {
	master, ver := fakeMaster(t)
	old := now().Add(-60 * day)
	p := entry(t, filepath.Join(ver, "gocache"), 1, "a", 100, old, old)
	rep := Trim(master, Options{CapBytes: 1000, Now: now()})
	if !exists(p) || rep.Files != 0 || rep.Before != 100 || rep.After != 100 {
		t.Errorf("under the cap: kept=%v report=%+v", exists(p), rep)
	}
}

func TestCacheCapLeavesFilesThatAreNotCacheEntries(t *testing.T) {
	master, ver := fakeMaster(t)
	gc := filepath.Join(ver, "gocache")
	old := now().Add(-60 * day)
	var keep []string
	for _, rel := range []string{"trim.txt", "README", "ab/notes.txt", "log.txt"} {
		p := filepath.Join(gc, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, make([]byte, 100), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, old, old)
		keep = append(keep, p)
	}
	gone := entry(t, gc, 7, "d", 100, old, old)
	Trim(master, Options{CapBytes: 100, Now: now()})
	for _, p := range keep {
		if !exists(p) {
			t.Errorf("%s is not a cache entry and was removed", p)
		}
	}
	if exists(gone) {
		t.Error("the old entry should have been removed")
	}
}

func TestCacheCapSkipsALeasedLiveVersion(t *testing.T) {
	master, ver := fakeMaster(t)
	old := now().Add(-60 * day)
	var paths []string
	for i := 1; i <= 5; i++ {
		paths = append(paths, entry(t, filepath.Join(ver, "gocache"), i, "d", 100, old, old))
	}
	l, err := launch.LeaseVersion(master, "v-0") // a running session
	if err != nil {
		t.Fatal(err)
	}
	rep := Trim(master, Options{CapBytes: 100, Now: now()})
	for _, p := range paths {
		if !exists(p) {
			t.Fatalf("%s removed from a leased version", filepath.Base(p))
		}
	}
	if rep.Skipped == "" || rep.Files != 0 || rep.Before != 500 || rep.After != 500 {
		t.Errorf("report = %+v, want skipped with the size still reported", rep)
	}
	l.Close()
	if rep = Trim(master, Options{CapBytes: 100, Now: now()}); rep.Skipped != "" || rep.Files != 5 {
		t.Errorf("after the lease ended: %+v, want all 5 old entries trimmed", rep)
	}
	if l2, err := launch.LeaseVersion(master, "v-0"); err != nil {
		t.Errorf("a trim must not keep the lease locked: %v", err)
	} else {
		l2.Close()
	}
}

func TestCacheCapNeverTouchesOtherVersions(t *testing.T) {
	master, ver := fakeMaster(t)
	old := now().Add(-60 * day)
	entry(t, filepath.Join(ver, "gocache"), 1, "d", 100, old, old)
	other := filepath.Join(master, "v-1")
	p := entry(t, filepath.Join(other, "gocache"), 2, "d", 5000, old, old) // an old version a session still leases
	node := filepath.Join(other, "node-modules", "deadbeefdeadbeef")
	_ = os.MkdirAll(node, 0o700)
	Trim(master, Options{CapBytes: 10, Now: now()})
	if !exists(p) || !exists(node) {
		t.Error("a version that is not the live one was trimmed")
	}
}

func writeRecord(t *testing.T, ver string, dirs ...string) {
	t.Helper()
	rec := map[string]any{}
	for i, d := range dirs {
		rec[fmt.Sprintf("root%d", i)] = map[string]any{"base": ".", "members": []string{"."}, "files": []string{"package.json"}, "hash": d + "0000", "dir": d}
	}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(ver, "node-inputs"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func unitDir(t *testing.T, ver, name string) string {
	t.Helper()
	d := filepath.Join(ver, "node-modules", name)
	if err := os.MkdirAll(filepath.Join(d, "node_modules", "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "node_modules", "pkg", "index.js"), make([]byte, 50), 0o400); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(d, "node_modules", "pkg")
	if err := os.Chmod(pkg, 0o500); err != nil { // read-only, like a store tree
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pkg, 0o700) })
	return d
}

func TestCacheCapRemovesNodeModulesDirsNoRecordNames(t *testing.T) {
	master, ver := fakeMaster(t)
	live, stale1, stale2 := unitDir(t, ver, "3e3aeb919da92c64"), unitDir(t, ver, "b507287d0fec0dea"), unitDir(t, ver, "e6a6df6db668f4dd")
	residue := unitDir(t, ver, ".dead-aaaaaaaaaaaaaaaa")
	writeRecord(t, ver, "3e3aeb919da92c64")
	rep := Trim(master, Options{CapBytes: 1 << 40, Now: now()})
	if !exists(live) {
		t.Error("the unit the record names was removed")
	}
	for _, p := range []string{stale1, stale2, residue} {
		if exists(p) {
			t.Errorf("%s: stale unit dir still there", filepath.Base(p))
		}
	}
	if rep.Dirs != 3 {
		t.Errorf("report.Dirs = %d, want 3", rep.Dirs)
	}
}

func TestCacheCapKeepsNodeModulesWhenTheRecordIsMissingOrLeased(t *testing.T) {
	master, ver := fakeMaster(t)
	a := unitDir(t, ver, "aaaaaaaaaaaaaaaa")
	Trim(master, Options{CapBytes: 1 << 40, Now: now()})
	if !exists(a) {
		t.Fatal("without a readable record nothing says which unit is stale")
	}
	writeRecord(t, ver, "bbbbbbbbbbbbbbbb")
	l, err := launch.LeaseVersion(master, "v-0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	Trim(master, Options{CapBytes: 1 << 40, Now: now()})
	if !exists(a) {
		t.Error("a unit of a leased version was removed: a running session links into it")
	}
}

func TestCacheCapReportLine(t *testing.T) {
	r := Report{Before: 100, After: 60, Files: 3, Dirs: 1}
	if got, want := r.Line("p1"), "cache trim: p1 before=100 after=60 files=3 dirs=1"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
	r.Skipped = "in use"
	if got, want := r.Line("p1"), "cache trim: p1 before=100 after=60 files=3 dirs=1 skipped=in use"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}
