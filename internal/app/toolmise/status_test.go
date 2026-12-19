package toolmise

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// test:toolmise-status (D-537): the last check time and the failing tools are
// readable from the state file, for the status line.
func TestToolmiseStatus(t *testing.T) {
	r := newRig(t)
	if st := New(r.cfg).Status(); !st.CheckedAt.IsZero() || len(st.Failing) != 0 {
		t.Fatalf("status before any check: %+v", st)
	}
	r.settle()
	r.table.m["go"] = "1.27.5"
	r.mise.latest["go"] = "1.27.6"
	r.mise.installErr["go"] = errors.New("network down")
	r.tick(t)
	st := New(r.cfg).Status()
	if !st.CheckedAt.Equal(r.clk.Now()) {
		t.Errorf("checked at %v, want %v", st.CheckedAt, r.clk.Now())
	}
	if len(st.Failing) != 1 || !strings.Contains(st.Failing[0], "go") || !strings.Contains(st.Failing[0], "1.27.6") || !strings.Contains(st.Failing[0], "network down") {
		t.Fatalf("failing %q does not name tool, version and error", st.Failing)
	}
	delete(r.mise.installErr, "go")
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if st := New(r.cfg).Status(); len(st.Failing) != 0 {
		t.Fatalf("a success must clear the failure: %q", st.Failing)
	}
}
