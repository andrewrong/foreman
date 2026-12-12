package launch

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

const nodeWsLock = "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n  web:\n    dependencies: {}\n"

// fakePnpm installs like pnpm does in a root workspace with member web: the
// virtual store below the root, a link in each member, and the package store.
const fakePnpm = `#!/bin/sh
echo x > "$PNPM_STORE/pkg"
root=$(dirname "$PWD")
mkdir -p "$root/node_modules/.pnpm/dep@1/node_modules/dep" "$root/node_modules/.vite" "$PWD/node_modules"
echo 'module.exports = 42' > "$root/node_modules/.pnpm/dep@1/node_modules/dep/index.js"
ln -s .pnpm/dep@1/node_modules/dep "$root/node_modules/dep"
ln -s ../../node_modules/.pnpm/dep@1/node_modules/dep "$PWD/node_modules/dep"
`

// nodeEnv warms a checkout shaped like a root pnpm workspace with member web
// (the language warm-up is a fake pnpm) and returns the cache env, the warm
// description and the policy of a Run whose checkout is e.repo.
func nodeEnv(t *testing.T) (*cacheEnv, Warm) {
	t.Helper()
	e := newCacheEnv(t)
	bin := filepath.Join(e.root, "bin")
	if err := os.MkdirAll(filepath.Join(e.root, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.repo, "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte(fakePnpm), 0o700); err != nil {
		t.Fatal(err)
	}
	e.path = bin + ":" + e.path
	// A pure node project: with no go.mod the warm-up runs no go step, so the test
	// never pays for a cold GOCACHE compile (60s on a loaded CI shard).
	for _, f := range []string{"go.mod", "sum.go", "sum_test.go"} {
		if err := os.Remove(filepath.Join(e.repo, f)); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, e.repo, map[string]string{"go.sum": "", "pnpm-lock.yaml": nodeWsLock, "pnpm-workspace.yaml": "packages:\n  - web\n",
		"package.json": `{"name":"root"}`, "web/package.json": `{"name":"web"}`})
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{filepath.Join(e.root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	w := Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: e.path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: "web", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}, Commands: [][]string{{"pnpm", "install"}}}}}
	return e, w
}

func isSymlink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func pathExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// prepareRun runs the prepare install the way the stage runner does: a pnpm
// install that only leaves a marker file when it really runs.
func prepareRun(t *testing.T, e *cacheEnv) {
	t.Helper()
	runPrepare(t, e, []string{prepnpm(t, e), "install", "--frozen-lockfile"})
}

func prepnpm(t *testing.T, e *cacheEnv) string {
	t.Helper()
	p := filepath.Join(e.root, "prebin", "pnpm")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"$*\" > prepared\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func runPrepare(t *testing.T, e *cacheEnv, argv []string) {
	t.Helper()
	var out bytes.Buffer
	ex, err := Launcher{PassThrough: true}.Run(context.Background(), e.depsPolicy(t), argv,
		IO{Dir: "web", Stdout: &out, Stderr: &out, SkipIfLinked: true})
	if err != nil || ex.Code != 0 {
		t.Fatalf("prepare = %+v, %v\n%s", ex, err, out.String())
	}
}

// TestNodeModulesRunLinksTheWarmInstallAndSkipsPrepare: D-180, from the warm-up
// to a Run through the launcher: the warm-up leaves no node_modules in the
// checkout it installed in, a Run with the same inputs gets links at the root and
// at the member (nothing copied), reads the package through them, and its prepare
// install does not run; a lock edited between two processes of one Run drops the
// links and the ordinary prepare runs.
func TestNodeModulesRunLinksTheWarmInstallAndSkipsPrepare(t *testing.T) {
	t.Parallel()
	e, w := nodeEnv(t)
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if pathExists(filepath.Join(e.repo, "node_modules")) || pathExists(filepath.Join(e.repo, "web/node_modules")) {
		t.Fatal("the warm-up left node_modules in the checkout it installed in")
	}
	live, err := LiveVersion(e.master)
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := nodemods.LoadRecord(filepath.Join(e.master, live)); !ok || len(rec) != 1 {
		t.Fatalf("node record = %v, %v", rec, ok)
	}
	// A fresh checkout of the same commit: no node_modules.
	prepareRun(t, e)
	if pathExists(filepath.Join(e.repo, "web/prepared")) {
		t.Fatal("prepare ran although the install was linked")
	}
	for _, p := range []string{"node_modules/dep", "node_modules/.pnpm", "web/node_modules/dep"} {
		if !isSymlink(filepath.Join(e.repo, p)) {
			t.Errorf("%s is not a link", p)
		}
	}
	if pathExists(filepath.Join(e.repo, "node_modules/.vite")) {
		t.Error("a tool cache directory was linked")
	}
	// Only the install is redundant: any other command of the same root runs.
	for _, argv := range [][]string{{prepnpm(t, e), "run", "build"}, {"sh", "-c", "echo other > prepared"}} {
		runPrepare(t, e, argv)
		if !pathExists(filepath.Join(e.repo, "web/prepared")) {
			t.Fatalf("%v was skipped at a linked root", argv)
		}
		if err := os.Remove(filepath.Join(e.repo, "web/prepared")); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	ex, err := Launcher{PassThrough: true}.Run(context.Background(), e.depsPolicy(t), []string{"sh", "-c", "cat node_modules/dep/index.js"}, IO{Dir: "web", Stdout: &out, Stderr: &out})
	if err != nil || ex.Code != 0 || !strings.Contains(out.String(), "module.exports = 42") {
		t.Fatalf("read through links = %+v, %v, %q", ex, err, out.String())
	}
	if n := len(files(t, e.run)); n > 40 {
		t.Errorf("run dir holds %d files: node_modules was copied", n)
	}
	// The lock changes while the Run is alive: the next process drops the links.
	writeFiles(t, e.repo, map[string]string{"pnpm-lock.yaml": nodeWsLock + "# edited\n"})
	prepareRun(t, e)
	if !pathExists(filepath.Join(e.repo, "web/prepared")) {
		t.Error("a changed lock must run the ordinary prepare")
	}
	if pathExists(filepath.Join(e.repo, "node_modules")) || pathExists(filepath.Join(e.repo, "web/node_modules")) {
		t.Error("the links of the old install were left after the lock changed")
	}
}

// TestNodeModulesNeverFailsARunOverARealDirectory: a node_modules the Run made
// itself is left alone, prepare runs, and the Run succeeds.
func TestNodeModulesNeverFailsARunOverARealDirectory(t *testing.T) {
	t.Parallel()
	e, w := nodeEnv(t)
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if err := os.MkdirAll(filepath.Join(e.repo, "web/node_modules/own"), 0o755); err != nil {
		t.Fatal(err)
	}
	prepareRun(t, e)
	if !pathExists(filepath.Join(e.repo, "web/prepared")) || !pathExists(filepath.Join(e.repo, "web/node_modules/own")) {
		t.Error("prepare must run and the real node_modules must stay")
	}
	if pathExists(filepath.Join(e.repo, "node_modules")) {
		t.Error("the root was linked although the member could not be")
	}
}

// TestNodeModulesAdoptedCacheIsExtendedInPlace: D-180, the live cache of an older
// foreman (a version without node_modules or a node-inputs record) is not
// current; the next warm-up extends that version in place (same version, no
// format change, entries already there untouched), installs once, records the
// unit, and the pass after it is a no-op.
func TestNodeModulesAdoptedCacheIsExtendedInPlace(t *testing.T) {
	t.Parallel()
	e, w := nodeEnv(t)
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	live, _ := LiveVersion(e.master)
	dir := filepath.Join(e.master, live)
	if err := os.Remove(filepath.Join(dir, nodemods.RecordName)); err != nil { // the cache as v-0 was left
		t.Fatal(err)
	}
	removeAllWritable(filepath.Join(dir, nodemods.StoreDir))
	if WarmCurrent(e.master, "c1") {
		t.Fatal("a cache without a node-inputs record must not be current")
	}
	prepareRun(t, e)
	if !pathExists(filepath.Join(e.repo, "web/prepared")) {
		t.Fatal("without a unit the Run must install")
	}
	if err := os.Remove(filepath.Join(e.repo, "web/prepared")); err != nil {
		t.Fatal(err)
	}
	before := files(t, dir)
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("adopting warm = %+v, %v", res, err)
	}
	if again, _ := LiveVersion(e.master); again != live {
		t.Errorf("live version %s -> %s: the pass must extend it in place", live, again)
	}
	for f := range before {
		if _, err := os.Lstat(filepath.Join(dir, f)); err != nil {
			t.Errorf("entry %s is gone: %v", f, err)
		}
	}
	if !WarmCurrent(e.master, "c1") {
		t.Fatal("the unit is recorded, the cache must be current")
	}
	prepareRun(t, e)
	if pathExists(filepath.Join(e.repo, "web/prepared")) || !isSymlink(filepath.Join(e.repo, "web/node_modules/dep")) {
		t.Error("after adoption a Run must be linked and skip prepare")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || res.Warmed {
		t.Fatalf("second pass = %+v, %v, want a no-op", res, err)
	}
}
