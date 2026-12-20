package launch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// depsEnv warms a checkout with a Go module and a pnpm lock (the language
// warm-up is a fake package manager filling pnpm-store) and returns the policy
// of a Run whose checkout is e.repo.
func depsEnv(t *testing.T) (*cacheEnv, Launcher) {
	t.Helper()
	e := newSeededCacheEnv(t)
	bin := filepath.Join(e.root, "bin")
	if err := os.MkdirAll(filepath.Join(e.root, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "fakepm"), []byte("#!/bin/sh\necho x > \"$PNPM_STORE/pkg\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.path = bin + ":" + e.path
	writeFiles(t, e.repo, map[string]string{"go.sum": "", "pnpm-lock.yaml": "lock-1\n"})
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{filepath.Join(e.root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	w := Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: e.path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}, Commands: [][]string{{"fakepm"}}}}}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	return e, Launcher{GoCacheProg: os.Args[0]}
}

func (e *cacheEnv) depsPolicy(t *testing.T) policy.Policy {
	t.Helper()
	p, err := policy.New(policy.Inputs{
		SessionRepo: e.repo, RunTmp: e.run, ProjectCacheDir: e.master, DenyWrite: []string{e.master}, Path: e.path,
		GoFlags: policy.DefaultGoFlags, LangCaches: map[string]string{"PNPM_STORE": "pnpm-store"},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestDependencyChangeGivesPrivateCache: D-178 ④, a cache is read in place only
// while the checkout has the inputs it was built from; a changed go.sum makes
// the module cache private (writable) and leaves the pnpm store shared, a
// changed lock the reverse, and a Run dir keeps what it already cloned.
func TestDependencyChangeGivesPrivateCache(t *testing.T) {
	t.Parallel()
	e, l := depsEnv(t)
	shared := func(pol policy.Policy) (mod, store bool) {
		_, p := l.leaseWarm(pol, false)
		return p.IsShared(goModCacheName), p.IsShared("pnpm-store")
	}
	if mod, store := shared(e.depsPolicy(t)); !mod || !store {
		t.Fatalf("same inputs: gomodcache shared=%v pnpm-store shared=%v, want both", mod, store)
	}
	writeFiles(t, e.repo, map[string]string{"go.sum": "example.invalid/x v1.0.0 h1:abc=\n"})
	if mod, store := shared(e.depsPolicy(t)); mod || !store {
		t.Fatalf("changed go.sum: gomodcache shared=%v pnpm-store shared=%v, want private module cache only", mod, store)
	}
	writeFiles(t, e.repo, map[string]string{"go.sum": "", "pnpm-lock.yaml": "lock-2\n"})
	if mod, store := shared(e.depsPolicy(t)); !mod || store {
		t.Fatalf("changed lock: gomodcache shared=%v pnpm-store shared=%v, want private pnpm store only", mod, store)
	}
	// A planted link or an oversize input is unreadable: private.
	if err := os.Remove(filepath.Join(e.repo, "go.sum")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("go.mod", filepath.Join(e.repo, "go.sum")); err != nil {
		t.Fatal(err)
	}
	if mod, _ := shared(e.depsPolicy(t)); mod {
		t.Error("a linked go.sum must give a private module cache")
	}
}

// The transition in one Run dir: the first command ran shared, the checkout then
// changed its dependencies, the next command finds a private clone of that cache
// (made from the same version) and keeps using it afterwards.
func TestDependencyChangeInSameRunDirTurnsPrivate(t *testing.T) {
	t.Parallel()
	e, l := depsEnv(t)
	lease, p := l.leaseWarm(e.depsPolicy(t), false)
	if !p.IsShared(goModCacheName) {
		t.Fatal("first command must share")
	}
	lease.Close()
	writeFiles(t, e.repo, map[string]string{"go.sum": "example.invalid/x v1.0.0 h1:abc=\n"})
	lease, p = l.leaseWarm(e.depsPolicy(t), false)
	if p.IsShared(goModCacheName) {
		t.Fatal("next command after a go.sum change must be private")
	}
	prepareCaches(p, lease, false)
	mod := p.LangCache(goModCacheName)
	if !isDir(mod) {
		t.Fatalf("no private module cache at %s", mod)
	}
	lease.Close()
	// Back to the old go.sum: the Run dir keeps its private copy.
	writeFiles(t, e.repo, map[string]string{"go.sum": ""})
	lease, p = l.leaseWarm(e.depsPolicy(t), false)
	defer lease.Close()
	if p.IsShared(goModCacheName) {
		t.Error("a Run dir that cloned a cache keeps it")
	}
}

// langHash covers what decides a root's caches besides its own inputs.
func TestLangHashCoversCommandsCachesAndRootFiles(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	writeFiles(t, src, map[string]string{"pnpm-lock.yaml": "a\n"})
	base := LangWarm{Lang: "typescript", Dir: ".", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}, Commands: [][]string{{"pnpm", "fetch"}}}
	h := langHash(src, base)
	if h == "" || h != langHash(src, base) {
		t.Fatalf("hash %q not stable", h)
	}
	cmd := base
	cmd.Commands = [][]string{{"pnpm", "install"}}
	caches := base
	caches.Caches = map[string]string{"PNPM_STORE": "other"}
	if langHash(src, cmd) == h || langHash(src, caches) == h {
		t.Error("a changed command or cache mapping must change the hash")
	}
	writeFiles(t, src, map[string]string{"mise.toml": "[tools]\nnode = \"22\"\n"})
	if langHash(src, base) == h {
		t.Error("a changed repo-root toolchain file must change the hash")
	}
}

// TestLangWarmCanWriteOnlyItsLanguageCaches: D-178 ⑧, the sandbox of a language
// warm-up runs dependency code; of the live version it may write the root's
// language caches only, never the Go caches or the version's record files.
func TestLangWarmCanWriteOnlyItsLanguageCaches(t *testing.T) {
	t.Parallel()
	master, src, sb, path := fillEnv(t, "#!/bin/sh\n")
	stage := filepath.Join(master, "v-live")
	for _, n := range []string{"gocache", "gomodcache", "pnpm-store", "uv"} {
		if err := os.MkdirAll(filepath.Join(stage, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w := Warm{Master: master, Src: src, Path: path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}}}}
	pol, cleanup, err := langPolicy(w, stage)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	b, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Filesystem struct{ AllowWrite []string }
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	stageReal, _ := filepath.EvalSymlinks(stage)
	got := map[string]bool{}
	for _, p := range s.Filesystem.AllowWrite {
		got[p] = true
		if p == stageReal || strings.HasPrefix(p, stageReal+"/") && p != filepath.Join(stageReal, "pnpm-store") {
			t.Errorf("language warm-up may write %s", p)
		}
	}
	if !got[filepath.Join(stageReal, "pnpm-store")] {
		t.Errorf("language warm-up cannot write its own store: %v", s.Filesystem.AllowWrite)
	}
	if pol.GoCache() == filepath.Join(stage, "gocache") || pol.GoModCache() == filepath.Join(stage, "gomodcache") {
		t.Error("the Go caches of the language warm-up are in the warm version")
	}
}

// TestFailedLanguageWarmLeavesItsCacheOutOfTheRecord: D-178 ④, a cache a failed
// root maps to may be incomplete, so no Run reads it in place: the record of it is
// left out, and an older record of it does not survive an in-place warm-up that
// failed, while the other caches stay shared.
func TestFailedLanguageWarmLeavesItsCacheOutOfTheRecord(t *testing.T) {
	t.Parallel()
	e, l := depsEnv(t)
	shared := func(pol policy.Policy) (mod, store bool) {
		_, p := l.leaseWarm(pol, false)
		return p.IsShared(goModCacheName), p.IsShared("pnpm-store")
	}
	if mod, store := shared(e.depsPolicy(t)); !mod || !store {
		t.Fatalf("after the first warm-up: gomodcache shared=%v pnpm-store shared=%v, want both", mod, store)
	}
	// The lock changes and the package manager now fails after writing part of the store.
	if err := os.WriteFile(filepath.Join(e.root, "bin", "fakepm"), []byte("#!/bin/sh\necho x > \"$PNPM_STORE/partial\"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, e.repo, map[string]string{"pnpm-lock.yaml": "lock-2\n"})
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{filepath.Join(e.root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	w := Warm{Master: e.master, Src: e.repo, Commit: "c2", Path: e.path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}, Commands: [][]string{{"fakepm"}}}}}
	res, err := WarmCache(context.Background(), w)
	if err != nil || !res.Warmed || len(res.LangFailed) != 1 {
		t.Fatalf("warm = %+v, %v, want a warm-up with one failed language", res, err)
	}
	if mod, store := shared(e.depsPolicy(t)); !mod || store {
		t.Fatalf("after a failed language warm-up: gomodcache shared=%v pnpm-store shared=%v, want the store private only", mod, store)
	}
	// The same lock as the old record: the old record must be gone, not matched.
	writeFiles(t, e.repo, map[string]string{"pnpm-lock.yaml": "lock-1\n"})
	if _, store := shared(e.depsPolicy(t)); store {
		t.Fatal("an older record of the failed cache survived")
	}
}

// TestAdoptedWarmCacheWithoutRecordIsExtendedInPlace: D-178, a warm cache that
// was adopted as v-0 (same commit, current format) but has no dep-inputs record
// is not current: the next warm-up extends that version in place, writes the
// record, leaves the entries already there alone, and the pass after it is a
// no-op, so every Run reads gomodcache and pnpm-store in place.
func TestAdoptedWarmCacheWithoutRecordIsExtendedInPlace(t *testing.T) {
	t.Parallel()
	e, l := depsEnv(t)
	live, err := LiveVersion(e.master)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.master, live)
	if err := os.Remove(filepath.Join(dir, depInputsName)); err != nil { // the cache as an older foreman left it
		t.Fatal(err)
	}
	if WarmCurrent(e.master, "c1") {
		t.Fatal("a cache without a dep-inputs record must not be current")
	}
	if _, p := l.leaseWarm(e.depsPolicy(t), false); p.IsShared(goModCacheName) || p.IsShared("pnpm-store") {
		t.Fatal("without a record a Run must clone the caches")
	}
	before := files(t, dir)
	old, err := os.ReadFile(filepath.Join(dir, "pnpm-store", "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{filepath.Join(e.root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	w := Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: e.path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"PNPM_STORE": "pnpm-store"}, Commands: [][]string{{"fakepm"}}}}}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v, want the record to be written", res, err)
	}
	if again, _ := LiveVersion(e.master); again != live {
		t.Errorf("live version %s -> %s: the pass must extend it in place", live, again)
	}
	for f := range before {
		if _, err := os.Lstat(filepath.Join(dir, f)); err != nil {
			t.Errorf("entry %s is gone: %v", f, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "pnpm-store", "pkg")); string(got) != string(old) {
		t.Errorf("entry rewritten: %q -> %q", old, got)
	}
	if !WarmCurrent(e.master, "c1") {
		t.Fatal("the record is written, the cache must be current")
	}
	if _, p := l.leaseWarm(e.depsPolicy(t), false); !p.IsShared(goModCacheName) || !p.IsShared("pnpm-store") {
		t.Fatal("after the pass both caches must be read in place")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || res.Warmed {
		t.Fatalf("second pass = %+v, %v, want a no-op", res, err)
	}
}

// A project with no shared caches still gets a record (an empty one), so its
// warm cache is current once warmed and no pass repeats.
func TestWarmWritesAnEmptyRecordForAProjectWithoutDependencies(t *testing.T) {
	t.Parallel()
	master, src, sb, path := fillEnv(t, "#!/bin/sh\n")
	w := Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if !WarmCurrent(master, "c1") {
		t.Fatal("a project without shared caches must be current after one warm-up")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || res.Warmed {
		t.Fatalf("second warm = %+v, %v, want a no-op", res, err)
	}
}
