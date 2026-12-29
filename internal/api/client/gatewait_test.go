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

// TestStatusRenderStuckError (D-509): the requirement line says in Chinese that
// the pipeline fails on it again and again, with the error and the count.
func TestStatusRenderStuckError(t *testing.T) {
	st := fixture()
	st.Requirements = []server.Req{
		{ID: "R-x-1", Priority: "P1", Phase: "queued", Title: "a", LastRun: tnow(), Stuck: "B06: cannot start a repair session (rounds 1, sessions 0)", StuckCount: 8},
		{ID: "R-x-2", Priority: "P1", Phase: "queued", Title: "b", LastRun: tnow()},
	}
	got := Render(st, time.UTC)
	want := "卡住：连续 8 次出错：B06: cannot start a repair session (rounds 1, sessions 0)"
	if !strings.Contains(got, want) || strings.Count(got, "卡住") != 1 {
		t.Errorf("want %q once in:\n%s", want, got)
	}
}

// test:status-render-ci-quota (D-684): status says in Chinese why a requirement waits.
func TestStatusRenderCiQuota(t *testing.T) {
	st := fixture()
	st.Requirements = []server.Req{{ID: "R-x-1", Priority: "P1", Phase: "ci_wait", Title: "a", LastRun: tnow(), BPReason: "ci_quota", CIQuotaSince: time.Date(2026, 12, 29, 2, 16, 0, 0, time.UTC)}}
	got := Render(st, time.UTC)
	for _, want := range []string{"很可能是 Actions 免费额度用完或账单问题", "自 12-29 02:16 起", "foreman continue R-x-1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
