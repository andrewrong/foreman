package loop

import (
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// The resident loop carries a requirement to done and, on a later tick, writes
// its run record from the stores the pipeline filled: the merge outcome and the
// first-round CI result the state engine persisted (D-194 1, 2).
func TestRunRecordWrittenByServeLoop(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	sv := serve(t, s.App, s.Cfg, s.Clk, app.DefaultTick, s.App.Sched.WaitSessions)
	<-sv.ticks
	for i := 0; i < 200 && !s.AllDone(); i++ {
		sv.step(app.DefaultTick)
	}
	if !s.AllDone() {
		t.Fatalf("requirement not done after 200 ticks\n%s", sv.out.String())
	}
	var outcome, firstCI string
	var n int
	for i := 0; i < 10 && n == 0; i++ {
		sv.step(app.DefaultTick)
		Query(t, s.App, `SELECT COUNT(*) FROM run_records WHERE req_id = '`+ReqID+`'`, &n)
	}
	sv.stop()
	if n != 1 {
		t.Fatalf("%d run records for %s after the loop ran on, want 1\n%s", n, ReqID, sv.out.String())
	}
	Query(t, s.App, `SELECT outcome, first_ci FROM run_records WHERE req_id = '`+ReqID+`'`, &outcome, &firstCI)
	if outcome != "merged" || firstCI != "pass" {
		t.Errorf("run record outcome %q, first CI %q; want merged and pass", outcome, firstCI)
	}
	var pr string
	Query(t, s.App, `SELECT first_ci FROM pull_requests WHERE req_id = '`+ReqID+`'`, &pr)
	if pr != "pass" {
		t.Errorf("pull_requests.first_ci = %q, want pass", pr)
	}
}
