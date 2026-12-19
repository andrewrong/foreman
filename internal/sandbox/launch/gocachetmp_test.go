package launch

import (
	"path/filepath"
	"testing"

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
	for _, c := range cases {
		t.Setenv(TmpRootEnv, c.env)
		if got := GoCacheInTmp(c.run); got != c.want {
			t.Errorf("%s: GoCacheInTmp(%s) = %v, want %v", c.name, c.run, got, c.want)
		}
	}
}
