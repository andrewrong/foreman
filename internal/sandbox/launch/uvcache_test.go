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

func TestUvCacheFarmClonesArchivesAndKeepsPrivateParts(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "uv")
	mkUv(t, src)
	if err := cloneCache(src, dst); err != nil {
		t.Fatal(err)
	}
	// uv installs a wheel by cloning its archive entry with clonefile, which
	// does not follow a final link: an entry must be a real directory.
	for _, h := range []string{"h1", "h2"} {
		for _, p := range []string{filepath.Join(dst, "archive-v0", h), filepath.Join(dst, "archive-v0", h, "lib.py")} {
			if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 {
				t.Errorf("%s is a link or missing (%v), want a real clone", p, err)
			}
		}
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
