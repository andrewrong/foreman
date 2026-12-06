package schema

import (
	"testing"
	"time"
)

// TestLiveConfigDefaults: notify.live_alarm_after defaults to 30m and
// notify.stuck_after to 24h (D-331); they come from the file when set and a
// negative value is refused.
func TestLiveConfigDefaults(t *testing.T) {
	d := Defaults().Notify
	if time.Duration(d.LiveAlarmAfter) != 30*time.Minute || time.Duration(d.StuckAfter) != 24*time.Hour {
		t.Fatalf("defaults %v / %v, want 30m / 24h", time.Duration(d.LiveAlarmAfter), time.Duration(d.StuckAfter))
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, NotifyFile, "live_alarm_after = \"10m\"\nstuck_after = \"6h\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(e.Notify.LiveAlarmAfter) != 10*time.Minute || time.Duration(e.Notify.StuckAfter) != 6*time.Hour {
		t.Fatalf("from the file: %v / %v", time.Duration(e.Notify.LiveAlarmAfter), time.Duration(e.Notify.StuckAfter))
	}
	write(t, home, NotifyFile, "stuck_after = \"-1h\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a negative stuck_after was accepted")
	}
}
