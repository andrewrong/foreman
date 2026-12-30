package kit

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// A composed daemon writes its tmp root into the process environment (D-499), so
// a fixture made after it must not move with that variable; and its paths are
// the resolved ones, as the warm-up and the sandbox report them.
func TestFixtureRootIgnoresAComposedTmpRoot(t *testing.T) {
	t.Setenv(fixtureRootEnv, "")
	pinFixtureRoot() // as Main does
	other := t.TempDir()
	t.Setenv(shorttmp.RootEnv, other)
	f := NewFixture(t)
	if strings.HasPrefix(f.Home, other) {
		t.Errorf("fixture home %s follows the tmp root an earlier daemon left behind", f.Home)
	}
	if real, err := filepath.EvalSymlinks(f.Home); err != nil || real != f.Home {
		t.Errorf("fixture home %s resolves to %s (%v)", f.Home, real, err)
	}
}
