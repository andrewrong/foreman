package client

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// test:status-render-gate-wait (D-358): status tells the owner in Chinese that
// a merge waits on the Gate, with the recorded reason and what it means.
func TestStatusRenderGateWait(t *testing.T) {
	st := fixture()
	st.Requirements = []server.Req{
		{ID: "R-x-1", Priority: "P1", Phase: "merging", Title: "a", LastRun: tnow(), GateWait: "red_base:github/base-health/x"},
		{ID: "R-x-2", Priority: "P1", Phase: "merging", Title: "b", LastRun: tnow(), GateWait: "slot_full:local/slots/merge/x"},
		{ID: "R-x-3", Priority: "P1", Phase: "merging", Title: "c", LastRun: tnow()},
	}
	got := Render(st, time.UTC)
	for _, want := range []string{
		"合并闸门等待：red_base:github/base-health/x（主分支检查为红，修复前不合并）",
		"合并闸门等待：slot_full:local/slots/merge/x（合并槽被占用）",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "合并闸门等待"); n != 2 {
		t.Errorf("gate wait shown %d times, want 2:\n%s", n, got)
	}
}
