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

// test:test-daemon-does-not-touch-shared-tmp-root (D-599): a daemon composed by
// the e2e kit never resolves the shared tmp root a ship gate exports as
// FOREMAN_TMP_ROOT. Its startup sweep and tmp sweep tick (which trims the Go
// build cache with a fake clock) would otherwise reap a production Run's temp
// directory and trim the real shared cache.
func TestTestDaemonDoesNotTouchSharedTmpRoot(t *testing.T) {
	shared := testkit.TinyDir(t)
	t.Setenv(launch.TmpRootEnv, shared)
	f := NewFixture(t)
	_, ghURL := NewFakeGitHub(t, func(string) string { return "" })
	cfg := f.Config(clock.NewFake(time.Unix(1_800_000_000, 0)), ghURL, nil)
	// A quiet Run of another instance: same name shape as a production Run's TMPDIR.
	prod := filepath.Join(shared, launch.ShortTmpName("r9", launch.ShortTmpTag(filepath.Join(cfg.Home, "runs", "r9"))))
	if err := os.Mkdir(prod, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if _, err := os.Lstat(prod); err != nil {
		t.Errorf("the test daemon reaped %s under the shared tmp root: %v", prod, err)
	}
	if root, err := launch.ShortTmpRoot(); err != nil || root == shared {
		t.Errorf("the test daemon resolves tmp root %q (err %v), want a root of its own, not %s", root, err, shared)
	}
}
