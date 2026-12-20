package nodemods

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// twoDocLock is the lockfile pnpm 12 writes (testdata, from a real run of
// 12.30.1): the first YAML document is the pnpm self-install with only
// importer ".", the workspace importers are in the second.
func twoDocLock(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "pnpm12-two-documents.pnpm-lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:lock-members-read-every-document (D-557): the members of a workspace are
// the importers of all YAML documents of its lockfile, not of the first only.
func TestLockMembersReadEveryDocument(t *testing.T) {
	t.Parallel()
	src := checkout(t)
	write(t, src, map[string]string{"pnpm-lock.yaml": twoDocLock(t)})
	p, ok := MakePlan(src, "web", nil)
	if !ok || !slices.Equal(p.Members, []string{".", "web"}) {
		t.Fatalf("plan = %+v, %v, want members . and web", p, ok)
	}
	// A single-document lockfile of an older pnpm behaves as before.
	write(t, src, map[string]string{"pnpm-lock.yaml": wsLock})
	if p, ok := MakePlan(src, "web", nil); !ok || !slices.Equal(p.Members, []string{".", "web"}) {
		t.Fatalf("single document plan = %+v, %v", p, ok)
	}
	// A bad member in a later document still refuses the plan.
	write(t, src, map[string]string{"pnpm-lock.yaml": "---\nimporters:\n  .: {}\n---\nimporters:\n  '../x': {}\n"})
	if p, ok := MakePlan(src, "web", nil); ok {
		t.Errorf("plan %+v for a parent member in the second document, want none", p)
	}
}

// test:old-format-units-are-not-reused (D-557): a unit stored by the code that
// read one lock document (no format mark, no web/node_modules) is never taken
// for the unit of the same inputs: it is not Captured, a Run is not linked into
// it, and a new capture lands in its own directory with every member, leaving
// the old directory where it is for the sessions linked into it.
func TestOldFormatUnitsAreNotReused(t *testing.T) {
	t.Parallel()
	_, ver, src, rec, p := captured(t)
	if !rec.Captured(ver, "web", p) {
		t.Fatal("a fresh unit must be captured")
	}
	// Turn the stored unit into what the old code left: the hash-named
	// directory, no format mark, and no member below the root.
	u := rec["web"]
	oldDir := p.Hash[:16]
	store := filepath.Join(ver, StoreDir)
	if err := os.Rename(filepath.Join(store, u.Dir), filepath.Join(store, oldDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(store, oldDir, "web")); err != nil {
		t.Fatal(err)
	}
	rec = Record{"web": {Base: u.Base, Members: []string{"."}, Files: u.Files, Hash: u.Hash, Dir: oldDir}}
	if err := SaveRecord(ver, rec); err != nil {
		t.Fatal(err)
	}
	if rec.Captured(ver, "web", p) {
		t.Error("a unit of the old format is Captured")
	}
	co := checkout(t)
	if linked := Sync(ver, co); len(linked) != 0 || exists(filepath.Join(co, "node_modules")) {
		t.Errorf("a Run was linked into an old-format unit: %v", linked)
	}
	// The re-capture: a fresh install in the warm checkout.
	install(t, src)
	nu, err := Capture(src, ver, p, mover())
	if err != nil {
		t.Fatal(err)
	}
	if nu.Dir == oldDir || !slices.Equal(nu.Members, []string{".", "web"}) {
		t.Fatalf("new unit = %+v, want its own directory and both members", nu)
	}
	if !isRealDir(filepath.Join(store, oldDir, "node_modules")) {
		t.Error("the old unit directory was removed from under its sessions")
	}
	rec = Record{"web": nu}
	if err := SaveRecord(ver, rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Captured(ver, "web", p) {
		t.Error("the new unit is not Captured")
	}
	if linked := Sync(ver, co); !linked["web"] || !isLink(filepath.Join(co, "web/node_modules/dep")) {
		t.Errorf("the new unit does not link every member: %v", linked)
	}
}
