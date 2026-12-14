package schema

import (
	"testing"
	"time"
)

// D-427: the stall router's thresholds and the automatic retry come from
// notify.toml with defaults, and a negative threshold is refused.
func TestStallConfig(t *testing.T) {
	n := Defaults().Notify
	if n.StallAfter.D() != time.Hour || n.StallRemindAfter.D() != 12*time.Hour || !n.StallAutoRetry {
		t.Fatalf("defaults %v / %v / %v, want 1h / 12h / true", n.StallAfter.D(), n.StallRemindAfter.D(), n.StallAutoRetry)
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, NotifyFile, "stall_after = \"20m\"\nstall_remind_after = \"2h\"\nstall_auto_retry = false\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if e.Notify.StallAfter.D() != 20*time.Minute || e.Notify.StallRemindAfter.D() != 2*time.Hour || e.Notify.StallAutoRetry {
		t.Fatalf("from the file: %+v", e.Notify)
	}
	write(t, home, NotifyFile, "stall_after = \"-1h\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a negative stall_after was accepted")
	}
}
