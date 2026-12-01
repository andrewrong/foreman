package launch

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// sessionVenvEnv is a session checkout (outside the run dirs) with a uv
// project in it and a published warm version holding a uv cache.
type sessionVenvEnv struct {
	*cacheEnv
	n int
}

func newSessionVenvEnv(t *testing.T) *sessionVenvEnv {
	t.Helper()
	e := newCacheEnv(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	publish(t, e.master, "1")
	v, _ := LiveVersion(e.master)
	mkUv(t, filepath.Join(e.master, v, "uv"))
	plant(t, e.repo, map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n", "uv.lock": "version = 1\n"})
	git(t, e.repo, "init", "-q")
	git(t, e.repo, "add", "pyproject.toml", "uv.lock")
	return &sessionVenvEnv{cacheEnv: e}
}

// plant writes files (paths relative to dir) with their parent directories.
func plant(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=n", "-c", "user.email=n@users.noreply.example"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// run starts a Run in a fresh run dir (or the previous one with reuse) through
// the launcher and returns the policy and the UV_LINK_MODE the command saw.
func (s *sessionVenvEnv) run(t *testing.T, reuse bool) (policy.Policy, string) {
	t.Helper()
	if !reuse {
		s.n++
	}
	runTmp := filepath.Join(s.root, "run"+string(rune('a'+s.n)))
	if err := os.MkdirAll(runTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{SessionRepo: s.repo, RunTmp: runTmp, ProjectCacheDir: s.master, DenyWrite: []string{s.master}, Path: s.path,
		LangCaches: map[string]string{"UV_CACHE_DIR": "uv"}, SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ex, err := Launcher{PassThrough: true}.Run(context.Background(), pol, []string{"sh", "-c", `printf %s "$UV_LINK_MODE"`}, IO{Stdout: &out, Stderr: &out})
	if err != nil || ex.Code != 0 {
		t.Fatalf("run: %+v, %v", ex, err)
	}
	return pol, out.String()
}

// venv plants a uv-built .venv at dir whose package files link to target.
func venv(t *testing.T, dir, target string) {
	t.Helper()
	sp := filepath.Join(dir, ".venv", "lib", "python3.12", "site-packages", "pkg")
	if err := os.MkdirAll(sp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".venv", "pyvenv.cfg"), []byte("home = /x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(sp, "mod.py")); err != nil {
		t.Fatal(err)
	}
}

// TestSessionRunLinksUvCacheAndDropsDanglingVenv: through the launcher, the
// uv cache of a Run whose checkout outlives the run dir is a linked farm with
// UV_LINK_MODE=symlink (D-184), and the .venv that a deleted earlier Run left
// behind, whose links dangle, is removed so that uv sync rebuilds it.
func TestSessionRunLinksUvCacheAndDropsDanglingVenv(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	pol, mode := s.run(t, false)
	if mode != "symlink" {
		t.Errorf("UV_LINK_MODE %q, want symlink", mode)
	}
	if fi, err := os.Lstat(filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("archive entry %v, %v: want a link into the warm version", fi, err)
	}
	sub := filepath.Join(s.repo, "pyside")
	plant(t, sub, map[string]string{"pyproject.toml": "x", "uv.lock": "x"})
	venv(t, s.repo, filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py")) // run a farm, gone below
	venv(t, sub, filepath.Join(s.root, "run-gone", "uv", "archive-v0", "h", "pkg", "mod.py"))
	removeAllWritable(pol.RunTmp()) // the first Run's dir is deleted
	_, mode = s.run(t, false)
	if mode != "symlink" {
		t.Errorf("second Run: UV_LINK_MODE %q, want symlink", mode)
	}
	if exists(filepath.Join(sub, ".venv")) {
		t.Error("the .venv whose links dangle must be removed")
	}
	if !exists(filepath.Join(s.repo, "pyproject.toml")) || !exists(filepath.Join(sub, "uv.lock")) {
		t.Error("tracked or project files must stay")
	}
	if exists(filepath.Join(s.repo, ".venv")) {
		t.Error("the root .venv linked into the deleted run a farm: it dangles too")
	}
}

// TestSessionVenvKeptWhenNotProvablyStale: a venv of real files (the clone
// mode of before D-184), links that resolve, a reused run dir's own farm, a
// tracked .venv, one without pyvenv.cfg, a planted .venv link and a project
// directory that is a link are all left alone, and the Run still links.
func TestSessionVenvKeptWhenNotProvablyStale(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	outside := filepath.Join(s.root, "outside")
	plant(t, outside, map[string]string{"pyproject.toml": "x", ".venv/pyvenv.cfg": "x", "keep": "k"})
	dangling := filepath.Join(s.root, "gone", "f")
	live := filepath.Join(s.root, "live")
	plant(t, s.root, map[string]string{"live": "x"})
	mk := func(name string, files map[string]string) string {
		d := filepath.Join(s.repo, name)
		plant(t, d, map[string]string{"uv.lock": "x"})
		plant(t, d, files)
		return d
	}
	real := mk("real", map[string]string{".venv/pyvenv.cfg": "x", ".venv/lib/python3.12/site-packages/p/m.py": "real"})
	resolved := mk("resolved", nil)
	venv(t, resolved, live)
	tracked := mk("tracked", nil)
	venv(t, tracked, dangling)
	git(t, s.repo, "add", "-f", "tracked/.venv/pyvenv.cfg", "tracked/uv.lock")
	nocfg := mk("nocfg", nil)
	venv(t, nocfg, dangling)
	if err := os.Remove(filepath.Join(nocfg, ".venv", "pyvenv.cfg")); err != nil {
		t.Fatal(err)
	}
	noproj := filepath.Join(s.repo, "noproj")
	venv(t, noproj, dangling)
	planted := mk("planted", nil)
	if err := os.Symlink(filepath.Join(outside, ".venv"), filepath.Join(planted, ".venv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.repo, "linkdir")); err != nil {
		t.Fatal(err)
	}
	pol, mode := s.run(t, false)
	// the tracked dangling venv cannot be judged: that Run clones, the others
	// are all covered by the same Run
	if mode != "" {
		t.Errorf("a tracked stale .venv must send the Run back to the clone, got UV_LINK_MODE %q", mode)
	}
	for _, p := range []string{real, resolved, tracked, nocfg, noproj, planted} {
		if !exists(filepath.Join(p, ".venv")) {
			t.Errorf("%s/.venv was removed", filepath.Base(p))
		}
	}
	if !exists(filepath.Join(outside, "keep")) || !exists(filepath.Join(outside, ".venv", "pyvenv.cfg")) {
		t.Error("something behind a link was removed")
	}
	if exists(filepath.Join(pol.LangCache("uv"), uvLinkedMarker)) {
		t.Error("the clone fallback must not carry the farm marker")
	}
	git(t, s.repo, "rm", "-q", "--cached", "-f", "tracked/.venv/pyvenv.cfg")
	_, mode = s.run(t, false)
	if mode != "symlink" {
		t.Errorf("once nothing stale is tracked the Run links: UV_LINK_MODE %q", mode)
	}
	if exists(filepath.Join(tracked, ".venv")) {
		t.Error("the untracked stale .venv should now be gone")
	}
	for _, p := range []string{real, resolved, nocfg, noproj, planted} {
		if !exists(filepath.Join(p, ".venv")) {
			t.Errorf("%s/.venv was removed", filepath.Base(p))
		}
	}
}

// TestSessionVenvRemovalFailureFallsBackToClone: a stale .venv that cannot be
// removed does not fail the Run; it clones archive-v0 and sets no variable.
func TestSessionVenvRemovalFailureFallsBackToClone(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	venv(t, s.repo, filepath.Join(s.root, "gone", "f"))
	lib := filepath.Join(s.repo, ".venv", "lib")
	if err := os.Chmod(lib, 0o500); err != nil { // its entries cannot be unlinked
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lib, 0o700) })
	pol, mode := s.run(t, false)
	if mode != "" || exists(filepath.Join(pol.LangCache("uv"), uvLinkedMarker)) {
		t.Errorf("fallback: UV_LINK_MODE %q, marker %v", mode, exists(filepath.Join(pol.LangCache("uv"), uvLinkedMarker)))
	}
	if fi, err := os.Lstat(filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("archive-v0 must be cloned: %v, %v", fi, err)
	}
}

// TestSessionVenvOfReusedRunDirIsKept: a Run that starts again in the same run
// dir (resume, a detached session still running) keeps the cache it has and the
// .venv linking into it.
func TestSessionVenvOfReusedRunDirIsKept(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	pol, _ := s.run(t, false)
	venv(t, s.repo, filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py"))
	pol2, mode := s.run(t, true)
	if pol2.LangCache("uv") != pol.LangCache("uv") || mode != "symlink" {
		t.Fatalf("not the same run dir or farm lost: %q %q", pol2.LangCache("uv"), mode)
	}
	if !exists(filepath.Join(s.repo, ".venv", "pyvenv.cfg")) {
		t.Error("the .venv in use was removed")
	}
}
