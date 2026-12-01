package probe

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAcceptUvLayouts drives the two uv cache layouts of D-178 ⑥ through the real
// Launcher in srt. Gated like TestAcceptRealWarmCache; FOREMAN_TEST_ACCEPT_UV is
// "<layout>:<scenario>":
//
//	layout  session  the checkout outlives the run dir: archive-v0 cloned, no marker
//	        l0       the checkout lies in the run dir: archive-v0 linked, UV_LINK_MODE=symlink
//	scenario survive  (session) Run 1 syncs, its run dir is deleted, Run 2 imports
//	                  the native packages from the same .venv; also scans the .venv
//	                  for links into the cache or the warm version
//	         work     sync, ruff, mypy --strict, pytest (failing test names go to
//	                  FOREMAN_TEST_ACCEPT_NAMES when set), valuation imports duckdb
//	         write    (l0) a write through the .venv fails and the shared file's
//	                  checksum is unchanged
func TestAcceptUvLayouts(t *testing.T) {
	spec := os.Getenv("FOREMAN_TEST_ACCEPT_UV")
	layout, scenario, _ := strings.Cut(spec, ":")
	if spec == "" {
		t.Skip("FOREMAN_TEST_ACCEPT_UV not set")
	}
	h := newAcceptHarness(t)
	u := &uvAcc{t: t, h: h, newRun: h.newRun, val: "tools/compute-golden/valuation"}
	if layout == "l0" {
		u.newRun = h.newRunIn
	}
	switch scenario {
	case "survive":
		u.survive()
	case "work":
		u.work()
	case "write":
		u.write()
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
}

type uvAcc struct {
	t      *testing.T
	h      *acceptHarness
	newRun func(name string) acceptRun
	val    string
}

func uvSync() []string { return []string{"uv", "sync", "--offline", "--frozen"} }
func uvImports() []string {
	return []string{"python", "-c", "import numpy, pandas, grpc, lxml.etree; print(numpy.zeros(2).sum(), pandas.Series([1]).sum())"}
}
func uvDuck() []string { return []string{"python", "-c", "import duckdb; print(duckdb.__version__)"} }

func uvrun(argv ...string) []string {
	return append([]string{"uv", "run", "--offline", "--frozen"}, argv...)
}

func (u *uvAcc) step(r acceptRun, dir, name string, argv ...string) int {
	code, out := u.h.exec(r, dir, argv...)
	u.t.Logf("%s: exit %d, run dir %d files\n%s", name, code, countFiles(r.tmp), out)
	return code
}

func (u *uvAcc) survive() {
	t := u.t
	r := u.newRun("survive")
	u.step(r, "pyside", "run1 pyside sync", uvSync()...)
	u.step(r, "pyside", "run1 pyside imports", uvrun(uvImports()...)...)
	u.step(r, u.val, "run1 valuation sync", uvSync()...)
	t.Logf("links out of the .venvs: %v", venvLinks(r.checkout))
	if err := os.RemoveAll(r.tmp); err != nil {
		t.Fatal(err)
	}
	r.tmp += "2"
	mustMkdir(t, r.tmp)
	if u.step(r, "pyside", "run2 pyside imports (uv run only)", uvrun(uvImports()...)...) != 0 {
		t.Error("pyside .venv did not survive the run dir")
	}
	if u.step(r, u.val, "run2 valuation duckdb (uv run only)", uvrun(uvDuck()...)...) != 0 {
		t.Error("valuation .venv did not survive the run dir")
	}
	if u.step(r, "pyside", "run2 pyside sync", uvSync()...) != 0 || u.step(r, "pyside", "run2 pyside imports after sync", uvrun(uvImports()...)...) != 0 {
		t.Error("sync and import in run 2 failed")
	}
}

func (u *uvAcc) work() {
	t := u.t
	r := u.newRun("work")
	u.step(r, "pyside", "sync", uvSync()...)
	if u.step(r, "pyside", "ruff", uvrun("ruff", "check", ".")...) != 0 {
		t.Error("ruff failed")
	}
	if u.step(r, "pyside", "mypy", uvrun("mypy", "--strict", "src", "tests")...) != 0 {
		t.Error("mypy failed")
	}
	pytest := `uv run --offline --frozen pytest -n auto -q -rf > pytest.out 2>&1; tail -3 pytest.out; grep -E '^(FAILED|ERROR)' pytest.out | sed 's/ - .*//' | sort > failed.txt; exit 0`
	u.step(r, "pyside", "pytest", "sh", "-c", pytest)
	if b, err := os.ReadFile(filepath.Join(r.checkout, "pyside", "failed.txt")); err == nil {
		t.Logf("failing tests: %d", strings.Count(string(b), "\n"))
		if p := os.Getenv("FOREMAN_TEST_ACCEPT_NAMES"); p != "" {
			_ = os.WriteFile(p, b, 0o600)
		}
	}
	u.step(r, u.val, "valuation sync", uvSync()...)
	if u.step(r, u.val, "valuation duckdb", uvrun(uvDuck()...)...) != 0 {
		t.Error("duckdb import failed")
	}
}

// write: a write through the .venv fails and the shared file is unchanged.
func (u *uvAcc) write() {
	t := u.t
	r := u.newRun("write")
	u.step(r, "pyside", "sync", uvSync()...)
	var shared string
	_ = filepath.WalkDir(filepath.Join(r.checkout, "pyside", ".venv", "lib"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && shared == "" && d.Name() == "METADATA" && strings.Contains(p, ".dist-info") {
			shared, _ = filepath.EvalSymlinks(p)
		}
		return nil
	})
	if !strings.HasPrefix(shared, u.h.master) {
		t.Fatalf("METADATA does not resolve into the shared version: %q", shared)
	}
	sum := func() [32]byte { b, _ := os.ReadFile(shared); return sha256.Sum256(b) }
	before := sum()
	code := u.step(r, "pyside", "write through the .venv", "sh", "-c", `f=$(find .venv/lib -name METADATA -path '*dist-info*' | head -1)
[ -n "$f" ] || exit 2
if (echo x >> "$f") 2>/dev/null; then exit 3; fi
exit 0`)
	if code != 0 {
		t.Errorf("a write through the .venv did not fail (exit %d)", code)
	}
	if sum() != before {
		t.Error("the shared file changed")
	}
}

// venvLinks lists the symbolic links under the .venv directories of the checkout
// whose target is not inside the .venv itself (a link into a uv cache or into
// the warm version dies with the run dir or the version).
func venvLinks(checkout string) []string {
	var out []string
	_ = filepath.WalkDir(checkout, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 && strings.Contains(p, ".venv") {
			tgt, _ := os.Readlink(p)
			if filepath.IsAbs(tgt) && !strings.Contains(tgt, ".venv") && !strings.Contains(tgt, "/mise/") {
				out = append(out, p+" -> "+tgt)
			}
		}
		return nil
	})
	if len(out) > 20 {
		out = append(out[:20], "...")
	}
	return out
}
