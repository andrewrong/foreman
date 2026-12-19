package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// gocacheProbe runs one check whose command records GOCACHE, writes into it
// and reports whether GOCACHE was inside the run directory afterwards.
func gocacheProbe(t *testing.T, w *world, runDir string) (gocache, run string) {
	t.Helper()
	w.env.Policy.CacheRoot = "" // the shared test cache would hide the overlay
	r := w.req()
	if runDir != "" {
		r.RunDir = runDir
	}
	seen := filepath.Join(w.root, "gocache-seen")
	r.Commands = [][]string{
		{"sh", "-c", `printf %s "$GOCACHE" > "$1" && mkdir -p "$GOCACHE" && touch "$GOCACHE/probe"`, "sh", seen},
	}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	return testkit.ReadFile(t, seen), r.RunDir
}

// D-543: with a tmp root configured, the private GOCACHE overlay of a check run
// lives inside the run's RAM-disk tmp dir (writable there) and goes away with it;
// nothing is written under the run directory.
func TestL0GoCacheOverlayInTmpRoot(t *testing.T) {
	w := newWorld(t)
	runParent := testkit.TinyDir(t)
	root := testkit.TinyDir(t) // short: TMPDIR must stay under 32 bytes
	t.Setenv(launch.TmpRootEnv, root)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	gc, run := gocacheProbe(t, w, filepath.Join(runParent, "r1"))
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(gc) != "gocache" || filepath.Dir(filepath.Dir(gc)) != real || !strings.HasPrefix(filepath.Base(filepath.Dir(gc)), "fm-r1-") {
		t.Errorf("GOCACHE %q: want %s/fm-r1-<tag>/gocache", gc, real)
	}
	if _, err := os.Lstat(gc); !os.IsNotExist(err) {
		t.Errorf("overlay %s still exists after the Run (err %v)", gc, err)
	}
	if _, err := os.Lstat(filepath.Join(run, "gocache")); !os.IsNotExist(err) {
		t.Errorf("run directory holds a gocache (err %v)", err)
	}
}

// Without a configured tmp root the overlay stays in the run directory.
func TestL0GoCacheOverlayWithoutTmpRoot(t *testing.T) {
	t.Setenv(launch.TmpRootEnv, "")
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	gc, run := gocacheProbe(t, w, "")
	if real, _ := filepath.EvalSymlinks(run); gc != filepath.Join(real, "gocache") {
		t.Errorf("GOCACHE %q: want %s/gocache", gc, run)
	}
}
