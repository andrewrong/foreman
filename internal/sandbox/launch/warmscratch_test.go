package launch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/testkit"
)

// goWarmKit is a real small Go module plus a `go` shim on the warm PATH. The
// shim forwards to the real go tool and records, from the process the warm-up
// really started, the TMPDIR and HOME it got.
type goWarmKit struct {
	master, src, path, log string
}

func newGoWarmKit(t *testing.T) goWarmKit {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on PATH")
	}
	root := testkit.TinyDir(t)
	k := goWarmKit{master: filepath.Join(root, "cache"), src: filepath.Join(root, "src"), log: filepath.Join(root, "env.log")}
	bin := filepath.Join(root, "bin")
	for _, d := range []string{k.master, bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, s := range map[string]string{
		"go.mod":          "module example.com/m\n\ngo 1.21\n",
		"b/b.go":          "package b\n\nfunc B() int { return 1 }\n",
		"a/a.go":          "package a\n\nimport \"example.com/m/b\"\n\nfunc A() int { return b.B() }\n",
		"a/a_test.go":     "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
		"a/x_test.go":     "package a_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/a\"\n)\n\nfunc TestX(t *testing.T) { _ = a.A() }\n",
		"d/d.go":          "package d\n\nfunc D() int { return 2 }\n",
		"d/d_test.go":     "package d\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {\n\tif D() != 2 {\n\t\tt.Fatal()\n\t}\n}\n",
		"bad/bad.go":      "package bad\n\nfunc Bad() int { return undefined }\n",
		"bad/bad_test.go": "package bad\n\nimport \"testing\"\n\nfunc TestBad(t *testing.T) { Bad() }\n",
	} {
		write(filepath.Join(k.src, p), s)
	}
	write(filepath.Join(bin, "go"), "#!/bin/sh\necho \"TMPDIR=$TMPDIR HOME=$HOME\" >> '"+k.log+"'\n"+
		"exec '"+realGo+"' \"$@\"\n")
	k.path = bin + ":" + filepath.Dir(realGo) + ":/usr/bin:/bin"
	return k
}

func (k goWarmKit) warm(t *testing.T) {
	t.Helper()
	res, err := WarmCache(context.Background(), Warm{Master: k.master, Src: k.src, Commit: "c1", Path: k.path})
	if err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
}

func (k goWarmKit) lines(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// test:warm-scratch-in-tmp-root (D-543): with a tmp root configured, the warm-up's
// HOME and TMPDIR (where go writes its throwaway files) are under it, not in
// the project cache dir, and are gone when the warm-up ends. Without one the
// scratch stays in the cache dir as before.
func TestWarmScratchInTmpRoot(t *testing.T) {
	k := newGoWarmKit(t)
	root := testkit.TinyDir(t)
	t.Setenv(TmpRootEnv, root)
	k.warm(t)
	seen := 0
	for _, l := range k.lines(t, k.log) {
		for _, kv := range strings.Fields(l) {
			_, v, _ := strings.Cut(kv, "=")
			seen++
			if filepath.Dir(filepath.Dir(v)) != root && filepath.Dir(v) != root {
				t.Errorf("%s is not under the tmp root %s", kv, root)
			}
		}
	}
	if seen == 0 {
		t.Fatal("the go shim recorded no environment")
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Errorf("tmp root keeps %d entries after the warm-up", len(es))
	}

	k2 := newGoWarmKit(t)
	t.Setenv(TmpRootEnv, "")
	k2.warm(t)
	for _, l := range k2.lines(t, k2.log) {
		if !strings.Contains(l, "TMPDIR="+k2.master+"/.scratch-") {
			t.Errorf("without a tmp root the scratch should stay in the cache dir: %s", l)
		}
	}
}

// test:warm-sweeps-scratch-residue-in-tmp-root (D-543): what a crashed warm-up
// left in the tmp root is swept by the next warm-up of the same project, and
// nothing that belongs to another project, a run or a language warm-up is.
func TestWarmSweepsScratchResidueInTmpRoot(t *testing.T) {
	k := newGoWarmKit(t)
	root := testkit.TinyDir(t)
	t.Setenv(TmpRootEnv, root)
	mine := filepath.Join(root, scratchPrefix(k.master)+"crashed")
	other := filepath.Join(root, scratchPrefix(filepath.Join(k.master, "other"))+"live")
	run := filepath.Join(root, "fm-r1-abcdef")
	lang := filepath.Join(root, "fw-123")
	for _, d := range []string{filepath.Join(mine, "tmp", "ro"), other, run, lang} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(mine, "tmp", "ro"), 0o500); err != nil {
		t.Fatal(err)
	}
	k.warm(t)
	if _, err := os.Lstat(mine); err == nil {
		t.Errorf("residue %s of a crashed warm-up survived", mine)
	}
	for _, d := range []string{other, run, lang} {
		if _, err := os.Lstat(d); err != nil {
			t.Errorf("%s was removed: %v", d, err)
		}
	}
}

// test:warm-scratch-falls-back-when-tmp-root-full (D-543): a tmp root with too
// little free space is not used for the scratch; the warm-up falls back to the
// cache dir, as without a tmp root, and leaves nothing in the root.
func TestWarmScratchFallsBackWhenTmpRootFull(t *testing.T) {
	k := newGoWarmKit(t)
	root := testkit.TinyDir(t)
	t.Setenv(TmpRootEnv, root)
	t.Setenv(shorttmp.MinFreeEnv, "4611686018427387904")
	k.warm(t)
	for _, l := range k.lines(t, k.log) {
		if !strings.Contains(l, "TMPDIR="+k.master+"/.scratch-") {
			t.Errorf("a full tmp root should send the scratch to the cache dir: %s", l)
		}
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Errorf("tmp root has %d entries", len(es))
	}
}
