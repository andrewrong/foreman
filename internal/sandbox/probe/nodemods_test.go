package probe

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

const wsLock = "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n  web:\n    dependencies: {}\n"

// fakePnpm installs the way pnpm does in a root workspace with member web: the
// virtual store below the root, a relative link in each position, the store.
const fakePnpm = `#!/bin/sh
echo x > "$PNPM_STORE/pkg"
root=$(dirname "$PWD")
mkdir -p "$root/node_modules/.pnpm/dep@1/node_modules/dep" "$PWD/node_modules"
echo 'exports.answer = 42' > "$root/node_modules/.pnpm/dep@1/node_modules/dep/index.js"
ln -s .pnpm/dep@1/node_modules/dep "$root/node_modules/dep"
ln -s ../../node_modules/.pnpm/dep@1/node_modules/dep "$PWD/node_modules/dep"
`

func workspaceFiles(t *testing.T, dir string, lock string) {
	t.Helper()
	mustWrite(t, filepath.Join(dir, "pnpm-lock.yaml"), lock)
	mustWrite(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - web\n")
	mustWrite(t, filepath.Join(dir, "package.json"), `{"name":"root"}`)
	mustWrite(t, filepath.Join(dir, "web/package.json"), `{"name":"web"}`)
}

// TestLinkedNodeModulesInSrt: D-180 in the real sandbox. The warm-up installs a
// root workspace once; a Run with the same inputs gets symlinks into the leased
// warm version, node resolves a dependency through them (realpath into the
// version, which is allowRead), the shared install cannot be written, the
// prepare install does not run, and a changed lock gives the ordinary install
// with no link left behind.
func TestLinkedNodeModulesInSrt(t *testing.T) {
	e := newAllowlistEnv(t)
	bin := filepath.Join(e.root, "bin")
	mustWrite(t, filepath.Join(bin, "pnpm"), fakePnpm)
	if err := os.Chmod(filepath.Join(bin, "pnpm"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, filepath.Join(e.home, "db"))
	src := filepath.Join(e.root, "warmsrc")
	workspaceFiles(t, src, wsLock)
	path := bin + ":" + filepath.Join(e.goRoot, "bin") + ":/usr/bin:/bin"
	sb := &launch.LangSandbox{Launcher: launch.Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path,
		DenyWrite:  []string{filepath.Join(e.home, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: allowlistEmail, DefaultBranch: "main"}}}
	master := filepath.Join(e.home, "cache/p")
	if res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb,
		Langs: []launch.LangWarm{{Lang: "typescript", Dir: "web", Caches: map[string]string{"PNPM_STORE": "pnpm-store"},
			Commands: [][]string{{"pnpm", "install"}}}}}); err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	workspaceFiles(t, e.session, wsLock)
	fakeBin := filepath.Join(e.session, "fakebin", "pnpm") // a pnpm install is what a linked root skips
	if err := os.MkdirAll(filepath.Dir(fakeBin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho ran > prepared\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prepare := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
		defer cancel()
		var out bytes.Buffer
		ex, err := e.launcher.Run(ctx, e.pol, []string{fakeBin, "install"}, launch.IO{Dir: "web", Stdout: &out, Stderr: &out, SkipIfLinked: true})
		if err != nil || ex.Code != 0 {
			t.Fatalf("prepare = %+v, %v\n%s", ex, err, out.String())
		}
	}
	prepare()
	if _, err := os.Lstat(filepath.Join(e.session, "web/prepared")); err == nil {
		t.Fatal("prepare ran although the install was linked")
	}
	for _, p := range []string{"node_modules/dep", "web/node_modules/dep"} {
		if fi, err := os.Lstat(filepath.Join(e.session, p)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a link: %v", p, err)
		}
	}
	// node is read through the policy's read_paths like the Go toolchain is.
	nodeDir, err := filepath.EvalSymlinks(os.Getenv("FOREMAN_TEST_NODE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	nodePol, err := policy.New(policy.Inputs{
		SessionRepo: e.session, RunTmp: e.runDir, ProjectCacheDir: master, OwnerHome: e.owner,
		DenyWrite:  []string{filepath.Join(e.home, "db"), filepath.Join(e.home, "config"), e.mirror},
		DenyRoots:  []string{e.data},
		MirrorRepo: e.mirror, ReadPaths: []string{filepath.Dir(nodeDir)}, Path: nodeDir + ":/usr/bin:/bin",
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	shNode := func(script string) shResult {
		t.Helper()
		var out, errb bytes.Buffer
		ex, err := e.launcher.Run(context.Background(), nodePol, []string{"/bin/sh", "-c", script}, launch.IO{Stdout: &out, Stderr: &errb})
		if err != nil {
			t.Fatal(err)
		}
		return shResult{code: ex.Code, stdout: strings.TrimSpace(out.String()), stderr: trim(errb.String())}
	}
	if r := shNode(`cd web && node -e "console.log(require('dep').answer)"`); r.code != 0 || r.stdout != "42" {
		t.Fatalf("node through the links = %+v", r)
	}
	if r := shNode(`echo changed > web/node_modules/dep/index.js`); r.code == 0 {
		t.Fatal("the shared install was written through the links")
	}
	if r := shNode(`echo x > web/node_modules/own && cat web/node_modules/own`); r.code != 0 || r.stdout != "x" {
		t.Errorf("the Run's own node_modules directory must stay writable: %+v", r)
	}
	mustWrite(t, filepath.Join(e.session, "pnpm-lock.yaml"), wsLock+"# edited\n")
	prepare()
	if _, err := os.Lstat(filepath.Join(e.session, "web/prepared")); err != nil {
		t.Fatal("a changed lock must run the ordinary prepare")
	}
	for _, p := range []string{"node_modules", "web/node_modules/dep"} {
		if _, err := os.Lstat(filepath.Join(e.session, p)); err == nil {
			t.Errorf("%s survived the lock change", p)
		}
	}
}
