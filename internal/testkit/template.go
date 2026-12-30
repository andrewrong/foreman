package testkit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// CopyTemplate copies the tree of key into dst, building it under cache when
// this is the first use, so fixtures do not repeat init, clone and commit
// (D-696). Trees are kept apart by key (one per shape). cache is a directory
// TestMain makes for the package and removes after the tests. Paths into the
// template that the tree holds (remote URLs, git alternates, worktree links,
// symlinks) are rewritten to dst.
func CopyTemplate(t testing.TB, cache, key, dst string, build func(t testing.TB, root string)) {
	t.Helper()
	sum := sha256.Sum256([]byte(key))
	src := filepath.Join(cache, hex.EncodeToString(sum[:8]))
	buildTemplate(t, src, build)
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
}

// buildTemplate builds src once; a file lock makes parallel tests wait for it.
func buildTemplate(t testing.TB, src string, build func(t testing.TB, root string)) {
	t.Helper()
	Mkdir(t, filepath.Dir(src))
	lock, err := os.OpenFile(src+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() // unlocks, also when build ends the test with t.Fatal
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src + ".done"); err == nil {
		return
	}
	if err := os.RemoveAll(src); err != nil { // left by a build that failed
		t.Fatal(err)
	}
	Mkdir(t, src)
	build(t, src)
	WriteFile(t, src+".done", "")
}

// tallyName is the file in cache that holds one byte per recorded git start.
const tallyName = "git-starts"

// Tally returns a function that records one git start in cache.
func Tally(t testing.TB, cache string) (count func()) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(cache, tallyName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return func() { _, _ = f.Write([]byte{'.'}) }
}

// OverCeiling is the exit code of a test binary whose tests ended with code:
// a passing run that recorded more git starts than ceiling fails (D-696), so a
// fixture that goes back to init, commit and clone per case is noticed. Raise a
// ceiling only for new cases.
func OverCeiling(code int, cache string, ceiling int64) int {
	fi, err := os.Stat(filepath.Join(cache, tallyName))
	if code != 0 || err != nil || fi.Size() <= ceiling {
		return code
	}
	fmt.Fprintf(os.Stderr, "FAIL: the tests' repositories started git %d times, ceiling %d (D-696)\n", fi.Size(), ceiling)
	return 1
}

// copyTree copies src into dst and repoints what named src.
func copyTree(src, dst string) error {
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		return err
	}
	// git records the spelling it was given, or the resolved one (macOS: /tmp is a
	// symlink). The resolved one goes first: it may contain the other.
	pairs := []string{src, dst}
	if r := resolved(src); r != src {
		pairs = []string{r, resolved(dst), src, dst}
	}
	repoint := strings.NewReplacer(pairs...)
	return filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			// Objects are compressed; only objects/info holds paths.
			if filepath.Base(filepath.Dir(path)) == "objects" && d.Name() != "info" {
				return filepath.SkipDir
			}
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			if err != nil || repoint.Replace(to) == to {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink(repoint.Replace(to), path)
		}
		body, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(body, []byte(filepath.Base(src))) {
			return err
		}
		return os.WriteFile(path, []byte(repoint.Replace(string(body))), 0o600)
	})
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
