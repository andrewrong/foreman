package ship

import (
	"strings"
	"testing"
	"time"
)

// test:ship-waits-for-quiet-machine (D-587): while the machine is over its
// load or RAM-disk threshold the ship waits on the clock, says why, and starts
// the gates only once it is quiet; the first gate sees a quiet machine.
func TestShipWaitsForQuietMachine(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.green(t)
	busyFor := 3
	var asked int
	var redAtLastAsk int
	r.Pressure = func() string {
		asked++
		redAtLastAsk = len(r.gates.redCalls)
		if asked <= busyFor {
			return "load average 75.2 is over 30.0 (3 per CPU, 10 CPUs)"
		}
		return ""
	}
	started := r.clk.Now()

	if code := r.run(t, "task/a"); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, r.out)
	}
	if asked != busyFor+1 {
		t.Errorf("machine probed %d times, want %d", asked, busyFor+1)
	}
	if redAtLastAsk != 0 {
		t.Errorf("gates had started (%d red checks) before the machine was quiet", redAtLastAsk)
	}
	if !strings.Contains(r.out.String(), "load average 75.2") || !strings.Contains(r.out.String(), "waiting") {
		t.Errorf("output does not say what it waits for:\n%s", r.out)
	}
	if waited := r.clk.Now().Sub(started); waited < time.Duration(busyFor)*LoadPoll {
		t.Errorf("waited %s on the clock, want at least %d polls of %s", waited, busyFor, LoadPoll)
	}
}

// test:ship-refuses-busy-machine (D-587): a machine that stays over the
// threshold for LoadWait is refused with a clear message and a precondition
// exit; no gate runs and nothing is merged.
func TestShipRefusesBusyMachine(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.greenScript(t)
	t.Cleanup(drive(r.clk, LoadPoll))
	r.Pressure = func() string { return "RAM disk /ram has less than 2 GiB free" }

	code := r.run(t, "task/a")
	if code != ExitPrecondition {
		t.Fatalf("exit %d, want %d:\n%s", code, ExitPrecondition, r.out)
	}
	if len(r.gates.redCalls) != 0 || r.gates.fast != 0 || r.gates.slow != 0 {
		t.Errorf("gates ran on a busy machine: red %v fast %d slow %d", r.gates.redCalls, r.gates.fast, r.gates.slow)
	}
	out := r.out.String()
	for _, want := range []string{"machine is too busy", "RAM disk", "ship again"} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q:\n%s", want, out)
		}
	}
}

// test:ship-machine-pressure-rule (D-587): the verdict of a machine reading:
// load is compared with LoadPerCPU times the CPU count; a RAM root without
// room is a reason of its own; a quiet machine has none.
func TestShipMachinePressureRule(t *testing.T) {
	for _, c := range []struct {
		name     string
		load     float64
		cpus     int
		root     string
		room     bool
		contains string // "" means quiet
	}{
		{"quiet", 12, 10, "/ram", true, ""},
		{"at the limit", 30, 10, "/ram", true, ""},
		{"load over", 75.2, 10, "/ram", true, "load average 75.2"},
		{"disk full", 1, 10, "/ram", false, "/ram"},
		{"no ram root, load fine", 1, 10, "", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := machinePressure(c.load, c.cpus, c.root, c.room)
			if c.contains == "" && got != "" || c.contains != "" && !strings.Contains(got, c.contains) {
				t.Errorf("machinePressure = %q, want %q", got, c.contains)
			}
		})
	}
}
