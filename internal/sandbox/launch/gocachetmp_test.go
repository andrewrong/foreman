package launch

import (
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-543: the overlay moves into the short TMPDIR only when a tmp root is set and
// the run directory is outside it; a persistent health directory (under the
// root) keeps its overlay.
func TestGoCacheInTmpDecision(t *testing.T) {
	root := testkit.TinyDir(t)
	elsewhere := t.TempDir()
	cases := []struct {
		name, env, run string
		want           bool
	}{
		{"unconfigured", "", elsewhere, false},
		{"run dir elsewhere", root, elsewhere, true},
		{"run dir under the root", root, filepath.Join(root, "fm-hl-abc123"), false},
	}
	t.Setenv(shorttmp.MinFreeEnv, "1") // the host's real free space is not under test
	for _, c := range cases {
		t.Setenv(TmpRootEnv, c.env)
		if got := GoCacheInTmp(c.run); got != c.want {
			t.Errorf("%s: GoCacheInTmp(%s) = %v, want %v", c.name, c.run, got, c.want)
		}
	}
}

// test:go-cache-in-tmp-needs-free-space (D-543): a tmp root without the free
// space for an overlay is not used for it; the overlay stays in the run dir.
func TestGoCacheInTmpNeedsFreeSpace(t *testing.T) {
	root := testkit.TinyDir(t)
	elsewhere := t.TempDir()
	t.Setenv(TmpRootEnv, root)
	t.Setenv(shorttmp.MinFreeEnv, "1") // the host's real free space is not under test
	if !GoCacheInTmp(elsewhere) {
		t.Fatal("with room, the overlay belongs in the tmp root")
	}
	t.Setenv(shorttmp.MinFreeEnv, "4611686018427387904")
	if GoCacheInTmp(elsewhere) {
		t.Error("the tmp root has too little free space, the overlay should stay in the run dir")
	}
}
