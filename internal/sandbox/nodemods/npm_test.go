package nodemods

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const npmTool = "node-22.11|npm-10.9"

// npmShape is an npm workspace: a root package with a lockfile, an .npmrc and
// two members found by a pattern.
func npmShape() map[string]string {
	return map[string]string{
		"package.json":              `{"name":"root","workspaces":["packages/*"]}`,
		"package-lock.json":         `{"lockfileVersion":3}`,
		".npmrc":                    "fund=false\n",
		"mise.toml":                 "[tools]\nnode = \"22\"\n",
		"packages/a/package.json":   `{"name":"a"}`,
		"packages/b/package.json":   `{"name":"b"}`,
		"packages/a/src/index.ts":   "export const a = 1\n",
		"packages/notpkg/readme.md": "not a workspace member\n",
	}
}

// installNpm leaves what npm ci leaves: one flat tree at the root, the member
// links in it, .bin links, and a nested tree in a member that needs its own.
func installNpm(t *testing.T, src string) {
	t.Helper()
	write(t, src, map[string]string{
		"node_modules/dep/index.js":               "module.exports = 41 + 1\n",
		"node_modules/dep/cli.js":                 "#!/usr/bin/env node\n",
		"packages/a/node_modules/nested/index.js": "module.exports = 'nested'\n",
	})
	for link, target := range map[string]string{
		"node_modules/.bin/dep": "../dep/cli.js",
		"node_modules/a":        "../packages/a",
	} {
		if err := os.MkdirAll(filepath.Join(src, filepath.Dir(link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(src, link)); err != nil {
			t.Fatal(err)
		}
	}
}

// cpClone is the test's clone: a faithful copy (symlinks kept), standing in for
// clonefile on a platform that has none.
func cpClone(src, dst string) error {
	return exec.Command("cp", "-R", src, dst).Run()
}

// npmCaptured warms a version dir from an npm workspace in a fresh source and
// returns the version, the source and the record.
func npmCaptured(t *testing.T) (ver, src string, rec Record) {
	t.Helper()
	ver = filepath.Join(t.TempDir(), "v-0")
	src = filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(ver, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, src, npmShape())
	installNpm(t, src)
	p, ok := MakeNpmPlan(src, ".", []string{".npmrc", "mise.toml"}, npmTool)
	if !ok {
		t.Fatal("no npm plan for the workspace")
	}
	u, err := Capture(src, ver, p, mover())
	if err != nil {
		t.Fatal(err)
	}
	rec = Record{".": u}
	if err := SaveRecord(ver, rec); err != nil {
		t.Fatal(err)
	}
	return ver, src, rec
}

func npmCheckout(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "co")
	write(t, d, npmShape())
	return d
}

// test:npm-clone-covers-every-input (D-554): the match key is every file that
// changes what npm ci installs, plus the tool identity and the workspace list.
func TestNpmCloneCoversEveryInput(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(co string) string{
		"package.json": func(co string) string {
			write(t, co, map[string]string{"package.json": `{"name":"root","workspaces":["packages/*"],"dependencies":{"x":"1"}}`})
			return npmTool
		},
		"package-lock.json": func(co string) string {
			write(t, co, map[string]string{"package-lock.json": `{"lockfileVersion":3,"x":1}`})
			return npmTool
		},
		".npmrc": func(co string) string {
			write(t, co, map[string]string{".npmrc": "registry=https://other.example/\n"})
			return npmTool
		},
		"workspace package.json": func(co string) string {
			write(t, co, map[string]string{"packages/b/package.json": `{"name":"b","version":"2"}`})
			return npmTool
		},
		"tool file": func(co string) string {
			write(t, co, map[string]string{"mise.toml": "[tools]\nnode = \"24\"\n"})
			return npmTool
		},
		"node or npm version": func(string) string { return "node-24.0|npm-11.0" },
		"no tool identity":    func(string) string { return "" },
		"a new workspace member": func(co string) string {
			write(t, co, map[string]string{"packages/c/package.json": `{"name":"c"}`})
			return npmTool
		},
		"lock removed": func(co string) string { _ = os.Remove(filepath.Join(co, "package-lock.json")); return npmTool },
		"input is a planted symlink": func(co string) string {
			_ = os.Remove(filepath.Join(co, ".npmrc"))
			_ = os.Symlink("/etc/hosts", filepath.Join(co, ".npmrc"))
			return npmTool
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ver, _, _ := npmCaptured(t)
			co := npmCheckout(t)
			tool := mutate(co)
			if err := CloneNpm(ver, co, ".", tool, cpClone); err == nil {
				t.Fatal("the tree was cloned although an input differs")
			}
			if exists(filepath.Join(co, "node_modules")) || exists(filepath.Join(co, "packages/a/node_modules")) {
				t.Error("a node_modules was left behind by a refused clone")
			}
		})
	}
	t.Run("unchanged inputs clone", func(t *testing.T) {
		t.Parallel()
		ver, _, _ := npmCaptured(t)
		co := npmCheckout(t)
		if err := CloneNpm(ver, co, ".", npmTool, cpClone); err != nil {
			t.Fatal(err)
		}
	})
}

// test:npm-clone-is-a-private-writable-copy (D-554): the checkout gets real
// directories and files (no link into the warm cache) with the links of the
// tree intact at every position; writes into it, in two checkouts, change
// neither the warmed copy nor each other.
func TestNpmCloneIsAPrivateWritableCopy(t *testing.T) {
	t.Parallel()
	ver, _, rec := npmCaptured(t)
	stored := filepath.Join(ver, StoreDir, rec["."].Dir)
	a, b := npmCheckout(t), npmCheckout(t)
	for _, co := range []string{a, b} {
		if err := CloneNpm(ver, co, ".", npmTool, cpClone); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"node_modules", "node_modules/dep", "packages/a/node_modules", "packages/a/node_modules/nested"} {
		fi, err := os.Lstat(filepath.Join(a, p))
		if err != nil || !fi.IsDir() {
			t.Errorf("%s is not a real directory in the checkout: %v", p, err)
		}
	}
	if got, _ := os.Readlink(filepath.Join(a, "node_modules/.bin/dep")); got != "../dep/cli.js" {
		t.Errorf(".bin link = %q", got)
	}
	if got, _ := os.Readlink(filepath.Join(a, "node_modules/a")); got != "../packages/a" {
		t.Errorf("workspace link = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(a, "node_modules/dep/index.js")); string(b) != "module.exports = 41 + 1\n" {
		t.Errorf("cloned file content = %q", b)
	}
	if err := os.WriteFile(filepath.Join(a, "node_modules/dep/index.js"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("a clone must be writable: %v", err)
	}
	write(t, a, map[string]string{"node_modules/new/file": "x"})
	if got, _ := os.ReadFile(filepath.Join(stored, "node_modules/dep/index.js")); string(got) != "module.exports = 41 + 1\n" {
		t.Errorf("the warmed copy was written through the clone: %q", got)
	}
	if exists(filepath.Join(stored, "node_modules/new")) || exists(filepath.Join(b, "node_modules/new")) {
		t.Error("a write reached the warmed copy or the other checkout")
	}
	if got, _ := os.ReadFile(filepath.Join(b, "node_modules/dep/index.js")); string(got) != "module.exports = 41 + 1\n" {
		t.Errorf("the other checkout changed: %q", got)
	}
}

// test:npm-clone-falls-back-to-install (D-554): anything short of a whole clone
// is an error that leaves the checkout without node_modules (so npm ci runs):
// no record, a unit without its tree, a clone that fails or crosses a volume
// (never a byte copy), a checkout that already has a node_modules.
func TestNpmCloneFallsBackToInstall(t *testing.T) {
	t.Parallel()
	failing := func(string, string) error { return errors.New("cross-device link") }
	partial := func(_, dst string) error { // leaves a half-made tree at the target, then fails
		return errors.Join(os.MkdirAll(filepath.Join(dst, "half"), 0o755), errors.New("partial"))
	}
	for name, tc := range map[string]struct {
		setup func(ver, co string, rec Record)
		clone func(string, string) error
	}{
		"no record": {func(ver, _ string, _ Record) { _ = os.Remove(filepath.Join(ver, RecordName)) }, cpClone},
		"unit tree removed": {func(ver, _ string, rec Record) {
			_ = os.RemoveAll(filepath.Join(ver, StoreDir, rec["."].Dir))
		}, cpClone},
		"member tree missing from the unit": {func(ver, _ string, rec Record) {
			_ = os.RemoveAll(filepath.Join(ver, StoreDir, rec["."].Dir, "packages/a/node_modules"))
		}, cpClone},
		"clone fails (other volume, no clone support)": {func(string, string, Record) {}, failing},
		"clone fails after the first position": {func(string, string, Record) {}, func(src, dst string) error {
			if strings.HasSuffix(dst, "packages/a/node_modules") {
				return errors.New("EXDEV")
			}
			return cpClone(src, dst)
		}},
		"a clone that errors midway": {func(string, string, Record) {}, partial},
		"checkout already has node_modules": {func(_, co string, _ Record) {
			write(t, co, map[string]string{"node_modules/own/file": "x"})
		}, cpClone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ver, _, rec := npmCaptured(t)
			co := npmCheckout(t)
			tc.setup(ver, co, rec)
			if err := CloneNpm(ver, co, ".", npmTool, tc.clone); err == nil {
				t.Fatal("clone reported success")
			}
			if name == "checkout already has node_modules" {
				if !exists(filepath.Join(co, "node_modules/own/file")) {
					t.Error("a real node_modules of the checkout was removed")
				}
				return
			}
			for _, p := range []string{"node_modules", "packages/a/node_modules", "packages/b/node_modules"} {
				if exists(filepath.Join(co, p)) {
					t.Errorf("%s was left behind: npm ci would not be the plain fallback", p)
				}
			}
		})
	}
}

// test:npm-capture-is-atomic (D-554): a capture that fails or is cut off names
// no usable unit: the failed one is removed, a leftover temporary directory is
// never cloned from, and the record alone says which tree is whole.
func TestNpmCaptureIsAtomic(t *testing.T) {
	t.Parallel()
	ver := filepath.Join(t.TempDir(), "v-0")
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, npmShape()) // no install: the root has no node_modules
	p, ok := MakeNpmPlan(src, ".", nil, npmTool)
	if !ok {
		t.Fatal("no plan")
	}
	if _, err := Capture(src, ver, p, mover()); err == nil {
		t.Fatal("capture without a root node_modules succeeded")
	}
	if es, _ := os.ReadDir(filepath.Join(ver, StoreDir)); len(es) != 0 {
		t.Errorf("a failed capture left %d entries in the store", len(es))
	}
	// A crash: a whole-looking tree under a temporary name, no record.
	write(t, ver, map[string]string{"node-modules/.tmp-crashed/node_modules/dep/index.js": "x"})
	co := npmCheckout(t)
	if err := CloneNpm(ver, co, ".", npmTool, cpClone); err == nil {
		t.Error("cloned from an interrupted capture")
	}
	if exists(filepath.Join(co, "node_modules")) {
		t.Error("node_modules appeared from an interrupted capture")
	}
}

// test:npm-units-are-not-linked (D-554): Sync, which links pnpm units, leaves a
// root whose unit is an npm clone unit alone: nothing in the checkout points
// into the cache.
func TestNpmUnitsAreNotLinked(t *testing.T) {
	t.Parallel()
	ver, _, _ := npmCaptured(t)
	co := npmCheckout(t)
	if got := Sync(ver, co); len(got) != 0 {
		t.Errorf("Sync linked %v", got)
	}
	if exists(filepath.Join(co, "node_modules")) {
		t.Error("Sync made a node_modules for an npm unit")
	}
}

// test:npm-plan-needs-a-lock (D-554): no npm lock file (or an unsafe workspace
// pattern) means no unit: npm install without a lock is not reproducible.
func TestNpmPlanNeedsALock(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, npmShape())
	if p, ok := MakeNpmPlan(src, "packages/a", nil, npmTool); !ok || p.Base != "." || len(p.Workspaces) != 2 || p.Kind != KindNpm {
		t.Errorf("plan from a member = %+v, %v", p, ok)
	}
	if _, ok := MakeNpmPlan(src, ".", nil, ""); ok {
		t.Error("a plan without a tool identity")
	}
	_ = os.Remove(filepath.Join(src, "package-lock.json"))
	if _, ok := MakeNpmPlan(src, ".", nil, npmTool); ok {
		t.Error("a plan without a lock file")
	}
	write(t, src, map[string]string{"npm-shrinkwrap.json": "{}", "package.json": `{"workspaces":["../escape/*"]}`})
	if _, ok := MakeNpmPlan(src, ".", nil, npmTool); ok {
		t.Error("a plan with a workspace outside the checkout")
	}
}

// TestNpmToolIdentity: the identity changes with the npm file and is empty
// without npm.
func TestNpmToolIdentity(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got := ToolIdentity([]string{"PATH=" + dir}); got != "" {
		t.Errorf("identity without npm = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "npm"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := ToolIdentity([]string{"PATH=" + dir})
	if a == "" {
		t.Fatal("no identity with npm on PATH")
	}
	if err := os.WriteFile(filepath.Join(dir, "npm"), []byte("#!/bin/sh\n# v2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if b := ToolIdentity([]string{"PATH=" + dir}); a == b {
		t.Error("a different npm file has the same identity")
	}
}
