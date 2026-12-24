package launch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeUv stands in for uv: it fills the cache it is given, `venv` makes a
// venv whose python is a link into the python install dir, and `sync` appends
// to the calls file of the venv in UV_PROJECT_ENVIRONMENT.
const fakeUv = `#!/bin/sh
mkdir -p "$UV_CACHE_DIR/archive-v0"; echo x > "$UV_CACHE_DIR/archive-v0/f"
case "$1" in
venv)
  dst="$3"; mkdir -p "$dst/bin"
  ln -s "$UV_PYTHON_INSTALL_DIR/py" "$dst/bin/python"
  echo "home = $UV_PYTHON_INSTALL_DIR" > "$dst/pyvenv.cfg"
  echo "venv $*" > "$dst/calls";;
sync)
  if [ -n "$UV_PROJECT_ENVIRONMENT" ]; then
    echo "sync $* in $(basename "$PWD") offline=${UV_NO_SYNC:-no}" >> "$UV_PROJECT_ENVIRONMENT/calls"
  fi;;
esac
`

type uvFix struct {
	root, master, src, run, path string
	sb                           *LangSandbox
}

func newUvFix(t *testing.T) uvFix {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "uvv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	f := uvFix{root: root, master: filepath.Join(root, "cache"), src: filepath.Join(root, "sessions", "task-1"), run: filepath.Join(root, "run")}
	bin := filepath.Join(root, "bin")
	for _, d := range []string{f.master, filepath.Join(f.src, "src"), f.run, bin, filepath.Join(root, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "uv"), []byte(fakeUv), 0o700); err != nil {
		t.Fatal(err)
	}
	f.path = bin + ":/usr/bin:/bin"
	f.lock(t, "v1")
	f.sb = &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: f.path, DenyWrite: []string{filepath.Join(root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	return f
}

func (f uvFix) lock(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.src, "uv.lock"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f uvFix) warm(t *testing.T, commit string) WarmResult {
	t.Helper()
	res, err := WarmCache(context.Background(), Warm{Master: f.master, Src: f.src, Commit: commit, Path: f.path, Sandbox: f.sb, Langs: []LangWarm{
		{Lang: "python", Dir: ".", Caches: map[string]string{"UV_CACHE_DIR": "uv", "UV_PYTHON_INSTALL_DIR": "uv-python"}, Commands: [][]string{{"uv", "sync", "--frozen"}}},
	}})
	if err != nil {
		t.Fatalf("warm: %v", err)
	}
	return res
}

func (f uvFix) policy(t *testing.T, runTmp string) policy.Policy {
	t.Helper()
	if err := os.MkdirAll(runTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{SessionRepo: f.src, RunTmp: runTmp, ProjectCacheDir: f.master, DenyWrite: []string{f.master}, Path: f.path,
		LangCaches: map[string]string{"UV_CACHE_DIR": "uv", "UV_PYTHON_INSTALL_DIR": "uv-python"},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	return pol
}

// runEnv runs a shell in the session and returns what it saw of the uv variables.
func (f uvFix) runEnv(t *testing.T, runTmp string) map[string]string {
	t.Helper()
	var out bytes.Buffer
	ex, err := Launcher{PassThrough: true}.Run(context.Background(), f.policy(t, runTmp), []string{"sh", "-c",
		`echo "env=$UV_PROJECT_ENVIRONMENT"; echo "nosync=$UV_NO_SYNC"; echo "pp=$PYTHONPATH"; echo "cache=$UV_CACHE_DIR"`}, IO{Stdout: &out, Stderr: &out})
	if err != nil || ex.Code != 0 {
		t.Errorf("run = %+v, %v\n%s", ex, err, out.String())
		return map[string]string{}
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		k, v, _ := strings.Cut(l, "=")
		got[k] = v
	}
	return got
}

func (f uvFix) version(t *testing.T) string {
	t.Helper()
	ver, err := filepath.EvalSymlinks(filepath.Join(f.master, "warm"))
	if err != nil {
		t.Fatal(err)
	}
	return ver
}

func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustNotExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err == nil {
		t.Errorf("%s exists", p)
	}
}

// D-592: warming a uv root also builds a read-only template venv in the warm
// version, keyed by the sha256 of uv.lock, relocatable and third-party only.
func TestWarmBuildsReadOnlyUvTemplateKeyedByLock(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	ver := f.version(t)
	tpl := filepath.Join(ver, "uv-venv", "_root", sumOf("v1"))
	calls := readFile(t, filepath.Join(tpl, "calls"))
	if !strings.Contains(calls, "venv --relocatable ") {
		t.Errorf("template not made with uv venv --relocatable: %q", calls)
	}
	if !strings.Contains(calls, "sync --frozen --no-install-project --compile-bytecode in task-1") {
		t.Errorf("template not synced with the lock, third-party only: %q", calls)
	}
	// The python link and pyvenv.cfg must point into the final version dir, not the staging dir.
	link, err := os.Readlink(filepath.Join(tpl, "bin", "python"))
	if err != nil || !strings.HasPrefix(link, filepath.Join(ver, "uv-python")) {
		t.Errorf("python link %q, %v: want it under the final version %s", link, err, ver)
	}
	if cfg := readFile(t, filepath.Join(tpl, "pyvenv.cfg")); strings.Contains(cfg, ".staging-") || !strings.Contains(cfg, filepath.Join(ver, "uv-python")) {
		t.Errorf("pyvenv.cfg %q still points into the staging dir", cfg)
	}
	for _, p := range []string{tpl, filepath.Join(tpl, "calls"), filepath.Join(tpl, "bin")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s must be read-only: %v %v", p, fi, err)
		}
	}
}

// A version warmed before D-592 has no uv-venv record: the next warm of the
// same commit extends it in place with the template.
func TestWarmAddsUvTemplateToVersionWithoutRecord(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	ver := f.version(t)
	removeAllWritable(filepath.Join(ver, "uv-venv"))
	if WarmCurrent(f.master, "c1") {
		t.Fatal("a version without the uv-venv record must not count as current")
	}
	if res := f.warm(t, "c1"); !res.Warmed {
		t.Fatal("expected the in-place warm to run")
	}
	if _, err := os.Stat(filepath.Join(ver, "uv-venv", "_root", sumOf("v1"), "calls")); err != nil {
		t.Errorf("template not rebuilt in place: %v", err)
	}
}

// Lock unchanged: no venv, no farm; the Run points uv at the template, turns
// sync off and puts the project source on PYTHONPATH.
func TestRunWithUnchangedLockUsesTemplateWithoutVenvOrFarm(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	got := f.runEnv(t, f.run)
	if want := filepath.Join(f.version(t), "uv-venv", "_root", sumOf("v1")); got["env"] != want {
		t.Errorf("UV_PROJECT_ENVIRONMENT = %q, want the template %q", got["env"], want)
	}
	if got["nosync"] != "1" {
		t.Errorf("UV_NO_SYNC = %q", got["nosync"])
	}
	if want := filepath.Join(f.src, "src"); !strings.HasPrefix(got["pp"], want) {
		t.Errorf("PYTHONPATH = %q, want it to start with %q", got["pp"], want)
	}
	// Zero new files per Run: the uv cache is a private empty directory, no farm, no .venv, no req venv.
	if es, err := os.ReadDir(got["cache"]); err != nil || len(es) != 0 {
		t.Errorf("UV_CACHE_DIR %q holds %v, %v: want an empty private dir", got["cache"], es, err)
	}
	mustNotExist(t, filepath.Join(f.src, ".venv"))
	mustNotExist(t, filepath.Join(f.master, "uv-req"))
}

// Lock changed: one clone of the template per requirement, outside the session
// repo, synced once and reused by later Runs while the lock stays.
func TestRunWithChangedLockClonesTemplateOnceAndReuses(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	f.lock(t, "v2")
	got := f.runEnv(t, f.run)
	venv := got["env"]
	if !strings.HasPrefix(venv, filepath.Join(f.master, "uv-req", "task-1")+string(filepath.Separator)) {
		t.Fatalf("UV_PROJECT_ENVIRONMENT = %q, want a per-requirement venv under the cache master", venv)
	}
	if got["nosync"] != "1" {
		t.Errorf("UV_NO_SYNC = %q", got["nosync"])
	}
	calls := readFile(t, filepath.Join(venv, "calls"))
	if n := strings.Count(calls, " in task-1"); n != 2 || !strings.Contains(calls, "sync --frozen --no-install-project in task-1 offline=no") {
		t.Errorf("template content plus exactly one session sync expected, got %q", calls)
	}
	if fi, err := os.Stat(venv); err != nil || fi.Mode().Perm()&0o200 == 0 {
		t.Errorf("per-requirement venv must be writable: %v %v", fi, err)
	}
	if again := f.runEnv(t, f.run); again["env"] != venv || strings.Count(readFile(t, filepath.Join(venv, "calls")), " in task-1") != 2 {
		t.Errorf("second Run did not reuse the venv: %q", again["env"])
	}
	// The lock moves on: a new venv, the old one dropped.
	f.lock(t, "v3")
	third := f.runEnv(t, f.run)["env"]
	if third == venv {
		t.Error("a new lock needs a new venv")
	}
	mustNotExist(t, venv)
	mustNotExist(t, filepath.Join(f.src, ".venv"))
}

// Runs of one requirement starting together create the venv once.
func TestRunsCreatingTheRequirementVenvTogetherCreateItOnce(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	f.lock(t, "v2")
	var wg sync.WaitGroup
	envs := make([]string, 4)
	for i := range envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			envs[i] = f.runEnv(t, filepath.Join(f.run, string(rune('a'+i))))["env"]
		}()
	}
	wg.Wait()
	for _, e := range envs {
		if e == "" || e != envs[0] {
			t.Fatalf("Runs disagree on the venv: %q", envs)
		}
	}
	if n := strings.Count(readFile(t, filepath.Join(envs[0], "calls")), " in task-1"); n != 2 {
		t.Errorf("venv synced %d times in total, want the template's plus one", n)
	}
}

// Once the warm cache holds a template for the new lock, Runs use it directly
// and the per-requirement venv is no longer needed.
func TestRunUsesTemplateOfNewLockAfterRewarm(t *testing.T) {
	t.Parallel()
	f := newUvFix(t)
	f.warm(t, "c1")
	f.lock(t, "v2")
	first := f.runEnv(t, f.run)["env"]
	f.warm(t, "c2")
	got := f.runEnv(t, f.run)["env"]
	if want := filepath.Join(f.version(t), "uv-venv", "_root", sumOf("v2")); got != want || got == first {
		t.Errorf("env %q, want the new template %q (was %q)", got, want, first)
	}
}
