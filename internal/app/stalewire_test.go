package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:stale-herdr-daemon-wiring (D-574): in the composed daemon, a real herdr
// process whose program file was replaced is reported through the watcher's
// own Send, once, and the told state lands in the home's run directory.
func TestStaleHerdrDaemonWiring(t *testing.T) {
	home := shortHome(t)
	cfg := scriptedConfig(home, seedRemote(t, shortHome(t)), newWorkflowHub(t).srv.URL)
	cfg.Stale = procid.StaleExecutables // the daemon's own wiring (daemon.go)
	a := composeApp(t, cfg)
	a.Watch.Tmp = shorttmp.Gauge{Root: t.TempDir()} // never the host's real tmp root or gocache
	var notices []string
	a.Watch.Send = func(_ context.Context, text string) error { notices = append(notices, text); return nil }
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "herdr")
	pid, _ := testkit.Hold(t, exe, exe, dir)
	later := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC) // after any process started
	if err := os.Chtimes(exe, later, later); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Watch.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(notices) != 1 || !strings.Contains(notices[0], fmt.Sprint(pid)) || !strings.Contains(notices[0], "herdr") {
		t.Fatalf("notices %q, want one naming herdr and pid %d", notices, pid)
	}
	if _, err := os.Stat(filepath.Join(home, "run", "stale-exe.json")); err != nil {
		t.Fatalf("told state not kept: %v", err)
	}
}
