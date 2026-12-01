package probe

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// TestSessionGoCacheClonedInSrt: with the project cache warmed outside the
// sandbox, an L0 style `go test` inside srt runs on the run's clone of it
// (few new cache files, not a cold ~1000), and the sandboxed process cannot
// write the master. Runs only with FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and
// FOREMAN_TEST_GO_ROOT.
func TestSessionGoCacheClonedInSrt(t *testing.T) {
	e := newAllowlistEnv(t)
	files := map[string]string{
		"go.mod":      "module example.test/sum\n\ngo 1.21\n",
		"sum.go":      "package sum\n\nfunc Sum(a, b int) int { return a + b }\n",
		"sum_test.go": "package sum\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	}
	src := filepath.Join(e.root, "warmsrc")
	for n, c := range files {
		mustWrite(t, filepath.Join(src, n), c)
		mustWrite(t, filepath.Join(e.session, "sub", n), c) // own module below the session repo (it has a main.go)
	}
	master := filepath.Join(e.home, "cache/p")
	res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1",
		Path: filepath.Join(e.goRoot, "bin") + ":/usr/bin:/bin"}) // the real GOROOT, as D-085 resolves it
	if err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v\n%s", res, err, res.Log)
	}
	count := func(dir string) (n int) {
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	live, err := launch.LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	warmDir := filepath.Join(master, live)
	warm := count(filepath.Join(warmDir, "gocache"))
	if r := e.sh(`cd sub && go test -count=1 ./...`); r.code != 0 || !strings.Contains(r.stdout, "ok") {
		t.Fatalf("go test in srt = %+v", r)
	}
	// D-178: the run reads the warm caches in place; its directory holds only
	// the few entries it produced, and no copy of the module cache.
	if got := count(filepath.Join(e.runDir, "gocache")); got == 0 || got > 20 {
		t.Errorf("private gocache has %d files, want only this run's few new entries", got)
	}
	if _, err := os.Lstat(filepath.Join(e.runDir, "gomodcache")); err == nil {
		if got := count(filepath.Join(e.runDir, "gomodcache")); got > 0 {
			t.Errorf("run dir holds a gomodcache copy of %d files", got)
		}
	}
	if got := count(filepath.Join(warmDir, "gocache")); got != warm {
		t.Errorf("warm version changed during the run: %d -> %d", warm, got)
	}
	// No sandboxed process may write a shared path, directly or through a
	// symlink, and a session cannot alter what another run reads.
	link := filepath.Join(e.runDir, "gocache", "lnk")
	for _, p := range []string{master, warmDir, filepath.Join(warmDir, "gocache"), filepath.Join(warmDir, "gomodcache")} {
		if r := e.sh(`touch "$1/x"`, p); r.code == 0 {
			t.Errorf("the sandboxed process could write %s", p)
		}
		if r := e.sh(`ln -s "$1" "$2" && touch "$2/x"`, p, link); r.code == 0 {
			t.Errorf("the sandboxed process could write %s through a symlink", p)
		}
		_ = os.Remove(link)
	}
	if r := e.sh(`echo x > "$1"`, filepath.Join(warmDir, "gocache", entrySome(t, filepath.Join(warmDir, "gocache")))); r.code == 0 {
		t.Error("the sandboxed process could overwrite a shared GOCACHE entry")
	}
	if r := e.sh(`touch "$1"`, filepath.Join(e.runDir, "gocache", "x")); r.code != 0 {
		t.Errorf("the run's own cache is not writable: %+v", r)
	}
}

// entrySome returns the relative path of some regular file under dir.
func entrySome(t *testing.T, dir string) string {
	t.Helper()
	var found string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && found == "" {
			found, _ = filepath.Rel(dir, p)
		}
		return nil
	})
	if found == "" {
		t.Fatal("no cache entry to attack")
	}
	return found
}
