package check

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// sharedCacheEnv names the environment variable that carries the directory of
// the package's shared Go build cache from TestMain to the worlds.
const sharedCacheEnv = "FOREMAN_TEST_CHECK_CACHE"

// TestMain gives every world one Go build cache, warmed once with the fixture
// module. Without it each L0 run starts with an empty GOCACHE under its own run
// directory and recompiles the standard library (the slowest tests of the
// package, and on a two-core runner with -race the whole of its wall time).
func TestMain(m *testing.M) {
	launch.MaybeRunSession() // the test binary serves GOCACHEPROG for a world that has a warm cache
	if os.Getenv("FM_TEST_BLOCK") == "1" {
		// A stray daemon stand-in that lives until its stdin closes; not an
		// Apple platform binary, so `ps -E` shows its environment.
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(testkit.RunCounted(fixturesEnv, gitCeiling, func() int { return runWithSharedCache(m) }))
}

func runWithSharedCache(m *testing.M) int {
	root, err := os.MkdirTemp("", "fmchk")
	if err != nil {
		return launch.RunTrackingShortTmp(m.Run) // worlds fall back to a cache per run
	}
	defer os.RemoveAll(root)
	if warmCache(root) {
		os.Setenv(sharedCacheEnv, root)
	}
	return launch.RunTrackingShortTmp(m.Run)
}

// warmCache compiles and runs the fixture's test once into root/gocache, with
// the environment an L0 run has, and reports whether it succeeded.
func warmCache(root string) bool {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return false
	}
	mod := filepath.Join(root, "warm")
	if os.MkdirAll(mod, 0o700) != nil {
		return false
	}
	for name, body := range map[string]string{"go.mod": goMod, "sum.go": sumGo("a + b"), "sum_test.go": sumTest} {
		if os.WriteFile(filepath.Join(mod, name), []byte(body), 0o600) != nil {
			return false
		}
	}
	cmd := exec.Command(goBin, "test", "./...")
	cmd.Dir = mod
	cmd.Env = append(os.Environ(), "GOCACHE="+filepath.Join(root, "gocache"), "GOMODCACHE="+filepath.Join(root, "gomodcache"),
		"GOFLAGS="+policy.DefaultGoFlags, "GOTOOLCHAIN=local")
	return cmd.Run() == nil
}
