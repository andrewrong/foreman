package stages

import (
	"os"
	"path/filepath"
	"testing"
)

// test:cleaner-removes-only-in-sessions (D-179): the Cleaner removes a session
// repository inside projects/<p>/sessions and refuses every other path, even
// one that looks like a git working repo; a directory that is already gone is
// done.
func TestCleanerRemovesOnlyInSessions(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, "projects", "p", "sessions")
	mk := func(dir string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	c := Cleaner{SessionsDir: sessions}
	in := mk(filepath.Join(sessions, "R-p-1"))
	if err := c.RemoveSessionRepo(in); err != nil || exists(in) {
		t.Errorf("inside: err=%v exists=%v", err, exists(in))
	}
	if err := c.RemoveSessionRepo(in); err != nil {
		t.Errorf("already gone: %v", err)
	}
	for name, dir := range map[string]string{
		"sibling project": mk(filepath.Join(home, "projects", "q", "sessions", "R-q-1")),
		"runs-ok":         mk(filepath.Join(home, "runs-ok", "u1")),
		"escape":          mk(filepath.Join(sessions, "..", "other")),
		"sessions itself": mk(sessions),
	} {
		if err := c.RemoveSessionRepo(dir); err == nil || !exists(dir) {
			t.Errorf("%s: err=%v exists=%v, want refused and kept", name, err, exists(dir))
		}
	}
	if err := (Cleaner{}).RemoveSessionRepo(mk(filepath.Join(sessions, "R-p-2"))); err == nil {
		t.Error("a Cleaner without SessionsDir must refuse")
	}
}

// test:cleaner-removes-requirement-venvs (D-592): removing the session repo of
// a requirement also removes the venvs kept for it under the cache master, and
// only those of that session.
func TestCleanerRemovesRequirementVenvs(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, "projects", "p", "sessions")
	master := filepath.Join(home, "cache", "p")
	repo := filepath.Join(sessions, "R-p-1")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	mine, other := filepath.Join(master, "uv-req", "R-p-1", "_root-ab", "venv"), filepath.Join(master, "uv-req", "R-p-2", "_root-ab", "venv")
	for _, d := range []string{mine, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(mine, 0o500); err != nil { // read-only, as a venv may be
		t.Fatal(err)
	}
	c := Cleaner{SessionsDir: sessions, CacheDir: master}
	if err := c.RemoveSessionRepo(repo); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(master, "uv-req", "R-p-1")) {
		t.Error("the venv of the removed requirement is still there")
	}
	if !exists(other) {
		t.Error("the venv of another requirement was removed")
	}
	if err := c.RemoveSessionRepo(repo); err != nil { // repo already gone: still done
		t.Errorf("second removal: %v", err)
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
