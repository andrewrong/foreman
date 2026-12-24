package shorttmp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// modcacheTree makes what a Go module cache leaves: read-only files in
// read-only directories, nested.
func modcacheTree(t *testing.T, p string) {
	t.Helper()
	deep := filepath.Join(p, "pkg", "mod", "x@v1", "sub")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "f.go"), []byte("package x\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{deep, filepath.Dir(deep), filepath.Join(p, "pkg", "mod")} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // a failed test must not leave an undeletable t.TempDir behind
		_ = filepath.WalkDir(p, func(q string, d os.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(q, 0o700)
			}
			return nil
		})
	})
}

// test:tmp-remove-all-clears-read-only-trees (D-601): a tree of read-only
// directories (a Go module cache) is removed, and a failure that cannot be
// helped is returned, not dropped.
func TestTmpRemoveAllClearsReadOnlyTrees(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "fm4006900797")
	modcacheTree(t, p)
	if err := RemoveAll(p); err != nil {
		t.Fatalf("RemoveAll of a read-only tree = %v", err)
	}
	if exists(p) {
		t.Fatal("the read-only tree is still there")
	}
	if err := RemoveAll(filepath.Join(root, "missing")); err != nil {
		t.Fatalf("a missing path is not an error: %v", err)
	}

	locked := filepath.Join(root, "locked")
	q := filepath.Join(locked, "child")
	if err := os.MkdirAll(q, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil { // the parent cannot lose entries: not fixable below q
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if err := RemoveAll(q); err == nil {
		t.Fatal("a removal that failed was reported as success")
	}
}

// test:tmp-sweep-reclaims-leftover-kinds (D-601): the gate's fg.<n> directories,
// the health TMPDIRs fm-hl-<tag> and the test leftovers (fm<n>, fml<n>, fmw<n>,
// fq<n>) that a killed process left are removed once old, read-only trees
// included; young ones and shared caches stay. A removal that fails is reported
// and the directory is not listed as removed.
func TestTmpSweepReclaimsLeftoverKinds(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	old := 30 * 24 * time.Hour
	gone := []string{"fg.1234567", "fm-hl-0a1b2c", "fm4006900797", "fml4006900797", "fmw4006900797", "fq4006900797"}
	for _, n := range gone {
		mkAged(t, root, n, old, now)
		modcacheTree(t, filepath.Join(root, n, "mc"))
		ageTo(t, filepath.Join(root, n), now.Add(-old))
	}
	young := []string{"fg.1234568", "fm-hl-1a1b2c"}
	for _, n := range young {
		mkAged(t, root, n, time.Hour, now)
	}
	mkAged(t, root, "gocache", old, now)
	removed, err := Sweep(root, now, nil)
	if err != nil {
		t.Fatalf("Sweep = %v", err)
	}
	if len(removed) != len(gone) {
		t.Errorf("removed %v, want %v", removed, gone)
	}
	for _, n := range gone {
		if exists(filepath.Join(root, n)) {
			t.Errorf("%s is old and was not reclaimed", n)
		}
	}
	for _, n := range append(young, "gocache") {
		if !exists(filepath.Join(root, n)) {
			t.Errorf("%s must be kept", n)
		}
	}
}

// test:tmp-sweep-reports-failed-removal (D-601): a sweep whose removal fails
// says so and goes on with the rest.
func TestTmpSweepReportsFailedRemoval(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	old := 30 * 24 * time.Hour
	stuck := mkAged(t, root, "fm4006900797", old, now)
	other := mkAged(t, root, "fm4006900798", old, now)
	if err := os.Chmod(root, 0o500); err != nil { // no entry of root can be unlinked
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	removed, err := Sweep(root, now, nil)
	if err == nil || len(removed) != 0 {
		t.Fatalf("removed %v, err %v: a failed removal must be returned and not counted", removed, err)
	}
	if !exists(stuck) || !exists(other) {
		t.Fatal("nothing could be removed here")
	}
}

func ageTo(t *testing.T, dir string, when time.Time) {
	t.Helper()
	// the tree has read-only directories; Chtimes needs no write permission
	_ = filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, when, when) })
}
