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

// gocacheProbe runs one check whose command records GOCACHE and writes into it.
func gocacheProbe(t *testing.T, w *world, runDir string) (gocache, run string) {
	t.Helper()
	w.env.Policy.CacheRoot = "" // the shared test cache would hide the overlay
	r, seen := w.req(), filepath.Join(w.root, "gocache-seen")
	if runDir != "" {
		r.RunDir = runDir
	}
	r.Commands = [][]string{{"sh", "-c", `printf %s "$GOCACHE" > "$1" && mkdir -p "$GOCACHE" && touch "$GOCACHE/probe"`, "sh", seen}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	return testkit.ReadFile(t, seen), r.RunDir
}

// D-543: with a tmp root, the check's GOCACHE overlay is in the run's tmp dir and goes with it.
func TestL0GoCacheOverlayInTmpRoot(t *testing.T) {
	w, runParent, root := newWorld(t), testkit.TinyDir(t), testkit.TinyDir(t) // short: TMPDIR stays under 32 bytes
	t.Setenv(launch.TmpRootEnv, root)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	gc, run := gocacheProbe(t, w, filepath.Join(runParent, "r1"))
	real, _ := filepath.EvalSymlinks(root)
	if filepath.Base(gc) != "gocache" || filepath.Dir(filepath.Dir(gc)) != real || !strings.HasPrefix(filepath.Base(filepath.Dir(gc)), "fm-r1-") {
		t.Errorf("GOCACHE %q: want %s/fm-r1-<tag>/gocache", gc, real)
	}
	for _, p := range []string{gc, filepath.Join(run, "gocache")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists after the Run (err %v)", p, err)
		}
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
