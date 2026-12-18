package ship

import (
	"os"
	"strings"
	"testing"
)

// test:ship-check-runs-every-gate-no-push (D-519): the pre-flight check runs the
// red check, merge, fast and slow gates even when an earlier one failed, prints
// one PASS or FAIL per gate, exits with the gate code, and touches no ref, lock,
// CI or deploy.
func TestShipCheckRunsEveryGateNoPush(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	r.gates.red = map[string]error{"task/b": errString("red")}
	r.gates.fastErr = errString("vet broke")
	r.gates.slowErr = errString("deadcode found one")
	r.Check = true
	before := r.snap(t)

	code := r.run(t, "task/a", "task/b")
	out := r.out.String()
	if code != ExitGate {
		t.Fatalf("exit %d, want %d:\n%s", code, ExitGate, out)
	}
	if r.gates.fast != 1 || r.gates.slow != 1 {
		t.Errorf("gates fast=%d slow=%d, want both to run once despite failures", r.gates.fast, r.gates.slow)
	}
	for _, want := range []string{"gate red: FAIL", "gate merge: PASS", "gate fast: FAIL", "gate slow: FAIL",
		"fast gate failed: vet broke", "slow gate failed: deadcode found one", "check FAILED"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, bad := range []string{"would push", "would deploy", "pushed", "CI=green"} {
		if strings.Contains(out, bad) {
			t.Errorf("check output mentions %q:\n%s", bad, out)
		}
	}
	if after := r.snap(t); after != before {
		t.Errorf("check changed the repository:\nbefore %+v\nafter  %+v", before, after)
	}
	if r.ci.polls != 0 || len(r.ci.reruns) != 0 || r.dep.deployed != 0 || r.dep.polls != 0 {
		t.Errorf("forge/deploy touched: polls=%d reruns=%v deployed=%d", r.ci.polls, r.ci.reruns, r.dep.deployed)
	}
	if _, err := os.Stat(r.LockPath); !os.IsNotExist(err) {
		t.Errorf("check took the ship lock: %v", err)
	}
}

// test:ship-check-pass (D-519): with every gate green the check prints PASS per
// gate and exits 0, and a merge conflict is a FAIL of the merge gate.
func TestShipCheckPass(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.Check = true
	if code := r.run(t, "task/a"); code != ExitOK {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	out := r.out.String()
	for _, want := range []string{"gate red: PASS", "gate merge: PASS", "gate fast: PASS", "gate slow: PASS", "check OK"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "FAIL") {
		t.Errorf("unexpected FAIL:\n%s", out)
	}

	c := newRig(t)
	c.taskBranch(t, "task/x", "a.txt", "x\n")
	c.taskBranch(t, "task/y", "a.txt", "y\n")
	c.Check = true
	if code := c.run(t, "task/x", "task/y"); code != ExitConflict {
		t.Fatalf("conflict: exit %d:\n%s", code, c.out)
	}
	if !strings.Contains(c.out.String(), "gate merge: FAIL") || c.gates.fast != 0 {
		t.Errorf("conflict output/gates: fast=%d\n%s", c.gates.fast, c.out)
	}
}
