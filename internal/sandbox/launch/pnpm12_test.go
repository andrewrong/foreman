package launch

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

func twoDocLock(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "pnpm12-two-documents.pnpm-lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:pnpm12-two-document-lock-links-every-member (D-557): from the warm-up to
// a Run with the lockfile pnpm 12 writes (two YAML documents, the workspace
// importers in the second), the unit holds web/node_modules and the Run's
// checkout gets links at the root and at the member.
func TestPnpm12TwoDocumentLockLinksEveryMember(t *testing.T) {
	t.Parallel()
	e, w := nodeEnv(t)
	writeFiles(t, e.repo, map[string]string{"pnpm-lock.yaml": twoDocLock(t)})
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	prepareRun(t, e)
	if pathExists(filepath.Join(e.repo, "web/prepared")) {
		t.Fatal("prepare ran although the install was linked")
	}
	for _, p := range []string{"node_modules/dep", "web/node_modules/dep"} {
		if !isSymlink(filepath.Join(e.repo, p)) {
			t.Errorf("%s is not a link", p)
		}
	}
	rec, _ := nodemods.LoadRecord(filepath.Join(e.master, mustLive(t, e.master)))
	if u := rec["web"]; len(u.Members) != 2 {
		t.Errorf("unit members = %v, want . and web", u.Members)
	}
}

func mustLive(t *testing.T, master string) string {
	t.Helper()
	live, err := LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	return live
}

// test:old-format-cache-is-rewarmed-in-place (D-557): a live warm version whose
// unit was captured from the first lock document only (no web/node_modules) is
// not current although its commit and inputs are; the next warm-up extends the
// same version, records a unit with every member in a new directory, keeps the
// old directory for sessions linked into it, and the pass after is a no-op.
func TestOldFormatCacheIsRewarmedInPlace(t *testing.T) {
	t.Parallel()
	e, w := nodeEnv(t)
	writeFiles(t, e.repo, map[string]string{"pnpm-lock.yaml": twoDocLock(t)})
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	live := mustLive(t, e.master)
	dir := filepath.Join(e.master, live)
	rec, _ := nodemods.LoadRecord(dir)
	u := rec["web"]
	store := filepath.Join(dir, nodemods.StoreDir)
	oldDir := u.Hash[:16]
	if err := os.Rename(filepath.Join(store, u.Dir), filepath.Join(store, oldDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(store, oldDir, "web")); err != nil {
		t.Fatal(err)
	}
	rec["web"] = nodemods.Unit{Base: u.Base, Members: []string{"."}, Files: u.Files, Hash: u.Hash, Dir: oldDir}
	if err := nodemods.SaveRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	if WarmCurrent(e.master, "c1") {
		t.Fatal("a cache holding a unit of the old format must not be current")
	}
	prepareRun(t, e)
	if pathExists(filepath.Join(e.repo, "web/node_modules/dep")) {
		t.Fatal("a Run was linked into the old unit")
	}
	if err := os.Remove(filepath.Join(e.repo, "web/prepared")); err != nil {
		t.Fatal(err)
	}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("re-warm = %+v, %v", res, err)
	}
	if again := mustLive(t, e.master); again != live {
		t.Errorf("live version %s -> %s: the pass must extend it in place", live, again)
	}
	if !pathExists(filepath.Join(store, oldDir, "node_modules")) {
		t.Error("the old unit directory was removed from under its sessions")
	}
	if !WarmCurrent(e.master, "c1") {
		t.Fatal("the unit is rebuilt, the cache must be current")
	}
	prepareRun(t, e)
	if pathExists(filepath.Join(e.repo, "web/prepared")) || !isSymlink(filepath.Join(e.repo, "web/node_modules/dep")) {
		t.Error("after the re-warm a Run must be linked at the member and skip prepare")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || res.Warmed {
		t.Fatalf("second pass = %+v, %v, want a no-op", res, err)
	}
}
