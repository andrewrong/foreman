package probe

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// extraEnv reads K=V pairs from FOREMAN_TEST_ACCEPT_ENV (space separated).
func extraEnv() map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Fields(os.Getenv("FOREMAN_TEST_ACCEPT_ENV")) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// countFiles counts the non-directory entries below dir (links included).
func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// TestAcceptRealWarmCache runs real work through the real Launcher in srt on a
// private copy of a live project cache (FOREMAN_TEST_ACCEPT_MASTER, a cp -c copy
// that the caller removes) with a session checkout cloned from a project mirror
// (FOREMAN_TEST_ACCEPT_MIRROR, read only). It reports, per case, the files the
// Run directory holds. Gated: it needs srt, toolchains and an acceptance copy.
func TestAcceptRealWarmCache(t *testing.T) {
	h := newAcceptHarness(t)
	master, newRun, exec := h.master, h.newRun, h.exec
	type run = acceptRun
	before := countFiles(master)
	// Caches a case must read in place (the record is written by the harness).
	want := map[string][]string{
		"go test": {"gomodcache"}, "golangci-lint": {"gomodcache"}, "parallel go test": {"gomodcache"},
		"pnpm install": {"pnpm-store"},
	}
	report := func(name string, r run, code int, out string) {
		t.Logf("%s: exit %d, run dir %d files, checkout (no .git) %d files", name, code, countFiles(r.tmp), countFiles(r.checkout)-countFiles(filepath.Join(r.checkout, ".git")))
		if code != 0 {
			t.Errorf("%s failed:\n%s", name, out)
		}
		for _, n := range want[name] {
			if r.private(n) {
				t.Errorf("%s: the Run dir holds a private %s, it was meant to read the shared one", name, n)
			}
		}
	}
	cases := []struct {
		name, dir string
		argv      []string
	}{
		{"go test", ".", []string{"go", "test", "-count=1", "./internal/clock/...", "./internal/symbol/..."}},
		{"golangci-lint", ".", []string{"golangci-lint", "run", "./internal/clock/..."}},
		{"pnpm install", "web", []string{"pnpm", "install", "--offline", "--frozen-lockfile", "--ignore-scripts"}},
		{"uv sync pyside", "pyside", []string{"uv", "sync", "--offline", "--frozen"}},
		{"uv sync valuation", "tools/compute-golden/valuation", []string{"uv", "sync", "--offline", "--frozen"}},
	}
	only := os.Getenv("FOREMAN_TEST_ACCEPT_ONLY")
	for _, c := range cases {
		if only != "" && only != c.name {
			continue
		}
		r := newRun(strings.ReplaceAll(c.name, " ", "-"))
		code, out := exec(r, c.dir, c.argv...)
		report(c.name, r, code, out)
		if n := countFiles(master); n-before > 12 || before-n > 0 {
			t.Errorf("%s changed the project cache: %d -> %d files", c.name, before, n)
		}
	}
	if only != "" {
		return
	}
	// Two Runs at once, each running the Go case.
	var wg sync.WaitGroup
	rs := []run{newRun("par1"), newRun("par2")}
	codes := make([]int, 2)
	outs := make([]string, 2)
	for i := range rs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], outs[i] = exec(rs[i], ".", "go", "test", "-count=1", "./internal/clock/...")
		}()
	}
	wg.Wait()
	for i := range rs {
		report("parallel go test", rs[i], codes[i], outs[i])
	}
	after := countFiles(master)
	t.Logf("project cache files: %d -> %d (lock and marker files only)", before, after)
	if after-before > 12 || before-after > 0 {
		t.Errorf("project cache changed during the runs: %d -> %d files", before, after)
	}
}
