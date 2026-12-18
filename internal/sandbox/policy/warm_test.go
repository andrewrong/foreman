package policy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

func warmPolicy(t *testing.T, w Warm) (Policy, string) {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmw") // short: socket path limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	run := filepath.Join(root, "run")
	master := filepath.Join(root, "master")
	repo := filepath.Join(root, "repo")
	for _, d := range []string{run, master, repo, filepath.Join(master, "v-1", "gomodcache")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := New(Inputs{SessionRepo: repo, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master}, Path: "/usr/bin",
		SessionGit: SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	w.Dir = filepath.Join(master, "v-1")
	return p.WithWarm(w), root
}

func TestWarmPolicySharesCachesReadOnlyAndWiresHelper(t *testing.T) {
	t.Parallel()
	exe := filepath.Join(t.TempDir(), "foreman")
	p, _ := warmPolicy(t, Warm{Shared: []string{"gomodcache"}, ProgExe: exe})
	if got := p.GoModCache(); got != filepath.Join(p.WarmDir(), "gomodcache") {
		t.Errorf("GOMODCACHE = %s, want the shared warm directory", got)
	}
	if !slices.Contains(p.AllowReadPaths(), p.WarmDir()) || !slices.Contains(p.AllowReadPaths(), exe) {
		t.Errorf("allowRead %v lacks the warm version or the helper", p.AllowReadPaths())
	}
	env := strings.Join(p.Env(), "\n")
	for _, want := range []string{"GOPROXY=file://" + filepath.Join(p.WarmDir(), "gomodcache", "cache", "download") + ",https://proxy.golang.org,direct", "GOCACHEPROG=" + exe + " " + FlagGoCacheProg, EnvGoCacheBase + "=" + filepath.Join(p.WarmDir(), "gocache")} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q", want)
		}
	}
	if !slices.Contains(p.DenyWritePaths(), p.ProjectCacheDir()) {
		t.Errorf("denyWrite %v lacks the project cache, which holds the warm version", p.DenyWritePaths())
	}
}

func TestWarmPolicyWithoutHelperLeavesGoCachePrivate(t *testing.T) {
	t.Parallel()
	p, _ := warmPolicy(t, Warm{})
	if strings.Contains(strings.Join(p.Env(), "\n"), "GOCACHEPROG") {
		t.Error("GOCACHEPROG set without a helper")
	}
	if p.GoModCache() != p.LangCache("gomodcache") || strings.HasPrefix(p.GoModCache(), p.WarmDir()) {
		t.Errorf("GOMODCACHE = %s, want the run's private one", p.GoModCache())
	}
}
