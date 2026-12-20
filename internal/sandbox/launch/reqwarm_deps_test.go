package launch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-549 amended (task 563): a requirement whose dependency inputs differ from
// the ones the live warm cache was built from downloads its own dependencies
// once, with no tool change. The package root is web/, the lockfile is at the
// repository root (the layout that failed offline in production).

// The root lockfile is a dependency input of web/, though it is not in web/.
func TestRequirementFetchAfterRootLockfileChange(t *testing.T) {
	t.Parallel()
	f := newReqFixtureAt(t, "web")
	res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || res.Fetched || f.nFetch(t) != 0 {
		t.Fatalf("no dependency change: %+v, %v, calls %v", res, err, f.lines(t))
	}
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock2\n"})
	res, err = WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || !res.Fetched || res.Dir != ReqCacheDir(f.master, "task/a") || f.nFetch(t) != 1 {
		t.Fatalf("changed root lockfile: %+v, %v, calls %v", res, err, f.lines(t))
	}
	if b, err := os.ReadFile(filepath.Join(res.Dir, "fake-store", "pkg")); err != nil || strings.TrimSpace(string(b)) != "x" {
		t.Errorf("the requirement cache holds no download: %q, %v", b, err)
	}
	// Download only: the dependency scripts and pnpmfile stay off.
	if l := f.lines(t)[0]; !strings.Contains(l, "scripts=true/true") || !strings.Contains(l, "hooks=true/true") {
		t.Errorf("download safety variables missing: %q", l)
	}
}

// The package's own manifest counts too.
func TestRequirementFetchAfterPackageManifestChange(t *testing.T) {
	t.Parallel()
	f := newReqFixtureAt(t, "web")
	writeFiles(t, f.src, map[string]string{"web/package.json": "{\"devDependencies\":{\"@types/node\":\"1\"}}\n"})
	if res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil || !res.Fetched || f.nFetch(t) != 1 {
		t.Fatalf("changed package.json: %+v, %v, calls %v", res, err, f.lines(t))
	}
}

// Once per lockfile content; a lockfile changed again (a repair round) fetches
// again; an unchanged one does not, and the cache stays in use.
func TestRequirementFetchRepeatsOnlyForNewLockfile(t *testing.T) {
	t.Parallel()
	f := newReqFixtureAt(t, "web")
	for _, lock := range []string{"lock2\n", "lock2\n", "lock3\n", "lock3\n"} {
		writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": lock})
		res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
		if err != nil || res.Dir == "" {
			t.Fatalf("lock %q: %+v, %v", lock, res, err)
		}
	}
	if n := f.nFetch(t); n != 2 {
		t.Fatalf("%d downloads for two lockfile contents, want 2", n)
	}
	// Back to the default branch's own lockfile: nothing to download.
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock1\n"})
	f.clearCalls(t)
	if res, err := WarmRequirement(context.Background(), f.req("task/b", "fetch")); err != nil || res.Fetched || f.nFetch(t) != 0 {
		t.Fatalf("unchanged inputs: %+v, %v, calls %v", res, err, f.lines(t))
	}
}

// A live version without a dep-inputs record is never taken as "changed": the
// download needs the record, as D-549 does for the tool record.
func TestRequirementFetchNeedsDependencyRecord(t *testing.T) {
	t.Parallel()
	f := newReqFixtureAt(t, "web")
	live, _ := LiveVersion(f.master)
	if err := os.Remove(filepath.Join(f.master, live, depInputsName)); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock2\n"})
	if res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil || res.Fetched || f.nFetch(t) != 0 {
		t.Fatalf("no record: %+v, %v, calls %v", res, err, f.lines(t))
	}
}

// A root whose profile declares no fetch command never downloads.
func TestRequirementDependencyChangeWithoutFetchCommand(t *testing.T) {
	t.Parallel()
	f := newReqFixtureAt(t, "web")
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock2\n"})
	r := f.req("task/a", "fetch")
	r.Langs[0].Fetch = nil
	if res, err := WarmRequirement(context.Background(), r); err != nil || res.Fetched || f.nFetch(t) != 0 {
		t.Fatalf("no fetch command: %+v, %v, calls %v", res, err, f.lines(t))
	}
}
