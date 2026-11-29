package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// recover may not import sandbox, so it spells launch's fm-<run id>-<tag>
// convention itself (D-102); this pins the two together.
func TestShortTmpConventionMatchesBetweenLaunchAndRecover(t *testing.T) {
	root := t.TempDir()
	home := "/h1"
	for _, id := range []string{"r1", "run-7"} {
		runDir := filepath.Join(home, "runs", id)
		dir := filepath.Join(root, launch.ShortTmpName(id, launch.ShortTmpTag(runDir)))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := recover.RemoveShortTmp(root, runDir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("RemoveShortTmp left %s (err %v)", dir, err)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if n, err := recover.SweepShortTmp(root, home, nil); err != nil || n != 1 {
			t.Errorf("SweepShortTmp removed %d (err %v), want 1", n, err)
		}
	}
}
