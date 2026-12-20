package launch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// D-553: a warm version without a tool-sig record (warmed before D-549) is not
// current; the next warm-up extends it in place, writes the record, and the
// pass after it is a no-op. Only then does a requirement that upgrades the
// tools get its download.
func TestWarmWithoutToolRecordIsRewarmedOnce(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	live, _ := LiveVersion(f.master)
	dir := filepath.Join(f.master, live)
	if err := os.Remove(filepath.Join(dir, toolSigName)); err != nil {
		t.Fatal(err)
	}
	if WarmCurrent(f.master, "c1") {
		t.Fatal("a warm version without a tool-sig record must not be current")
	}
	f.upgradeTool(t) // the requirement upgrades the tools; the default branch (c1) does not
	if res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil || res.Fetched {
		t.Fatalf("before the record exists nothing may download: %+v, %v", res, err)
	}
	// The re-warm runs at the default branch's tools, as the daemon does.
	writeFiles(t, f.src, map[string]string{"mise.toml": "[tools]\nnode = \"24\"\n"})
	if res, err := WarmCache(context.Background(), f.warm("warm")); err != nil || !res.Warmed {
		t.Fatalf("re-warm = %+v, %v", res, err)
	}
	if again, _ := LiveVersion(f.master); again != live {
		t.Errorf("live version %s -> %s: the pass must extend it in place", live, again)
	}
	if sigs := loadToolSigs(dir); sigs["typescript ."] == "" {
		t.Fatalf("no tool signature recorded by the re-warm: %v", sigs)
	}
	if !WarmCurrent(f.master, "c1") {
		t.Fatal("the record is written, the cache must be current")
	}
	if res, err := WarmCache(context.Background(), f.warm("warm")); err != nil || res.Warmed {
		t.Fatalf("second pass = %+v, %v, want a no-op", res, err)
	}
	f.upgradeTool(t)
	res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || !res.Fetched || res.Dir == "" || f.nFetch(t) != 1 {
		t.Fatalf("after the record exists the upgrade must download: %+v, %v, calls %v", res, err, f.lines(t))
	}
}

// D-553: a re-warm whose language warm-up fails still writes the record file,
// so the cache is current and nothing retries on every start; the entries the
// version already holds stay.
func TestRewarmWithFailedLanguageStaysCurrentAndKeepsCaches(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	live, _ := LiveVersion(f.master)
	dir := filepath.Join(f.master, live)
	if err := os.Remove(filepath.Join(dir, toolSigName)); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock-new\n"}) // the language inputs changed too
	w := f.warm("warm")
	w.Langs[0].Commands = [][]string{{"fakepm", "bad"}}
	res, err := WarmCache(context.Background(), w)
	if err != nil || !res.Warmed || len(res.LangFailed) != 1 {
		t.Fatalf("re-warm = %+v, %v, want a warm with one failed language", res, err)
	}
	if !WarmCurrent(f.master, "c1") {
		t.Fatal("a failed language must not leave the cache stale (it would retry on every start)")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "fake-store", "pkg")); err != nil || len(b) == 0 {
		t.Errorf("the existing cache entry is gone: %q, %v", b, err)
	}
}
