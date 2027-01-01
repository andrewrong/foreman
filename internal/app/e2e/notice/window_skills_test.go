package notice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/testkit"
)

// A running window loads its skills from disk, and its sandbox may not write
// them: the daemon's tick brings them up to date.
// test:window-skills-refreshed-by-daemon (D-726)
func TestWindowSkillsRefreshedByDaemon(t *testing.T) {
	t.Parallel()
	w := NewCIWorldTuned(t, NoSeed, func(*app.Config) {})
	addReqWindow(t, w.Cfg.Home, "demo-req", "demo")
	dir := filepath.Join(w.Cfg.Home, "windows", "demo-req", "abilities")
	skill := filepath.Join(dir, "skills", "window-abilities", "SKILL.md")
	testkit.WriteFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), "{}")
	testkit.WriteFile(t, skill, "the text of the release before\n")
	// A window that never started has no skills and gets none.
	addReqWindow(t, w.Cfg.Home, "bare-req", "bare")

	sv := Serve(t, w.App, w.Cfg, w.Clk, app.DefaultTick, nil)
	t.Cleanup(sv.Stop)
	<-sv.Ticks
	got, err := os.ReadFile(skill)
	if err != nil || !strings.Contains(string(got), "# Window abilities") {
		t.Errorf("skill not refreshed (%v):\n%.200s", err, got)
	}
	if _, err := os.Stat(filepath.Join(w.Cfg.Home, "windows", "bare-req", "abilities")); err == nil {
		t.Error("a window without skills was given some")
	}
}
