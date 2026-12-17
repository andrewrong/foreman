package schema

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The limit on tmp_root is on the path after symlinks (what srt and the unix
// socket see), not on the raw string: 13 bytes (shorttmp.MaxRootLen), so
// /mnt/ramdisk passes where an 18-byte raw check was both too loose and, for a
// link, wrong. test:tmp-root-limit-resolved
func TestTmpRootLimitResolved(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	p := filepath.Join(home, Dir, RuntimeFile)
	orig, _ := os.ReadFile(p)
	load := func(root string) error {
		t.Helper()
		if err := os.WriteFile(p, append([]byte(fmt.Sprintf("tmp_root = %q\n", root)), orig...), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(home)
		return err
	}

	// A short link (raw 12 bytes) to a long directory: the resolved path is over.
	long := t.TempDir()
	short := fmt.Sprintf("/tmp/rl%d", os.Getpid())
	_ = os.Remove(short)
	if err := os.Symlink(long, short); err != nil {
		t.Skip("cannot create a link under /tmp:", err)
	}
	t.Cleanup(func() { os.Remove(short) })
	if r, _ := filepath.EvalSymlinks(short); len(r) <= 13 {
		t.Skipf("temp dir %s resolves short enough", r)
	}
	err := load(short)
	if err == nil || !strings.Contains(err.Error(), "tmp_root") || !strings.Contains(err.Error(), "13") || !strings.Contains(err.Error(), long) {
		t.Errorf("short link to a long dir: %v, want a tmp_root error naming limit 13 and the resolved path", err)
	}

	// A long raw path (a link) that resolves to a short directory passes.
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "a-link-with-a-very-long-name")
	if err := os.Symlink("/tmp", link); err != nil {
		t.Fatal(err)
	}
	if r, _ := filepath.EvalSymlinks("/tmp"); len(r) > 13 {
		t.Skipf("/tmp resolves to %s", r)
	}
	if err := load(link); err != nil {
		t.Errorf("long link to /tmp: %v, want accepted", err)
	}

	// A root that does not exist yet is judged by its raw path.
	if err := load("/a-ram-disk-with-a-long-name"); err == nil || !strings.Contains(err.Error(), "13") {
		t.Errorf("missing long root: %v, want a limit-13 error", err)
	}
	if err := load("/mnt/ramdisk"); err != nil {
		t.Errorf("/mnt/ramdisk (12 bytes): %v, want accepted", err)
	}
}
