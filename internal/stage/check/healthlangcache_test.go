package check

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-359: a health run directory is kept, and its clone of the warm npm cache
// never saw a package a later warm-up added (ENOTCACHED although warmed). The
// command stands for `npm ci --offline`: it needs the tarball in npm_config_cache.
func TestHealthCheckSeesPackagesAddedToWarmCache(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	head := w.fetchHead()

	master, version := warmNoGoProject(t, w)
	warmNpm := filepath.Join(master, version, "npm")
	testkit.WriteFileMode(t, filepath.Join(warmNpm, "typescript-5.9.2.tgz"), "old", 0o600) // what the first warm-up fetched
	w.env.Policy.ProjectCacheDir, w.env.Policy.CacheRoot = master, ""
	w.env.Policy.LangCaches = map[string]string{"npm_config_cache": "npm"}

	needs := func(tgz string) HealthRequest {
		return w.healthReq(head, []string{"sh", "-c", `test -f "$npm_config_cache/` + tgz + `"`})
	}
	if h, err := RunHealth(context.Background(), w.env, needs("typescript-5.9.2.tgz")); err != nil || !h.OK {
		t.Fatalf("first check: %+v %v", h, err)
	}
	// The next warm-up extends the live version in place with the new tarball.
	testkit.WriteFileMode(t, filepath.Join(warmNpm, "typescript-5.9.3.tgz"), "new", 0o600)
	if h, err := RunHealth(context.Background(), w.env, needs("typescript-5.9.3.tgz")); err != nil || !h.OK {
		t.Fatalf("second check does not see the tarball the warm-up added: %+v %v", h, err)
	}
}

// D-485: a health run directory made before any warm version existed (the
// first onboarding rehearsal, a daemon check ahead of the first warm-up) holds
// npm's own files in its cache copy (_logs). The next run, once a version is
// warm, must clone the warm cache instead of keeping that copy, or `npm ci
// --offline` fails with ENOTCACHED although the project is warmed.
func TestHealthRunDirMadeBeforeWarmUpGetsTheWarmCache(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	head := w.fetchHead()
	w.env.Policy.CacheRoot = ""
	w.env.Policy.LangCaches = map[string]string{"npm_config_cache": "npm"}

	w.env.Policy.ProjectCacheDir = filepath.Join(w.root, "no-cache-yet") // a cache master without a warm version
	testkit.WriteFileMode(t, filepath.Join(w.env.Policy.ProjectCacheDir, ".keep"), "", 0o600)
	npmLogs := []string{"sh", "-c", `mkdir -p "$npm_config_cache/_logs" && : > "$npm_config_cache/_logs/debug.log"`}
	if h, err := RunHealth(context.Background(), w.env, w.healthReq(head, npmLogs)); err != nil || !h.OK {
		t.Fatalf("run before any warm-up: %+v %v", h, err)
	}

	master, version := warmNoGoProject(t, w)
	testkit.WriteFileMode(t, filepath.Join(master, version, "npm", "yallist-3.1.1.tgz"), "tarball", 0o600)
	w.env.Policy.ProjectCacheDir = master
	needs := []string{"sh", "-c", `test -f "$npm_config_cache/yallist-3.1.1.tgz"`}
	if h, err := RunHealth(context.Background(), w.env, w.healthReq(head, needs)); err != nil || !h.OK {
		t.Fatalf("run after the warm-up keeps the copy made before it: %+v %v", h, err)
	}
}

// warmNoGoProject is a real warm-up of a checkout without go.mod: it makes a
// live cache version but runs no go step (a cold GOCACHE compile took 60s on a
// loaded CI shard). For tests about cache cloning, not about Go.
func warmNoGoProject(t *testing.T, w *world) (master, version string) {
	t.Helper()
	src := filepath.Join(w.root, "warmsrc")
	master = filepath.Join(w.root, "cache")
	testkit.WriteFileMode(t, filepath.Join(src, "README"), "x", 0o600)
	testkit.WriteFileMode(t, filepath.Join(master, ".keep"), "", 0o600)
	if res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: w.env.Policy.Path}); err != nil {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	version, err := launch.LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	return master, version
}

// warmGoProject runs a real warm-up of the Go project the world checks and
// returns the cache master, its live version and the warm result.
func warmGoProject(t *testing.T, w *world) (master, version string, res launch.WarmResult) {
	t.Helper()
	src := filepath.Join(w.root, "warmsrc")
	master = filepath.Join(w.root, "cache")
	for n, c := range map[string]string{"go.mod": goMod, "go.sum": "", "sum.go": sumGo("a + b"), "sum_test.go": sumTest} {
		testkit.WriteFileMode(t, filepath.Join(src, n), c, 0o600)
	}
	testkit.WriteFileMode(t, filepath.Join(master, ".keep"), "", 0o600)
	res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: w.env.Policy.Path})
	if err != nil {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	if version, err = launch.LiveVersion(master); err != nil {
		t.Fatal(err)
	}
	return master, version, res
}
