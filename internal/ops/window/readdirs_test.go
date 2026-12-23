package window

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// test:window-read-dirs-per-window (D-585)
func TestWindowReadDirsPerWindow(t *testing.T) {
	r := newRig(t)
	extra := filepath.Join(filepath.Dir(r.home), "other-repo")
	if err := os.MkdirAll(extra, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(filepath.Dir(r.home), "no-such-dir")
	r.write(filepath.Join(r.home, "windows", "config.toml"),
		"claude = \"claude\"\nsafehouse = [\"safehouse\"]\nread_dirs = [\""+r.user+"\"]\n")
	r.ok("add", "optdesk")
	r.ok("add", "other")
	// The owner hand-edits one window's window.toml.
	path := r.win("optdesk", "window.toml")
	r.write(path, r.read(path)+"read_dirs = [\""+extra+"\", \""+missing+"\"]\n")

	r.ok("_exec", "optdesk")
	a := strings.Split(r.prefixed("--add-dirs-ro="), ":")
	r.ok("_exec", "other")
	b := strings.Split(r.prefixed("--add-dirs-ro="), ":")

	if !slices.Contains(a, extra) || slices.Contains(b, extra) {
		t.Errorf("per-window dir: optdesk %q, other %q", a, b)
	}
	if slices.Contains(a, missing) {
		t.Errorf("missing dir granted: %q", a)
	}
	for _, ro := range [][]string{a, b} {
		if !slices.Contains(ro, r.user) || !slices.Contains(ro, r.home) {
			t.Errorf("global read grants lost: %q", ro)
		}
	}
	// A window with the field absent gets exactly the global grants.
	if len(a) != len(b)+1 {
		t.Errorf("optdesk %q should be other %q plus the extra dir", a, b)
	}
}
