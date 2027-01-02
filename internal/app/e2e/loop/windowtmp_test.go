package loop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// test:window-tmp-switch-reaches-daemon (D-736): the configured switch reaches
// the daemon's cleaning of the windows' TMPDIRs, on its first tick.
func TestWindowTmpSwitchReachesDaemon(t *testing.T) {
	w := QuietBaseWorld(t, func(c *app.Config) { c.WorktreeSweep.WindowTmpApply = true })
	for _, d := range []string{
		filepath.Join(w.Cfg.Home, "windows", "demo"),
		filepath.Join(w.Cfg.TmpRoot, shorttmp.WindowName(w.Cfg.Home, "demo")),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	sv := Serve(t, w.App, w.Cfg, w.Clk, 30*time.Minute, nil)
	<-sv.Ticks
	got, err := os.ReadFile(filepath.Join(w.Cfg.Home, "run", "window-tmp.json"))
	if err != nil {
		t.Fatalf("no record of a pass: %v\n%s", err, sv.Out.String())
	}
	for _, want := range []string{`"apply":true`, `"id":"demo"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("record lacks %s: %s", want, got)
		}
	}
}
