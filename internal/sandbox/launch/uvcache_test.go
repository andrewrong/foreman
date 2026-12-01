package launch

import (
	"os"
	"path/filepath"
	"testing"
)

func mkUv(t *testing.T, root string, extra ...string) {
	t.Helper()
	paths := append([]string{
		"CACHEDIR.TAG", ".gitignore",
		"archive-v0/h1/lib.py", "archive-v0/h2/lib.py",
		"sdists-v9/pypi/pkg/1.0/hash/src.tar", "sdists-v9/editable/x/y",
		"wheels-v6/pypi/pkg/1.whl", "simple-v25/pypi/pkg.rkyv", "interpreter-v4/i.json", "builds-v0/b",
	}, extra...)
	for _, p := range paths {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUvCacheFarmLinksArchivesAndKeepsPrivateParts(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "uv")
	mkUv(t, src)
	if err := cloneCache(src, dst); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"h1", "h2"} {
		l := filepath.Join(dst, "archive-v0", h)
		if fi, err := os.Lstat(l); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("archive entry %s is not a link: %v", h, err)
		}
		if b, err := os.ReadFile(filepath.Join(l, "lib.py")); err != nil || len(b) == 0 {
			t.Errorf("archive entry %s unreadable through the link: %v", h, err)
		}
	}
	if fi, err := os.Lstat(filepath.Join(dst, "archive-v0")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Error("archive-v0 itself must be a private real directory so new entries can be added")
	}
	if exists(filepath.Join(dst, "sdists-v9", "editable", "x")) {
		t.Error("the editable sdists are not private and empty")
	}
	if !exists(filepath.Join(dst, "wheels-v6", "pypi", "pkg", "1.whl")) || !exists(filepath.Join(dst, "CACHEDIR.TAG")) {
		t.Error("the other buckets and root files were not carried over")
	}
}

// An unknown bucket (a newer uv) makes the farm give up and the cache is
// cloned whole: slower, never a failure.
func TestUvCacheUnknownLayoutFallsBackToClone(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "uv")
	mkUv(t, src, "brand-new-v1/data")
	if err := cloneCache(src, dst); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"brand-new-v1/data", "archive-v0/h1/lib.py"} {
		fi, err := os.Lstat(filepath.Join(dst, p))
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s: want a real cloned file, got %v %v", p, fi, err)
		}
	}
}
