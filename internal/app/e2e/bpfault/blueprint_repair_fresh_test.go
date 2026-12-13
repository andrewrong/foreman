package bpfault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:e2e-repair-fresh-session (D-301): a review_changes verdict sends the
// requirement back to the coder; the repair round is a new session (the scripted
// harness fails the run if it was asked to resume), a second session id is
// recorded, and the repair coder's context.md carries the handoff note with the
// reason, the diffstat of the branch, the requirement and the previous round.
func TestE2eRepairFreshSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, "Sum lacks a doc comment"))
	fix := CoderCommits("document Sum", map[string]string{"sum.go": SumGo + "\n// Sum adds.\n"})
	fix.NeedFresh = true
	q.Push(api.RoleCoder, fix)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	contexts := map[string]string{}
	var st string
	for tick := 1; tick <= 200 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				contexts[filepath.Base(filepath.Dir(m))] = string(b)
			}
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("blueprint state %q, want done", st)
	}
	if n := BpField(t, a, "$.session_ids[1]"); n == "" || n == BpField(t, a, "$.session_ids[0]") {
		t.Errorf("the repair round did not start a second session: %q", n)
	}
	first, second := NthRun(t, a, api.RoleCoder, 0), NthRun(t, a, api.RoleCoder, 1)
	if strings.Contains(contexts[first], "## Handoff note") {
		t.Errorf("the first session got a handoff note:\n%s", contexts[first])
	}
	md := contexts[second]
	for _, want := range []string{"## Handoff note", "### Why this round started", "the reviewer requested changes", "Sum lacks a doc comment",
		"### Branch change against the base", "sum.go", "changed",
		"### Original requirement", "### What the previous round tried"} {
		if !strings.Contains(md, want) {
			t.Errorf("repair coder's context lacks %q:\n%s", want, md)
		}
	}
}
