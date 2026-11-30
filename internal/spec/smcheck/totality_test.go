package smcheck

import (
	"slices"
	"strings"
	"testing"
)

// checkWith applies edit to state-machine.yaml and returns the errors.
func checkWith(t *testing.T, edit mutate) []string {
	t.Helper()
	res, err := Check([]byte(edit(t, readSpec(t, "state-machine.yaml"))), []byte(readSpec(t, "protocol-run.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	return res.Errors
}

func wantErrors(t *testing.T, got []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing error %q; got:\n%s", w, strings.Join(got, "\n"))
		}
	}
}

// test:outcome-totality-holes-are-reported (D-151): a configuration with no
// exit for an outcome class is an error unless no_outcome lists it, and a
// listed exemption that a row already covers is an error too.
func TestOutcomeTotalityHolesAreReported(t *testing.T) {
	t.Run("missing exemption", func(t *testing.T) {
		got := checkWith(t, dropLine(`- { from: { state: waiting, reason: deps }, classes: [error, timeout]`))
		wantErrors(t, got, "no outcome: waiting/code/build/deps class=error", "no outcome: waiting/check/integrate/deps class=timeout")
	})
	t.Run("stale exemption", func(t *testing.T) {
		got := checkWith(t, replace(`  - { from: { state: queued }, classes: [fail, error],`,
			`  - { from: { state: queued }, classes: [ok, fail, error],`))
		wantErrors(t, got, "stale no_outcome: queued/code/build/ class=ok has a row")
	})
	t.Run("exemption without a reason", func(t *testing.T) {
		got := checkWith(t, replace(`reason: "排队中没有 Run，也没有处理器在跑，不会产生失败或错误结果"`, `reason: ""`))
		wantErrors(t, got, "no_outcome entry without a reason: [fail error]")
	})
	t.Run("event without a class", func(t *testing.T) {
		got := checkWith(t, replace(`    halt:    [drop, hold_drop]`, `    halt:    [drop]`))
		wantErrors(t, got, "event without an outcome class: hold_drop")
	})
	t.Run("waiting(ci) handler error is not swallowed", func(t *testing.T) {
		got := checkWith(t, chain(dropLine(`- { id: S100,`), dropLine(`- { id: S101,`)))
		wantErrors(t, got, "uncovered: waiting/check/integrate/ci event=infra")
	})
}

// test:pending-deadline-senders-are-listed (D-151): every deadline_passed row
// declares its sender, and a row without one in code is listed in no_outcome.
func TestPendingDeadlineSendersAreListed(t *testing.T) {
	const s09 = `出口仍是 dispatch", sender: sched.wake }`
	t.Run("unlisted pending sender", func(t *testing.T) {
		got := checkWith(t, replace(s09, `出口仍是 dispatch", sender: pending }`))
		wantErrors(t, got, "pending deadline sender not listed in no_outcome: S09")
	})
	t.Run("listed but wired", func(t *testing.T) {
		got := checkWith(t, replace(`  - { from: { state: running }, classes: [timeout],`,
			`  - { rows: [S13], classes: [timeout], reason: "x" }
  - { from: { state: running }, classes: [timeout],`))
		wantErrors(t, got, "no_outcome lists a row whose sender is wired: S13 (sched.wake)")
	})
	t.Run("row without a sender", func(t *testing.T) {
		got := checkWith(t, replace(s09, `出口仍是 dispatch" }`))
		wantErrors(t, got, "deadline_passed row without sender: S09")
	})
	t.Run("deadline without a row", func(t *testing.T) {
		got := checkWith(t, dropLine(`- { id: S13,`))
		wantErrors(t, got, "no deadline_passed row: waiting/code/build/quota")
	})
}

// test:deadline-senders-wired (D-153): every deadline_passed row of the real
// table has a sender in code, none is pending, and no_outcome lists no row.
func TestDeadlineSendersWired(t *testing.T) {
	s, err := Parse([]byte(readSpec(t, "state-machine.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range s.Rows {
		if r.Event != "deadline_passed" {
			continue
		}
		n++
		if r.Sender == "" || r.Sender == "pending" {
			t.Errorf("row %s: sender %q, want a wired sender", r.ID, r.Sender)
		}
	}
	if n == 0 {
		t.Fatal("no deadline_passed rows")
	}
	for _, e := range s.NoOutcome {
		if len(e.Rows) > 0 {
			t.Errorf("no_outcome lists pending rows %v", e.Rows)
		}
	}
}
