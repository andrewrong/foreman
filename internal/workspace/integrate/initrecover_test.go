package integrate

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// TestIntegrateInitRecoversBrokenDir (D-600): an Init cut short after the clone
// (here: git refuses "remote add") leaves no directory at the integration path,
// so the next start's Open/Init sees nothing broken; a half-made directory a
// crash left under the staging name does not block the retry either.
func TestIntegrateInitRecoversBrokenDir(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	path := filepath.Join(t.TempDir(), "integ2")
	w.rec.mu.Lock()
	w.rec.serve = func(c git.Command) (git.Result, bool) {
		if a := subcommand(c, w.r); len(a) >= 2 && a[0] == "remote" && a[1] == "add" {
			return git.Result{ExitCode: 1, Stderr: []byte("boom")}, true
		}
		return git.Result{}, false
	}
	w.rec.mu.Unlock()
	if _, err := Init(ctx, w.r, w.mirror, path, integIdent()); err == nil {
		t.Fatal("Init succeeded although remote add failed")
	}
	if left, _ := filepath.Glob(path + "*"); len(left) != 0 {
		t.Fatalf("a failed Init left %v", left)
	}
	// A crash (no chance to clean up) left a half-made directory behind.
	stale := path + ".partial"
	mustErr(t, os.MkdirAll(filepath.Join(stale, ".git"), 0o700))
	w.rec.mu.Lock()
	w.rec.serve = nil
	w.rec.mu.Unlock()
	d, err := Init(ctx, w.r, w.mirror, path, integIdent())
	if err != nil {
		t.Fatalf("retry after the failed Init: %v", err)
	}
	if d.Path != path {
		t.Errorf("Dir.Path = %s, want %s", d.Path, path)
	}
	if _, err := Open(ctx, w.r, w.mirror, path, integIdent()); err != nil {
		t.Errorf("Open of the recreated directory: %v", err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("the stale staging directory was left behind")
	}
}
