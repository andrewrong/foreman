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
		got := checkWith(t, dropLine(`- { states: [waiting], reasons: [ci], events: [infra]`))
		wantErrors(t, got, "uncovered: waiting/check/integrate/ci event=infra")
	})
}

// test:pending-deadline-senders-are-listed (D-151): every deadline_passed row
// declares its sender, and a row without one in code is listed in no_outcome.
func TestPendingDeadlineSendersAreListed(t *testing.T) {
	t.Run("unlisted pending sender", func(t *testing.T) {
		got := checkWith(t, replace(`rows: [S09, S17,`, `rows: [S17,`))
		wantErrors(t, got, "pending deadline sender not listed in no_outcome: S09")
	})
	t.Run("listed but wired", func(t *testing.T) {
		got := checkWith(t, replace(`rows: [S09, S17,`, `rows: [S09, S13, S17,`))
		wantErrors(t, got, "no_outcome lists a row whose sender is wired: S13 (sched.wake)")
	})
	t.Run("row without a sender", func(t *testing.T) {
		got := checkWith(t, replace(`出口仍是 dispatch", sender: pending }`, `出口仍是 dispatch" }`))
		wantErrors(t, got, "deadline_passed row without sender: S09")
	})
	t.Run("deadline without a row", func(t *testing.T) {
		got := checkWith(t, dropLine(`- { id: S13,`))
		wantErrors(t, got, "no deadline_passed row: waiting/code/build/quota")
	})
}
