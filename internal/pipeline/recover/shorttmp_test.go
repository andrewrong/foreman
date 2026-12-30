package recover

import (
	"os"
	"path/filepath"
	"testing"
)

const tmpHome = "/h1" // not created: only the run directory path feeds the tag

func tmpName(id, home string) string {
	return "fm-" + id + "-" + shortTmpTag(filepath.Join(home, "runs", id))
}

func shortTmpRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{tmpName("r1", tmpHome), tmpName("r1", "/h2"), tmpName("r2", tmpHome), tmpName("a-b", tmpHome),
		"not-" + tmpName("r1", tmpHome), "fm-r1-short", "fm-r1"} {
		mkfile(t, filepath.Join(root, name, "f"))
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, tmpName("r3", tmpHome))); err != nil {
		t.Fatal(err)
	}
	mkfile(t, filepath.Join(root, tmpName("r4", tmpHome))) // a file, not a directory
	return root
}

// D-102: Run end removes that Run's directory of this home and nothing else.
func TestRemoveShortTmpOnlyThatRun(t *testing.T) {
	root := shortTmpRoot(t)
	runDir := filepath.Join(tmpHome, "runs", "r1")
	if err := RemoveShortTmp(root, runDir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{tmpName("r1", tmpHome): false, tmpName("r1", "/h2"): true, tmpName("r2", tmpHome): true,
		tmpName("a-b", tmpHome): true, "not-" + tmpName("r1", tmpHome): true, "fm-r1-short": true, "fm-r1": true} {
		if got := exists(filepath.Join(root, name)); got != want {
			t.Errorf("%s exists = %v, want %v", name, got, want)
		}
	}
	if err := RemoveShortTmp("", runDir); err != nil {
		t.Errorf("empty root: %v", err)
	}
	if err := RemoveShortTmp(filepath.Join(root, "missing"), runDir); err != nil {
		t.Errorf("missing root: %v", err)
	}
}

// D-102: the startup sweep removes the directories of this home that no live
// Run owns; another home's, links and plain files stay.
func TestSweepShortTmpKeepsLiveRuns(t *testing.T) {
	root := shortTmpRoot(t)
	n, err := SweepShortTmp(root, tmpHome, map[string]bool{"r2": true})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 { // r1 and a-b of this home
		t.Errorf("removed %d, want 2", n)
	}
	for name, want := range map[string]bool{tmpName("r1", tmpHome): false, tmpName("a-b", tmpHome): false, tmpName("r1", "/h2"): true,
		tmpName("r2", tmpHome): true, "not-" + tmpName("r1", tmpHome): true, "fm-r1-short": true, tmpName("r3", tmpHome): true, tmpName("r4", tmpHome): true} {
		if got := exists(filepath.Join(root, name)); got != want {
			t.Errorf("%s exists = %v, want %v", name, got, want)
		}
	}
}

// test:tmp-pressure-sizes-nothing-off-ram-disk (D-702): a tmp root that is not a
// volume of its own gets no pressure line, so nothing under it is measured; its
// free reading (0) says nothing.
func TestTmpPressureSizesNothingOffRamDisk(t *testing.T) {
	root := t.TempDir()
	if line, ok := TmpPressureLine(root, 0, false, 0, false); ok {
		t.Errorf("a pressure line off a RAM disk: %q", line)
	}
	if _, ok := TmpPressureLine(root, 0, true, 0, false); !ok {
		t.Error("a full RAM disk got no pressure line")
	}
}
