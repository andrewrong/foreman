package sched

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// test:tier-leaves-a-launched-run-alone (D-651): the host reports a run as
// launched from the moment its launch lock is taken, before any pid.
func TestBPHostLaunched(t *testing.T) {
	h := BPHost{&Scheduler{d: Deps{Home: t.TempDir()}}}
	if h.Launched("r1") {
		t.Fatal("launched before the lock was taken")
	}
	if err := recover.TakeLock(h.Dir("r1"), time.Unix(1_800_000_000, 0), 1); err != nil {
		t.Fatal(err)
	}
	if !h.Launched("r1") || h.Launched("r2") {
		t.Fatal("only the run holding the lock is launched")
	}
}
