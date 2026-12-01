package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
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
	publish(t, e.master, "1")
	v, _ := LiveVersion(e.master)
	mkUv(t, filepath.Join(e.master, v, "uv"))
	plant(t, e.repo, map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n", "uv.lock": "version = 1\n"})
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

// farmLink is where a link into the farm of the run dir runDir points.
func farmLink(runDir string) string {
	return filepath.Join(runDir, "uv", "archive-v0", "h", "pkg", "mod.py")
}

// venv plants a uv-built .venv at dir whose package files link to targets.
func venv(t *testing.T, dir string, targets ...string) {
	t.Helper()
	sp := filepath.Join(dir, ".venv", "lib", "python3.12", "site-packages", "pkg")
	if err := os.MkdirAll(sp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".venv", "pyvenv.cfg"), []byte("home = /x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, target := range targets {
		if err := os.Symlink(target, filepath.Join(sp, fmt.Sprintf("mod%04d.py", i))); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *sessionVenvEnv) project(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(s.repo, name)
	plant(t, d, map[string]string{"uv.lock": "x"})
	return d
}

func mustLinked(t *testing.T, mode string, pol policy.Policy, want bool) {
	t.Helper()
	marker := exists(filepath.Join(pol.LangCache("uv"), uvLinkedMarker))
	if want && (mode != "symlink" || !marker) || !want && (mode != "" || marker) {
		t.Errorf("UV_LINK_MODE %q, farm marker %v; want linked=%v", mode, marker, want)
	}
}

// TestSessionRunLinksUvCacheAndDropsForeignFarmVenv: through the launcher, the
// uv cache of a Run whose checkout outlives the run dir is a linked farm with
// UV_LINK_MODE=symlink (D-184), and the .venv that an earlier Run left behind,
// whose links point into that Run's farm, is removed so that uv sync rebuilds it.
func TestSessionRunLinksUvCacheAndDropsForeignFarmVenv(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, true)
	if fi, err := os.Lstat(filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("archive entry %v, %v: want a link into the warm version", fi, err)
	}
	sub := s.project(t, "pyside")
	venv(t, s.repo, farmLink(pol.RunTmp()))
	venv(t, sub, farmLink(filepath.Join(s.root, "run-gone")))
	removeAllWritable(pol.RunTmp()) // the first Run's dir is deleted
	pol2, mode := s.run(t, false)
	mustLinked(t, mode, pol2, true)
	if exists(filepath.Join(sub, ".venv")) || exists(filepath.Join(s.repo, ".venv")) {
		t.Error("the .venv linking into the farm of another Run must be removed")
	}
	if !exists(filepath.Join(s.repo, "pyproject.toml")) || !exists(filepath.Join(sub, "uv.lock")) {
		t.Error("project files must stay")
	}
}

// TestSessionVenvMixedFarmIsDropped: one link into another Run's farm among
// many that point elsewhere is enough, wherever it sorts; and the link need not
// dangle (the failed Run's directory is kept and the link resolves).
func TestSessionVenvMixedFarmIsDropped(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	kept := filepath.Join(s.root, "run-kept")
	plant(t, kept, map[string]string{"uv/archive-v0/h/pkg/mod.py": "real"}) // resolves
	elsewhere := filepath.Join(s.root, "elsewhere")
	plant(t, s.root, map[string]string{"elsewhere": "x"})
	targets := make([]string, 0, 301)
	for range 300 {
		targets = append(targets, elsewhere)
	}
	targets = append(targets, farmLink(kept))
	mixed := s.project(t, "mixed")
	venv(t, mixed, targets...)
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, true)
	if exists(filepath.Join(mixed, ".venv")) {
		t.Error("a .venv with a link into another Run's farm, which still resolves, must be removed")
	}
	if !exists(filepath.Join(kept, "uv", "archive-v0", "h", "pkg", "mod.py")) {
		t.Error("the other Run's directory must not be touched")
	}
}

// TestSessionVenvKeptWhenNoForeignFarmLink: a venv of real files (the clone
// mode of before D-184), links that do not name an archive-v0 farm (also
// dangling ones), one without pyvenv.cfg, a planted .venv link and a project
// directory that is a link are all left alone, and the Run still links.
func TestSessionVenvKeptWhenNoForeignFarmLink(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	outside := filepath.Join(s.root, "outside")
	plant(t, outside, map[string]string{"pyproject.toml": "x", ".venv/pyvenv.cfg": "x", "keep": "k"})
	dangling := filepath.Join(s.root, "gone", "f")
	real := s.project(t, "real")
	plant(t, real, map[string]string{".venv/pyvenv.cfg": "x", ".venv/lib/python3.12/site-packages/p/m.py": "real"})
	other := s.project(t, "other")
	venv(t, other, dangling) // dangling, but not a farm of a Run
	nocfg := s.project(t, "nocfg")
	venv(t, nocfg, farmLink(filepath.Join(s.root, "run-gone")))
	if err := os.Remove(filepath.Join(nocfg, ".venv", "pyvenv.cfg")); err != nil {
		t.Fatal(err)
	}
	noproj := filepath.Join(s.repo, "noproj")
	venv(t, noproj, farmLink(filepath.Join(s.root, "run-gone")))
	planted := s.project(t, "planted")
	if err := os.Symlink(filepath.Join(outside, ".venv"), filepath.Join(planted, ".venv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.repo, "linkdir")); err != nil {
		t.Fatal(err)
	}
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, true)
	for _, p := range []string{real, other, nocfg, noproj, planted} {
		if !exists(filepath.Join(p, ".venv")) {
			t.Errorf("%s/.venv was removed", filepath.Base(p))
		}
	}
	if !exists(filepath.Join(outside, "keep")) || !exists(filepath.Join(outside, ".venv", "pyvenv.cfg")) {
		t.Error("something behind a link was removed")
	}
}

// TestSessionVenvScanBoundFallsBackToClone: when the checkout has more
// directories, or a .venv more entries, than the scan reads, nothing can be
// judged: the Run clones archive-v0 and no .venv is removed.
func TestSessionVenvScanBoundFallsBackToClone(t *testing.T) {
	t.Parallel()
	t.Run("directories", func(t *testing.T) {
		t.Parallel()
		s := newSessionVenvEnv(t)
		for i := range venvScanDirs + 1 {
			if err := os.MkdirAll(filepath.Join(s.repo, "d", fmt.Sprint(i)), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		stale := s.project(t, "stale")
		venv(t, stale, farmLink(filepath.Join(s.root, "run-gone")))
		pol, mode := s.run(t, false)
		mustLinked(t, mode, pol, false)
	})
	t.Run("entries", func(t *testing.T) {
		t.Parallel()
		s := newSessionVenvEnv(t)
		d := s.project(t, "big")
		venv(t, d, farmLink(filepath.Join(s.root, "run-gone")))
		sp := filepath.Join(d, ".venv", "lib", "python3.12", "site-packages", "many")
		if err := os.MkdirAll(sp, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range venvScanEntries {
			if err := os.WriteFile(filepath.Join(sp, fmt.Sprint(i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pol, mode := s.run(t, false)
		mustLinked(t, mode, pol, false)
		if !exists(filepath.Join(d, ".venv")) {
			t.Error("a .venv that could not be judged was removed")
		}
	})
}

// TestSessionVenvOfLiveRunIsKeptAndRunClones: a .venv linking into the farm of
// a run dir whose detached session is alive (or whose pid.json cannot be read)
// is not removed; this Run clones archive-v0. Once that session is gone the
// .venv is removed and the Run links.
func TestSessionVenvOfLiveRunIsKeptAndRunClones(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	start, _, ok := ProcInfo(os.Getpid())
	if !ok {
		t.Skip("ps cannot read own process")
	}
	live := filepath.Join(s.root, "run-live")
	raw, _ := json.Marshal(PidFile{Pid: os.Getpid(), StartTime: start})
	plant(t, live, map[string]string{PidFileName: string(raw)})
	d := s.project(t, "busy")
	venv(t, d, farmLink(live))
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Fatal("the .venv of a live Run was removed")
	}
	plant(t, live, map[string]string{PidFileName: "not json"}) // cannot be told
	pol, mode = s.run(t, false)
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Fatal("the .venv of a Run that cannot be told was removed")
	}
	raw, _ = json.Marshal(PidFile{Pid: os.Getpid(), StartTime: "Thu Jan  1 00:00:00 1970"}) // pid recycled
	plant(t, live, map[string]string{PidFileName: string(raw)})
	pol, mode = s.run(t, false)
	mustLinked(t, mode, pol, true)
	if exists(filepath.Join(d, ".venv")) {
		t.Error("the .venv of a finished Run must be removed")
	}
}

// TestSessionVenvRemovalFailureFallsBackToClone: a stale .venv that cannot be
// removed does not fail the Run; it clones archive-v0 and sets no variable.
func TestSessionVenvRemovalFailureFallsBackToClone(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	venv(t, s.repo, farmLink(filepath.Join(s.root, "run-gone")))
	lib := filepath.Join(s.repo, ".venv", "lib")
	if err := os.Chmod(lib, 0o500); err != nil { // its entries cannot be unlinked
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lib, 0o700) })
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, false)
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
	venv(t, s.repo, farmLink(pol.RunTmp()))
	pol2, mode := s.run(t, true)
	if pol2.LangCache("uv") != pol.LangCache("uv") || mode != "symlink" {
		t.Fatalf("not the same run dir or farm lost: %q %q", pol2.LangCache("uv"), mode)
	}
	if !exists(filepath.Join(s.repo, ".venv", "pyvenv.cfg")) {
		t.Error("the .venv in use was removed")
	}
}
