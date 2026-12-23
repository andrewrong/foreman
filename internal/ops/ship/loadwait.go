package ship

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v4/load"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// The machine check before the heavy gates (D-587). A ship that starts its
// gates on a machine at load 75 with a full RAM disk fails with timeouts and
// ENOSPC that say nothing about the change; it waits, bounded, or refuses.
const (
	// LoadPerCPU is the 1-minute load average per CPU above which the machine
	// counts as busy.
	LoadPerCPU = 3.0
	// LoadWait is how long a ship waits for a busy machine before it refuses.
	LoadWait = 15 * time.Minute
	// LoadPoll is how often it looks again.
	LoadPoll = 30 * time.Second
)

// machinePressure is the reason a machine reading is too busy to start the
// gates, or "" when it is quiet. ramRoot is the short RAM-disk root ("" when
// there is none) and ramRoom whether it has room (shorttmp.HasRoom).
func machinePressure(load1 float64, cpus int, ramRoot string, ramRoom bool) string {
	if limit := LoadPerCPU * float64(cpus); load1 > limit {
		return fmt.Sprintf("load average %.1f is over %.1f (%.0f per CPU, %d CPUs)", load1, limit, LoadPerCPU, cpus)
	}
	if ramRoot != "" && !ramRoom {
		return fmt.Sprintf("the RAM disk %s has less than %d GiB free", ramRoot, shorttmp.MinFree>>30)
	}
	return ""
}

// HostPressure reads this machine; a load average it cannot read does not
// block the ship.
func HostPressure() string {
	var load1 float64
	if avg, err := load.Avg(); err == nil {
		load1 = avg.Load1
	}
	root := shorttmp.ScratchRoot()
	return machinePressure(load1, runtime.NumCPU(), root, root == "" || shorttmp.HasRoom(root))
}

// awaitQuiet waits, on the clock, until the machine is quiet. It returns false
// when the machine stayed busy for LoadWait (the run is refused) or the run was
// interrupted (ctx is done).
func (s *Ship) awaitQuiet(ctx context.Context) bool {
	if s.Pressure == nil {
		return true
	}
	deadline := s.Clock.Now().Add(LoadWait)
	announced := false
	for {
		why := s.Pressure()
		if why == "" {
			return true
		}
		if !s.Clock.Now().Before(deadline) {
			s.say("the machine is too busy to start the gates: %s. Waited %s; ship again when it is quiet (no timeout was lengthened, no test skipped)", why, LoadWait)
			return false
		}
		if !announced {
			s.say("the machine is busy (%s); waiting up to %s for it to calm down", why, LoadWait)
			announced = true
		}
		select {
		case <-s.Clock.After(LoadPoll):
		case <-ctx.Done():
			return false
		}
	}
}
