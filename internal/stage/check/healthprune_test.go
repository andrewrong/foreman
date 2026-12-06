package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// goEntries lists the action entries ("xx/<hex>-a") of a Go disk cache.
func goEntries(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, "-a") {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// A health check keeps its run directory (and caches) for the next check, so
// the directory must not grow by a private copy of the warm cache for ever
// (D-178 leaves such copies from before the overlay), nor leave the check's
// short TMPDIR behind when an earlier check was killed. After RunHealth: the
// stale TMPDIR is gone; no action entry the warm gocache answers is copied in
// the run directory; the next check still passes.
func TestHealthCheckPrunesWhatWarmProvides(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	head := w.fetchHead()

	src, master := filepath.Join(w.root, "warmsrc"), filepath.Join(w.root, "cache")
	for n, c := range map[string]string{"go.mod": goMod, "go.sum": "", "sum.go": sumGo("a + b"), "sum_test.go": sumTest} {
		putFile(t, filepath.Join(src, n), c, 0o600)
	}
	if err := os.MkdirAll(master, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := launch.WarmCache(ctx, launch.Warm{Master: master, Src: src, Commit: "c1", Path: w.env.Policy.Path})
	if err != nil {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	version, err := launch.LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	warmGo := filepath.Join(master, version, "gocache")
	warm := goEntries(t, warmGo)
	if len(warm) == 0 {
		t.Fatalf("the warm-up cached nothing: %s", res.Log)
	}
	w.env.Policy.ProjectCacheDir = master
	// As deployed (internal/app/wire.go): the L0 GOFLAGS are the ones the warm-up
	// compiled with, so the warm cache answers the check instead of a cold std compile.
	w.env.Policy.GoFlags = policy.DefaultGoFlags
	w.env.Policy.CacheRoot = "" // as deployed: the caches live in the run directory, not a shared root

	r := w.healthReq(head, []string{"go", "test", AffectedPlaceholder})
	stale, err := launch.EnsureShortTmp(r.RunID, r.RunDir) // what a killed check leaves
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(stale) })
	putFile(t, filepath.Join(stale, "left-by-a-killed-check"), "x", 0o600)
	// The run directory of a deployment from before the overlay holds a full
	// copy of the warm gocache.
	for _, rel := range warm {
		for _, suffix := range []string{"-a", "-d"} {
			dir := filepath.Dir(rel)
			files, _ := filepath.Glob(filepath.Join(warmGo, dir, "*"+suffix))
			for _, f := range files {
				b, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				putFile(t, filepath.Join(r.RunDir, "gocache", dir, filepath.Base(f)), string(b), 0o600)
			}
		}
	}
	copied := len(goEntries(t, filepath.Join(r.RunDir, "gocache")))
	if copied != len(warm) {
		t.Fatalf("seeded %d entries, warm has %d", copied, len(warm))
	}

	for i := 0; i < 2; i++ { // the second check runs on what the first left
		h, err := RunHealth(ctx, w.env, r)
		if err != nil || !h.OK {
			t.Fatalf("check %d: health %+v err %v", i+1, h, err)
		}
		if _, err := os.Lstat(stale); !os.IsNotExist(err) {
			t.Errorf("check %d: short TMPDIR %s is still there (err %v)", i+1, stale, err)
		}
		for _, rel := range goEntries(t, filepath.Join(r.RunDir, "gocache")) {
			if _, err := os.Lstat(filepath.Join(warmGo, rel)); err == nil {
				t.Errorf("check %d: the run directory still holds the warm cache entry %s", i+1, rel)
			}
		}
	}
}
