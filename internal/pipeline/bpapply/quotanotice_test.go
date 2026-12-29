package bpapply

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// test:ci-quota-notice-once-per-project (D-684 5): one notice per project and
// outage, naming the project; after a CI verdict the next outage is told anew.
func TestCiQuotaNoticeOncePerProject(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	apply := func(id string, ev blueprint.Event) {
		t.Helper()
		m := e.machine(id)
		m.State, m.Active, m.Branch = blueprint.CIWait, "", "foreman/"+id
		e.seed(id, m)
		if _, err := e.bp.Apply(context.Background(), id, ev); err != nil {
			t.Fatal(err)
		}
	}
	quota := blueprint.Event{Name: "ci_fail", CIQuota: true}
	ids := []string{"R-optdesk-1", "R-optdesk-2", "R-other-1"}
	for _, id := range ids {
		e.req(id, "")
		e.toCoding(id)
		apply(id, quota)
	}
	told := func(project string) (n int) {
		e.scan(`SELECT COUNT(*) FROM notify_queue WHERE kind = 'outcome_ci_quota' AND message LIKE '项目 `+project+`：%'`, &n)
		return n
	}
	if a, b := told("optdesk"), told("other"); a != 1 || b != 1 {
		t.Fatalf("notices optdesk %d other %d, want one each", a, b)
	}
	var msg string
	e.scan(`SELECT message FROM notify_queue WHERE subject = 'optdesk'`, &msg)
	for _, want := range []string{"很可能是免费额度用完或账单问题", "foreman continue R-optdesk-1"} {
		if !strings.Contains(msg, want) {
			t.Errorf("notice lacks %q:\n%s", want, msg)
		}
	}
	// while still waiting the notice repeats once a day, not before
	e.clk.Advance(23 * time.Hour)
	apply("R-optdesk-2", quota)
	if n := told("optdesk"); n != 1 {
		t.Errorf("notices %d within 24h, want 1", n)
	}
	e.clk.Advance(2 * time.Hour)
	apply("R-optdesk-1", quota)
	apply("R-optdesk-2", quota)
	if n := told("optdesk"); n != 2 {
		t.Errorf("notices %d after 25h, want 2", n)
	}
	apply("R-optdesk-1", blueprint.Event{Name: "ci_pass"})
	apply("R-optdesk-2", quota)
	if n := told("optdesk"); n != 3 {
		t.Errorf("notices %d after a new outage, want 3", n)
	}
}
