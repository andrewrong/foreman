package schema

import (
	"testing"
	"time"
)

// test:handoff-escalate-config (D-454 3): the time a window has to answer a
// hand-off before it goes to the owner is 2h by default, comes from notify.toml,
// 0 switches the escalation off and a negative value is refused.
func TestHandoffEscalateConfig(t *testing.T) {
	if got := Defaults().Notify.HandoffEscalateAfter.D(); got != 2*time.Hour {
		t.Fatalf("default %v, want 2h", got)
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, NotifyFile, "handoff_escalate_after = \"30m\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Notify.HandoffEscalateAfter.D(); got != 30*time.Minute {
		t.Fatalf("from the file %v", got)
	}
	write(t, home, NotifyFile, "handoff_escalate_after = \"-1h\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a negative handoff_escalate_after was accepted")
	}
}
