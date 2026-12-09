package check

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// D-359: a health check keeps its run directory for the next check, and a
// language cache it cloned from the warm version (the npm cache) was kept as it
// was cloned: a warm-up that later added a package to the warm version (the
// lock file changed, typescript 5.9.2 -> 5.9.3) never reached the next
// offline install, which died with ENOTCACHED although the warm-up said ok.
// The command below stands for `npm install --offline`: it needs the tarball in
// the cache the run sees as npm_config_cache.
func TestHealthCheckSeesPackagesAddedToWarmCache(t *testing.T) {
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
	if res, err := launch.WarmCache(ctx, launch.Warm{Master: master, Src: src, Commit: "c1", Path: w.env.Policy.Path}); err != nil {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	version, err := launch.LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	warmNpm := filepath.Join(master, version, "npm")
	putFile(t, filepath.Join(warmNpm, "typescript-5.9.2.tgz"), "old", 0o600) // what the first warm-up fetched
	w.env.Policy.ProjectCacheDir = master
	w.env.Policy.CacheRoot = ""
	w.env.Policy.LangCaches = map[string]string{"npm_config_cache": "npm"}

	needs := func(tgz string) HealthRequest {
		r := w.healthReq(head, []string{"sh", "-c", `test -f "$npm_config_cache/` + tgz + `"`})
		return r
	}
	if h, err := RunHealth(ctx, w.env, needs("typescript-5.9.2.tgz")); err != nil || !h.OK {
		t.Fatalf("first check: %+v %v", h, err)
	}
	// The next warm-up extends the live version in place with the new tarball.
	putFile(t, filepath.Join(warmNpm, "typescript-5.9.3.tgz"), "new", 0o600)
	if h, err := RunHealth(ctx, w.env, needs("typescript-5.9.3.tgz")); err != nil || !h.OK {
		t.Fatalf("second check does not see the tarball the warm-up added: %+v %v", h, err)
	}
}
