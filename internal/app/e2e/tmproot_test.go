package e2e

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:tmp-root-applied-by-compose (D-499): composing the daemon with a
// configured tmp_root makes the per-Run temp dirs live there: the startup sweep
// clears an orphan fm-* directory under that root, and a new Run's short TMPDIR
// is created under it.
func TestTmpRootAppliedByCompose(t *testing.T) {
	root := testkit.TinyDir(t)
	t.Setenv(launch.TmpRootEnv, "") // restored when the test ends; Compose sets it
	f := NewFixture(t)
	_, ghURL := NewFakeGitHub(t, func(string) string { return "" })
	cfg := f.Config(clock.NewFake(time.Unix(1_800_000_000, 0)), ghURL, nil)
	cfg.TmpRoot = root
	orphan := filepath.Join(root, launch.ShortTmpName("r9", launch.ShortTmpTag(filepath.Join(cfg.Home, "runs", "r9"))))
	if err := os.Mkdir(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if _, err := os.Lstat(orphan); !os.IsNotExist(err) {
		t.Errorf("the startup sweep did not clear %s under the configured root (err %v)", orphan, err)
	}
	dir, err := launch.EnsureShortTmp("r1", filepath.Join(cfg.Home, "runs", "r1"))
	if err != nil || filepath.Dir(dir) != root {
		t.Errorf("a Run's short TMPDIR %q (err %v) is not under the configured root %s", dir, err, root)
	}
}
