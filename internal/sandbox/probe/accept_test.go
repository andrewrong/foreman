package probe

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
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
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	master := envOrSkip(t, "FOREMAN_TEST_ACCEPT_MASTER")
	mirror := envOrSkip(t, "FOREMAN_TEST_ACCEPT_MIRROR")
	tools := strings.Split(envOrSkip(t, "FOREMAN_TEST_ACCEPT_PATH"), ":")
	lau, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	d, err := os.MkdirTemp("/tmp", "fmx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	root, _ := filepath.EvalSymlinks(d)
	path := strings.Join(append(append([]string{}, tools...), "/opt/homebrew/bin", "/usr/bin", "/bin"), ":")
	owner, _ := os.UserHomeDir()

	type run struct{ checkout, tmp string }
	newRun := func(name string) run {
		r := run{checkout: filepath.Join(root, name, "repo"), tmp: filepath.Join(root, name, "run")}
		mustMkdir(t, r.tmp, filepath.Dir(r.checkout))
		hostGit(t, root, "clone", "-q", "--shared", "--", mirror, r.checkout)
		return r
	}
	exec := func(r run, dir string, argv ...string) (int, string) {
		in := policy.Inputs{
			SessionRepo: r.checkout, RunTmp: r.tmp, MirrorRepo: mirror, OwnerHome: owner,
			ReadPaths: []string{os.Getenv("FOREMAN_TEST_ACCEPT_READ"), "/opt/homebrew"},
			DenyWrite: []string{master, mirror}, ProjectCacheDir: master, Path: path,
			GoFlags: policy.DefaultGoFlags, Families: policy.AllFamilies(),
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"},
			LangCaches: map[string]string{"npm_config_cache": "npm", "npm_config_store_dir": "pnpm-store", "UV_CACHE_DIR": "uv"},
		}
		pol, err := policy.New(in)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		var out bytes.Buffer
		ex, err := lau.Run(ctx, pol, argv, launch.IO{Stdout: &out, Stderr: &out, Dir: dir, ExtraEnv: extraEnv()})
		if err != nil {
			t.Fatalf("launch %v: %v", argv, err)
		}
		s := out.String()
		if len(s) > 1500 {
			s = s[len(s)-1500:]
		}
		return ex.Code, s
	}
	before := countFiles(master)
	report := func(name string, r run, code int, out string) {
		t.Logf("%s: exit %d, run dir %d files, checkout (no .git) %d files", name, code, countFiles(r.tmp), countFiles(r.checkout)-countFiles(filepath.Join(r.checkout, ".git")))
		if code != 0 {
			t.Errorf("%s failed:\n%s", name, out)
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
		// The installed .venv links into the shared warm cache: a write through it
		// must fail, not reach the shared file.
		{"uv sync pyside, write through venv", "pyside", []string{"sh", "-c", `uv sync --offline --frozen || exit 1
f=$(find .venv/lib -name METADATA -path '*dist-info*' | head -1)
[ -n "$f" ] || exit 2
if (echo x >> "$f") 2>/dev/null; then exit 3; fi`}},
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
