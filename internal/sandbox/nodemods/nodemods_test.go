package nodemods

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const wsLock = "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n  web:\n    dependencies: {}\n"

// optdeskShape is a pnpm workspace like the one this feature was built for: a
// root package with a lockfile, a workspace file and one member, web.
func optdeskShape() map[string]string {
	return map[string]string{
		"pnpm-lock.yaml":      wsLock,
		"pnpm-workspace.yaml": "packages:\n  - web\n",
		"package.json":        `{"name":"root"}`,
		"web/package.json":    `{"name":"web"}`,
		"web/src/a.ts":        "export const a = 1\n",
		".npmrc":              "auto-install-peers=true\n",
	}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// install leaves what pnpm install leaves in a two-member workspace: the store
// of packages below the root, and members whose links reach it relatively.
func install(t *testing.T, src string) {
	t.Helper()
	pkg := filepath.Join(src, "node_modules/.pnpm/dep@1/node_modules/dep")
	write(t, src, map[string]string{
		"node_modules/.pnpm/dep@1/node_modules/dep/index.js": "module.exports = 41 + 1\n",
		"node_modules/.bin/dep":                              "#!/bin/sh\n",
		"node_modules/.cache/x":                              "cache",
		"node_modules/.vite/y":                               "cache",
		"web/node_modules/.vite-temp/z":                      "cache",
	})
	for link, target := range map[string]string{
		"node_modules/dep":     ".pnpm/dep@1/node_modules/dep",
		"web/node_modules/dep": "../../node_modules/.pnpm/dep@1/node_modules/dep",
	} {
		if err := os.Symlink(target, filepath.Join(src, link)); err != nil {
			t.Fatal(err)
		}
	}
	_ = pkg
}

func mover() Mover {
	return Mover{Clone: func(string, string) error { return os.ErrInvalid }, RemoveAll: func(p string) { _ = os.RemoveAll(p) }}
}

// captured warms a version dir ver (below master) from a workspace in src and
// returns the version, the record and the plan.
func captured(t *testing.T) (master, ver, src string, rec Record, p Plan) {
	t.Helper()
	master = t.TempDir()
	ver = filepath.Join(master, "v-0")
	src = filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(ver, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, src, optdeskShape())
	install(t, src)
	p, ok := MakePlan(src, "web", nil)
	if !ok {
		t.Fatal("no plan for the workspace")
	}
	u, err := Capture(src, ver, p, mover())
	if err != nil {
		t.Fatal(err)
	}
	rec = Record{"web": u}
	if err := SaveRecord(ver, rec); err != nil {
		t.Fatal(err)
	}
	return master, ver, src, rec, p
}

// checkout is a fresh export of the workspace: the inputs, no node_modules.
func checkout(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "co")
	write(t, d, optdeskShape())
	return d
}

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// test:node-modules-plan-covers-the-workspace (D-180): the unit is the whole
// workspace found from the language root, and every manifest is an input.
func TestNodeModulesPlanCoversTheWorkspace(t *testing.T) {
	t.Parallel()
	src := checkout(t)
	p, ok := MakePlan(src, "web", []string{"web/mise.toml"})
	if !ok || p.Base != "." || !slices.Equal(p.Members, []string{".", "web"}) {
		t.Fatalf("plan = %+v, %v", p, ok)
	}
	for _, f := range []string{"pnpm-lock.yaml", "pnpm-workspace.yaml", "package.json", ".npmrc", "web/package.json", "web/mise.toml"} {
		if !slices.Contains(p.Files, f) {
			t.Errorf("inputs lack %s: %v", f, p.Files)
		}
	}
	for _, edit := range []string{"web/package.json", "package.json", ".npmrc", "pnpm-workspace.yaml", "pnpm-lock.yaml"} {
		other := checkout(t)
		write(t, other, map[string]string{edit: "changed\n"})
		q, ok := MakePlan(other, "web", []string{"web/mise.toml"})
		if edit == "pnpm-lock.yaml" {
			continue // no longer a lockfile: covered below
		}
		if !ok || q.Hash == p.Hash {
			t.Errorf("a change to %s did not change the hash (ok=%v)", edit, ok)
		}
	}
}

// test:node-modules-plan-refuses-nested-and-pattern-members (D-180): a workspace
// that cannot keep its positions is no unit, never an error.
func TestNodeModulesPlanRefusesNestedAndPatternMembers(t *testing.T) {
	t.Parallel()
	for name, importers := range map[string]string{
		"nested member": "  .: {}\n  web: {}\n  web/app: {}\n",
		"glob member":   "  .: {}\n  'packages/*': {}\n",
		"parent member": "  .: {}\n  ../x: {}\n",
		"absolute":      "  .: {}\n  /etc: {}\n",
		"unclean":       "  .: {}\n  web/../web: {}\n",
	} {
		src := checkout(t)
		write(t, src, map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n" + importers})
		if p, ok := MakePlan(src, "web", nil); ok {
			t.Errorf("%s: plan %+v, want none", name, p)
		}
	}
	src := checkout(t)
	if err := os.Remove(filepath.Join(src, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, ok := MakePlan(src, "web", nil); ok {
		t.Error("a workspace without a lockfile has no plan")
	}
	src = checkout(t)
	if err := os.Remove(filepath.Join(src, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(src, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, ok := MakePlan(src, "web", nil); ok {
		t.Error("a linked lockfile has no plan")
	}
}

// test:node-modules-link-every-position-of-a-unit (D-180): the root and the
// member both get top-level links into one stored unit, the relative links
// inside it still resolve, and tool cache directories are not shared.
func TestNodeModulesLinkEveryPositionOfAUnit(t *testing.T) {
	t.Parallel()
	master, ver, src, rec, _ := captured(t)
	if exists(filepath.Join(src, "node_modules")) || exists(filepath.Join(src, "web/node_modules")) {
		t.Fatal("capture left node_modules behind in the warm checkout")
	}
	co := checkout(t)
	linked := Sync(ver, co)
	if !linked["web"] || len(linked) != 1 {
		t.Fatalf("linked = %v, want web", linked)
	}
	for _, p := range []string{"node_modules/dep", "node_modules/.pnpm", "node_modules/.bin", "web/node_modules/dep"} {
		if !isLink(filepath.Join(co, p)) {
			t.Errorf("%s is not a link", p)
		}
	}
	for _, p := range []string{"node_modules/.cache", "node_modules/.vite", "web/node_modules/.vite-temp", "node_modules/.vitest"} {
		if exists(filepath.Join(co, p)) {
			t.Errorf("%s was linked", p)
		}
	}
	for _, p := range []string{"node_modules", "web/node_modules"} {
		if !exists(filepath.Join(co, p, Marker)) {
			t.Errorf("%s has no marker", p)
		}
	}
	for _, p := range []string{"node_modules/dep/index.js", "web/node_modules/dep/index.js"} {
		real, err := filepath.EvalSymlinks(filepath.Join(co, p))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		wantDir, _ := filepath.EvalSymlinks(filepath.Join(master, "v-0", StoreDir, rec["web"].Dir, "node_modules/.pnpm/dep@1/node_modules/dep/index.js"))
		if real != wantDir {
			t.Errorf("%s resolves to %s, want %s", p, real, wantDir)
		}
	}
	if again := Sync(ver, co); !again["web"] {
		t.Errorf("a second sync (a retry in the same checkout) lost the links: %v", again)
	}
}

// test:node-modules-links-dropped-when-inputs-change (D-180): a changed manifest
// or lockfile (also mid-Run) removes our links so the ordinary install runs,
// and the same inputs link again.
func TestNodeModulesLinksDroppedWhenInputsChange(t *testing.T) {
	t.Parallel()
	_, ver, _, _, _ := captured(t)
	co := checkout(t)
	if !Sync(ver, co)["web"] {
		t.Fatal("not linked")
	}
	write(t, co, map[string]string{"web/package.json": `{"name":"web","dependencies":{"x":"1"}}`})
	if linked := Sync(ver, co); len(linked) != 0 {
		t.Fatalf("linked = %v after a manifest change", linked)
	}
	for _, p := range []string{"node_modules", "web/node_modules"} {
		if exists(filepath.Join(co, p)) {
			t.Errorf("%s still there after the drop", p)
		}
	}
	write(t, co, map[string]string{"web/package.json": `{"name":"web"}`})
	if !Sync(ver, co)["web"] {
		t.Error("the original inputs did not link again")
	}
	write(t, co, map[string]string{"pnpm-lock.yaml": wsLock + "# edited\n"})
	if len(Sync(ver, co)) != 0 || exists(filepath.Join(co, "node_modules")) {
		t.Error("a lockfile edit must drop the links")
	}
}

// test:node-modules-never-touches-a-real-directory (D-180): a node_modules the
// Run made itself is not ours, whole or empty or partial, and a unit links whole
// or not at all.
func TestNodeModulesNeverTouchesARealDirectory(t *testing.T) {
	t.Parallel()
	_, ver, _, _, _ := captured(t)
	co := checkout(t)
	write(t, co, map[string]string{"web/node_modules/own/index.js": "mine\n"})
	if linked := Sync(ver, co); len(linked) != 0 {
		t.Fatalf("linked = %v over a real node_modules", linked)
	}
	if b, err := os.ReadFile(filepath.Join(co, "web/node_modules/own/index.js")); err != nil || string(b) != "mine\n" {
		t.Errorf("the real node_modules changed: %q %v", b, err)
	}
	if exists(filepath.Join(co, "node_modules")) {
		t.Error("the root was linked although the member could not be: a unit links whole or not at all")
	}
	// Empty directories are free to take.
	co2 := checkout(t)
	if err := os.MkdirAll(filepath.Join(co2, "web/node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !Sync(ver, co2)["web"] {
		t.Error("an empty node_modules should be linked")
	}
}

// test:node-modules-refuses-planted-links (D-180): the checkout is written by
// sessions and foremand is not sandboxed, so nothing is done through a link.
func TestNodeModulesRefusesPlantedLinks(t *testing.T) {
	t.Parallel()
	_, ver, _, _, _ := captured(t)
	outside := t.TempDir()
	for name, plant := range map[string]func(co string){
		"member dir is a link": func(co string) {
			if err := os.RemoveAll(filepath.Join(co, "web")); err != nil {
				t.Fatal(err)
			}
			write(t, co, map[string]string{"web/x": ""})
			if err := os.RemoveAll(filepath.Join(co, "web")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(co, "web")); err != nil {
				t.Fatal(err)
			}
		},
		"node_modules is a link": func(co string) {
			if err := os.Symlink(outside, filepath.Join(co, "node_modules")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		co := checkout(t)
		plant(co)
		// The unit's inputs changed with the planted link, or are unreadable: either way no link.
		if linked := Sync(ver, co); len(linked) != 0 {
			t.Errorf("%s: linked = %v", name, linked)
		}
		if es, _ := os.ReadDir(outside); len(es) != 0 {
			t.Errorf("%s: wrote through the link: %v", name, es)
		}
	}
}

// test:node-modules-missing-inputs-mean-no-link (D-180): an unreadable record,
// a missing lockfile or an input planted as a link is the ordinary install.
func TestNodeModulesMissingInputsMeanNoLink(t *testing.T) {
	t.Parallel()
	_, ver, _, _, _ := captured(t)
	co := checkout(t)
	if err := os.Remove(filepath.Join(co, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}
	if len(Sync(ver, co)) != 0 {
		t.Error("linked without a lockfile")
	}
	co = checkout(t)
	if err := os.Remove(filepath.Join(co, "web/package.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../package.json", filepath.Join(co, "web/package.json")); err != nil {
		t.Fatal(err)
	}
	if len(Sync(ver, co)) != 0 {
		t.Error("linked with a manifest that is a link")
	}
	if err := os.Remove(filepath.Join(ver, RecordName)); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadRecord(ver); ok {
		t.Error("a missing record is readable")
	}
	if len(Sync(ver, checkout(t))) != 0 {
		t.Error("linked without a record")
	}
	if err := os.WriteFile(filepath.Join(ver, RecordName), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadRecord(ver); ok || len(Sync(ver, checkout(t))) != 0 {
		t.Error("a broken record must mean no link")
	}
}

// A capture needs the root's node_modules; a stored unit is reused, not redone.
func TestNodeModulesCaptureNeedsTheRootAndReusesAStoredUnit(t *testing.T) {
	t.Parallel()
	_, ver, _, rec, p := captured(t)
	bare := filepath.Join(t.TempDir(), "src")
	write(t, bare, optdeskShape())
	if _, err := Capture(bare, ver, Plan{Base: p.Base, Members: p.Members, Files: p.Files, Hash: "ff" + p.Hash[2:]}, mover()); err == nil {
		t.Error("a capture without any node_modules succeeded")
	}
	if es, _ := os.ReadDir(filepath.Join(ver, StoreDir)); len(es) != 1 {
		t.Errorf("a failed capture left %d entries in the store", len(es))
	}
	u, err := Capture(bare, ver, p, mover())
	if err != nil || u.Dir != rec["web"].Dir || !slices.Equal(u.Members, rec["web"].Members) {
		t.Errorf("reused unit = %+v, %v", u, err)
	}
}
