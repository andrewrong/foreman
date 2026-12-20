package launch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// fakeNpm is an npm ci that logs every run (outside the checkout) and leaves
// what npm leaves: a flat tree with a .bin link.
const fakeNpm = `#!/bin/sh
echo "$@" >> "$(dirname "$0")/ci.log"
mkdir -p node_modules/dep node_modules/.bin
echo 'module.exports = 42' > node_modules/dep/index.js
echo '#!/bin/sh' > node_modules/dep/cli.js
ln -s ../dep/cli.js node_modules/.bin/dep
`

const npmLock = `{"lockfileVersion":3,"packages":{}}`

func cpClone(src, dst string) error { return exec.Command("/bin/cp", "-R", src, dst).Run() }

// npmEnv warms a root npm project (the warm-up is a fake npm ci).
func npmEnv(t *testing.T) (*cacheEnv, Warm) {
	t.Helper()
	e := newCacheEnv(t)
	bin := filepath.Join(e.root, "bin")
	for _, d := range []string{filepath.Join(e.root, "db"), bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte(fakeNpm), 0o700); err != nil {
		t.Fatal(err)
	}
	e.path = bin + ":" + e.path
	for _, f := range []string{"go.mod", "sum.go", "sum_test.go"} {
		if err := os.Remove(filepath.Join(e.repo, f)); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, e.repo, map[string]string{"go.sum": "", "package.json": `{"name":"root"}`, "package-lock.json": npmLock, ".npmrc": "fund=false\n"})
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{filepath.Join(e.root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	w := Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: e.path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Commands: [][]string{{"npm", "ci"}}}}}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	return e, w
}

// npmCiRuns counts the npm ci processes that really ran (the warm-up's is one).
func npmCiRuns(t *testing.T, e *cacheEnv) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, "bin", "ci.log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

// prepareNpm runs the prepare step the way the stage runner does and returns its
// output.
func prepareNpm(t *testing.T, e *cacheEnv, l Launcher, argv []string, skipIfLinked bool) string {
	t.Helper()
	argv = append([]string{filepath.Join(e.root, "bin", "npm")}, argv[1:]...) // the fake, by path
	var out bytes.Buffer
	ex, err := l.Run(context.Background(), e.depsPolicy(t), argv, IO{Dir: ".", Stdout: &out, Stderr: &out, SkipIfLinked: skipIfLinked})
	if err != nil || ex.Code != 0 {
		t.Fatalf("prepare = %+v, %v\n%s", ex, err, out.String())
	}
	return out.String()
}

func liveDir(t *testing.T, e *cacheEnv) string {
	t.Helper()
	live, err := LiveVersion(e.master)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(e.master, live)
}

// TestNpmCloneReplacesTheInstallOfUnchangedInputs: D-554, from the warm-up to a
// check prepare through the launcher: the warm-up captures the npm install as a
// clone unit (nothing left in the checkout, nothing linked); a prepare npm ci
// with unchanged inputs gets a private real copy of it with the .bin link, and
// npm ci does not run; writing into it leaves the warmed copy alone.
func TestNpmCloneReplacesTheInstallOfUnchangedInputs(t *testing.T) {
	t.Parallel()
	e, _ := npmEnv(t)
	if pathExists(filepath.Join(e.repo, "node_modules")) {
		t.Fatal("the warm-up left node_modules in the checkout it installed in")
	}
	ver := liveDir(t, e)
	rec, ok := nodemods.LoadRecord(ver)
	if !ok || len(rec) != 1 || rec["."].Kind != nodemods.KindNpm {
		t.Fatalf("record = %+v, %v", rec, ok)
	}
	l := Launcher{PassThrough: true, CloneDir: cpClone}
	out := prepareNpm(t, e, l, []string{"npm", "ci", "--offline"}, true)
	if n := npmCiRuns(t, e); n != 1 {
		t.Fatalf("npm ci ran %d times, want only the warm-up's\n%s", n, out)
	}
	if !strings.Contains(out, "cloned from the warm cache") {
		t.Errorf("no clone line in the output: %q", out)
	}
	for _, p := range []string{"node_modules", "node_modules/dep"} {
		if fi, err := os.Lstat(filepath.Join(e.repo, p)); err != nil || !fi.IsDir() {
			t.Errorf("%s is not a real directory: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "node_modules/dep/index.js")); string(b) != "module.exports = 42\n" {
		t.Errorf("package content = %q", b)
	}
	if got, _ := os.Readlink(filepath.Join(e.repo, "node_modules/.bin/dep")); got != "../dep/cli.js" {
		t.Errorf(".bin link = %q", got)
	}
	if err := os.WriteFile(filepath.Join(e.repo, "node_modules/dep/index.js"), []byte("session\n"), 0o644); err != nil {
		t.Fatalf("the clone is not writable: %v", err)
	}
	stored := filepath.Join(ver, nodemods.StoreDir, rec["."].Dir, "node_modules/dep/index.js")
	if b, _ := os.ReadFile(stored); string(b) != "module.exports = 42\n" {
		t.Errorf("the warmed copy was written: %q", b)
	}
}

// TestNpmCloneFallsBackToCi: D-554: whatever stops the clone, npm ci runs
// as before, the output says why, and no byte copy is made by the launcher.
func TestNpmCloneFallsBackToCi(t *testing.T) {
	t.Parallel()
	failing := func(string, string) error { return errors.New("cross-device link") }
	for name, tc := range map[string]struct {
		clone func(string, string) error
		argv  []string
		skip  bool
		edit  func(t *testing.T, e *cacheEnv)
		note  string
	}{
		"lock changed": {cpClone, []string{"npm", "ci", "--offline"}, true, func(t *testing.T, e *cacheEnv) {
			writeFiles(t, e.repo, map[string]string{"package-lock.json": `{"lockfileVersion":3,"packages":{"x":{}}}`})
		}, "differ"},
		"npmrc changed": {cpClone, []string{"npm", "ci"}, true, func(t *testing.T, e *cacheEnv) {
			writeFiles(t, e.repo, map[string]string{".npmrc": "registry=https://other.example/\n"})
		}, "differ"},
		"npm replaced": {cpClone, []string{"npm", "ci"}, true, func(t *testing.T, e *cacheEnv) {
			if err := os.WriteFile(filepath.Join(e.root, "bin", "npm"), []byte(fakeNpm+"# a newer npm\n"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "differ"},
		"clone fails (other volume or no clone support)": {failing, []string{"npm", "ci"}, true, nil, "cross-device"},
		"not a prepare step":                             {cpClone, []string{"npm", "ci"}, false, nil, ""},
		"flag that changes the install":                  {cpClone, []string{"npm", "ci", "--omit=dev"}, true, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := npmEnv(t)
			if tc.edit != nil {
				tc.edit(t, e)
			}
			out := prepareNpm(t, e, Launcher{PassThrough: true, CloneDir: tc.clone}, tc.argv, tc.skip)
			if n := npmCiRuns(t, e); n != 2 {
				t.Fatalf("npm ci runs = %d, want the warm-up's and this one\n%s", n, out)
			}
			if tc.note != "" && !strings.Contains(out, "clone not used") || !strings.Contains(out, tc.note) {
				t.Errorf("output lacks the reason %q: %q", tc.note, out)
			}
			if b, _ := os.ReadFile(filepath.Join(e.repo, "node_modules/dep/index.js")); string(b) != "module.exports = 42\n" {
				t.Errorf("the install did not leave its tree: %q", b)
			}
		})
	}
}

// TestNpmCloneUsesTheRealCloneOnMac: with no injected clone the platform's
// clonefile is used (one volume: the temp root and the cache are the same).
func TestNpmCloneUsesTheRealCloneOnMac(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("clonefile is an APFS call")
	}
	e, _ := npmEnv(t)
	probe := filepath.Join(e.root, "probe")
	if err := os.MkdirAll(probe, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cloneDir(probe, probe+"-clone"); err != nil {
		t.Skipf("this volume cannot clone: %v", err)
	}
	out := prepareNpm(t, e, Launcher{PassThrough: true}, []string{"npm", "ci", "--offline"}, true)
	if n := npmCiRuns(t, e); n != 1 {
		t.Fatalf("npm ci ran %d times\n%s", n, out)
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "node_modules/dep/index.js")); string(b) != "module.exports = 42\n" {
		t.Errorf("content = %q", b)
	}
}
