package launch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// One real Go warm-up per test binary (TestMain) compiles the standard library
// into a seed cache master. Tests that only need "a warmed project" as their
// starting state (and say nothing about how a first warm-up builds the cache)
// start from a clone of it, so their own warm-up extends the live version in
// place and compiles just the fixture, instead of every test compiling the
// standard library again (the package ran out of its CI time budget doing
// that). The seed's path travels in the environment, not in a package variable.
const (
	seedRootEnv = "FM_TEST_SEED_ROOT"
	seedErrEnv  = "FM_TEST_SEED_ERR"
)

// buildSeed warms the seed master under a fresh root and returns the root; ""
// means no go tool to warm with. The caller removes the root.
func buildSeed() (string, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", nil // no go tool: the tests that need the seed skip
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmseed")
	if err != nil {
		return "", err
	}
	src := filepath.Join(root, "src")
	for _, d := range []string{src, filepath.Join(root, "cache")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return root, err
		}
	}
	for n, c := range map[string]string{"go.mod": fxMod, "sum.go": fxSum, "sum_test.go": fxTest} {
		if err := os.WriteFile(filepath.Join(src, n), []byte(c), 0o600); err != nil {
			return root, err
		}
	}
	_, err = WarmCache(context.Background(), Warm{Master: filepath.Join(root, "cache"), Src: src, Commit: "seed", Path: filepath.Dir(goBin) + ":/usr/bin:/bin"})
	return root, err
}

func seedMaster(t *testing.T) string {
	t.Helper()
	if msg := os.Getenv(seedErrEnv); msg != "" {
		t.Fatalf("seed warm-up: %s", msg)
	}
	root := os.Getenv(seedRootEnv)
	if root == "" {
		t.Skip("go not on PATH")
	}
	return filepath.Join(root, "cache")
}

// seedWarmCache replaces the (still empty or absent) master dir by a clone of the seed
// master: its live version holds the compiled standard library and records the
// commit "seed", so a warm-up of any other commit extends it in place.
func seedWarmCache(t *testing.T, master string) {
	t.Helper()
	src := seedMaster(t)
	if err := os.Remove(master); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := CloneTree(src, master); err != nil {
		t.Fatal(err)
	}
}

// seedGoCache returns a private writable clone of the seed's compiled Go build
// cache, for a plain `go` run that only needs a standard library it need not
// recompile.
func seedGoCache(t *testing.T) string {
	t.Helper()
	master := seedMaster(t)
	live, err := LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "gocache")
	if err := CloneTree(filepath.Join(master, live, goCacheName), dst); err != nil {
		t.Fatal(err)
	}
	return dst
}
