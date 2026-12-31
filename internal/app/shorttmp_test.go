package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// recover may not import sandbox, so it spells launch's fm-<run id>-<tag>
// convention itself (D-102); this pins the two together.
func TestShortTmpConventionMatchesBetweenLaunchAndRecover(t *testing.T) {
	t.Parallel()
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

type lowTmp struct{ free int }

func (l *lowTmp) FreePercent() (int, bool) { return l.free, true }
func (l *lowTmp) CacheBytes() int64        { return 0 }
func (l *lowTmp) VolumeFree() (int, bool)  { return l.free, true }

// test:tmp-low-holds-new-sessions (D-569): the hold the daemon hands the
// scheduler is on while the tmp root is short of space, off once it recovers.
func TestTmpLowHoldsNewSessions(t *testing.T) {
	t.Parallel()
	r, g := newHealthRig(t), &lowTmp{}
	r.app.Watch = &history.Watcher{Hist: history.New(r.stores.Global, r.clk), Meters: meter.NewStore(), Config: meter.DefaultConfig(), Clock: r.clk, Loc: time.UTC, Tmp: g}
	hold := r.app.holdSessions(Config{Clock: r.clk})
	for _, c := range []struct {
		free int
		held bool
	}{{50, false}, {9, true}, {25, false}} {
		g.free = c.free
		if err := r.app.Watch.Tick(context.Background()); err != nil || hold() != c.held {
			t.Fatalf("%d%% free: held %v, err %v, want held %v", c.free, hold(), err, c.held)
		}
	}
}
