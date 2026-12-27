package loop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:daemon-loop-caps-window-go-cache (D-657): the daemon loop trims the Go
// build caches of the windows under the owner's home, hourly, and says so.
func TestDaemonLoopCapsWindowGoCache(t *testing.T) {
	t.Parallel()
	owner := t.TempDir()
	w := QuietBaseWorld(t, func(cfg *app.Config) { cfg.OwnerHome = owner })
	entry := func(i string, age time.Duration) string {
		p := filepath.Join(owner, "Library", "Caches", "foreman-window", "p-1", "go-build", "ab", strings.Repeat(i, 32)+"-d")
		testkit.WriteFile(t, p, "x")
		at := w.Clk.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, recent := entry("ab", 100*time.Hour), entry("cd", time.Hour)

	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.Ticks
	if !gone(old) || gone(recent) {
		t.Fatalf("after the first tick: old gone=%v recent gone=%v, want true false\n%s", gone(old), gone(recent), sv.Out.String())
	}
	if !strings.Contains(sv.Out.String(), "window go cache p-1: removed 1 files") {
		t.Errorf("log lacks the removal:\n%s", sv.Out.String())
	}
	late := entry("ef", 100*time.Hour)
	sv.Step(time.Hour)
	if !gone(late) {
		t.Errorf("not trimmed again an hour later\n%s", sv.Out.String())
	}
	sv.Stop()
}
