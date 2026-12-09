package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-ci-never-started-hands-off (D-362 1): GitHub never lists a
// check run for the pull request head. The 35m ci_wait deadline passes: the
// first time the requirement waits one more bound (the CI may start late), the
// second time it is handed off, and the owner's notice says the CI never
// started (not "CI keeps running", which is what the blind ci_progress said).
func TestBlueprintCiNeverStartedHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, gh := flowWorldGh(t, q)
	gh.Set(func() { gh.NoRuns = true })
	submitUnflowed(t, a)
	driveBlueprint(t, a, clk, 300, "ci_wait")

	state := func() (st string) {
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
		return st
	}
	tick := func(by time.Duration) {
		t.Helper()
		clk.Advance(by)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions()
	}
	// Below the bound nothing happens, however often the CI is polled.
	for range 3 {
		tick(time.Minute)
	}
	if st := state(); st != "ci_wait" {
		t.Fatalf("state %s before the deadline, want ci_wait", st)
	}
	tick(36 * time.Minute) // the deadline passes: one more wait
	if st, n := state(), bpField(t, a, "$.counters.ci_never"); st != "ci_wait" || n != "1" {
		t.Fatalf("after the first deadline state %s ci_never %q, want ci_wait and 1", st, n)
	}
	if n := bpField(t, a, "$.counters.ci_extensions"); n != "" && n != "0" {
		t.Errorf("ci_extensions %q: a CI that never ran is not an extension", n)
	}
	tick(36 * time.Minute)
	if st := state(); st != "handed_off" {
		t.Fatalf("state %s after the second deadline, want handed_off", st)
	}
	var msg string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &msg)
	if !strings.Contains(msg, "CI never started") {
		t.Errorf("hand-off notice lacks the reason:\n%s", msg)
	}
}
