package launch

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

func fillEnv(t *testing.T, tool string) (master, src string, sb *LangSandbox, path string) {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src = filepath.Join(root, "cache"), filepath.Join(root, "src")
	bin := filepath.Join(root, "bin")
	for _, d := range []string{master, src, bin, filepath.Join(root, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "fakepm"), []byte(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	path = bin + ":/usr/bin:/bin"
	sb = &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	return master, src, sb, path
}

// A language warm-up whose commands exit 0 but leave every cache of the root
// empty (the package manager wrote its store somewhere else) is a failed
// warm-up with a reason, recorded in lang-failed; one that filled a cache is not.
func TestLangWarmEmptyCacheCountsAsFailed(t *testing.T) {
	t.Parallel()
	// The store variable is only honoured when the tool is told to use it.
	master, src, sb, path := fillEnv(t, "#!/bin/sh\nif [ \"$1\" = fill ]; then echo x > \"$FAKE_STORE/pkg\"; fi\n")
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"FAKE_STORE": "fake-store", "FAKE_CACHE": "fake-cache"}, Commands: [][]string{{"fakepm", "elsewhere"}}},
		{Lang: "python", Dir: ".", Caches: map[string]string{"FAKE_STORE": "fake-store"}, Commands: [][]string{{"fakepm", "fill"}}},
	}})
	if err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if len(res.LangFailed) != 1 || !strings.HasPrefix(res.LangFailed[0], "typescript .: warm commands succeeded but filled no cache") ||
		!strings.Contains(res.LangFailed[0], "fake-cache, fake-store empty") {
		t.Fatalf("failed languages %q", res.LangFailed)
	}
	if notes := WarmNotes(master); !strings.Contains(notes["typescript"], "filled no cache") || notes["python"] != "" {
		t.Errorf("recorded failures %q", notes)
	}
}

// A warm cache built by an older warm-up format is rebuilt for the same commit
// (it may lack what the newer code puts in it); a current one is left alone.
func TestWarmRebuildsCacheOfOlderFormat(t *testing.T) {
	t.Parallel()
	master, src, sb, path := fillEnv(t, "#!/bin/sh\necho x > \"$FAKE_STORE/pkg\"\n")
	w := Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"FAKE_STORE": "fake-store"}, Commands: [][]string{{"fakepm"}}}}}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed {
		t.Fatalf("first warm = %+v, %v", res, err)
	}
	if !WarmCurrent(master, "c1") || WarmCurrent(master, "c2") || WarmCurrent(master, "") {
		t.Fatal("WarmCurrent must hold for the warmed commit only")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || res.Warmed {
		t.Fatalf("second warm = %+v, %v (current cache must be kept)", res, err)
	}
	if err := os.WriteFile(filepath.Join(master, "warm", "format"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if WarmCurrent(master, "c1") {
		t.Fatal("a cache of another format must not be current")
	}
	if res, err := WarmCache(context.Background(), w); err != nil || !res.Warmed || !WarmCurrent(master, "c1") {
		t.Fatalf("rewarm = %+v, %v", res, err)
	}
	if err := os.Remove(filepath.Join(master, "warm", "format")); err != nil {
		t.Fatal(err)
	}
	if WarmCurrent(master, "c1") {
		t.Fatal("a cache without a format marker (built before it existed) must not be current")
	}
}

// TestWarmSecondRunWithSameInputsCreatesNoEntries: D-178 ⑧, a warm-up extends
// the live version in place. With unchanged inputs it creates nothing (counted
// on disk, same version directory); after a small source change it adds only
// that change's few build entries and no module file.
func TestWarmSecondRunWithSameInputsCreatesNoEntries(t *testing.T) {
	t.Parallel()
	e := newSeededCacheEnv(t)
	if _, err := e.warm(t, e.repo, "c1", nil); err != nil {
		t.Fatal(err)
	}
	live, _ := LiveVersion(e.master)
	dir := filepath.Join(e.master, live)
	before := files(t, dir)
	if res, err := e.warm(t, e.repo, "c2", nil); err != nil || !res.Warmed {
		t.Fatalf("second warm = %+v, %v", res, err)
	}
	if again, _ := LiveVersion(e.master); again != live {
		t.Errorf("live version %s -> %s: the warm-up built a new version", live, again)
	}
	after := files(t, dir)
	// The Go command may record a link or vet result of its own (a pair of
	// build entries); never a module file, never more than a few entries.
	created := 0
	for f := range after {
		if !before[f] {
			created++
			if !strings.HasPrefix(f, goCacheName+"/") {
				t.Errorf("same inputs created %s", f)
			}
		}
	}
	if created > 4 {
		t.Errorf("same inputs created %d files, want ~0", created)
	}
	writeFiles(t, e.repo, map[string]string{"sum.go": fxSum + "\nfunc Twice(a int) int { return 2 * a }\n"})
	if _, err := e.warm(t, e.repo, "c3", nil); err != nil {
		t.Fatal(err)
	}
	added := 0
	for f := range files(t, dir) {
		if !before[f] {
			added++
			if strings.HasPrefix(f, goModCacheName+"/") {
				t.Errorf("a source-only change added module file %s", f)
			}
		}
	}
	if added == 0 || added > 40 {
		t.Errorf("a one-function change added %d files, want a few build entries", added)
	}
	if WarmedCommit(e.master) != "c3" {
		t.Errorf("commit = %q", WarmedCommit(e.master))
	}
}

// D-359: npm writes its debug log (_logs) into the cache directory even when it
// fetched nothing (an install that found node_modules already complete, or
// failed to store the tarballs), so a cache holding only _logs is empty: the
// warm-up must be reported as failed, not recorded as warmed (OB-12 said
// "typescript warmed" while the npm cache had no tarball).
func TestLangWarmCacheWithOnlyNpmLogsCountsAsFailed(t *testing.T) {
	t.Parallel()
	master, src, sb, path := fillEnv(t, "#!/bin/sh\nmkdir -p \"$FAKE_CACHE/_logs\" && echo log > \"$FAKE_CACHE/_logs/run.log\"\n")
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: ".", Caches: map[string]string{"FAKE_CACHE": "npm"}, Commands: [][]string{{"fakepm"}}}}})
	if err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if len(res.LangFailed) != 1 || !strings.Contains(res.LangFailed[0], "filled no cache (npm empty)") {
		t.Fatalf("failed languages %q", res.LangFailed)
	}
}

// TestWarmSuppressesGoTrimInSharedCache: the warm-up stamps trim.txt so the Go
// command does not delete entries a Run's helper may be returning.
func TestWarmSuppressesGoTrimInSharedCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	suppressGoTrim(dir)
	b, err := os.ReadFile(filepath.Join(dir, "trim.txt"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 1_700_000_000 {
		t.Errorf("trim.txt = %q, want the current unix time", b)
	}
}
