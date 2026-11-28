package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const sumDocGo = "package sum\n\n// Sum adds two ints; the integration fix documents it.\nfunc Sum(a, b int) int { return a + b }\n"

// L1 failure is a real failing test: reconciler classification says real,
// l1_fail -> S31 adds the check finding, a fix step (type fix) and parks the
// integrate step on waiting(fix). The fix step runs code/check/review with the
// finding in its context and edits a file step 1 created, merges back (the
// requirement branch now has two commits), and S35 sends the integrate step
// through L1 again on the new head; with a fix step the requirement is no
// longer single-step, so the pass goes through integrate review (S30, S43)
// before the merge.
func TestM1L1FailBecomesFixStep(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	failHead := ""
	s.Gh.Plan = func(head string, _ int) CiOutcome {
		if failHead == "" {
			failHead = head // the first head fails, later heads pass
		}
		if head == failHead {
			return CiOutcome{Conclusion: "failure", Log: "=== RUN   TestSumIntegration\n--- FAIL: TestSumIntegration (0.00s)\nFAIL\n"}
		}
		return CiOutcome{Conclusion: "success"}
	}
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.AtStep(Step2, "waiting", "check", "fix", 80)
	firstHead := s.RemoteHead()

	fix := ReqID + "/S3"
	var typ, fixFor, acc, goal string
	Query(s.T, s.App, `SELECT type, COALESCE(fix_for, ''), acceptance, goal FROM steps WHERE id = '`+fix+`'`, &typ, &fixFor, &acc, &goal)
	if typ != "fix" || fixFor != Step2 {
		t.Fatalf("fix step: type %s fix_for %s", typ, fixFor)
	}
	var ids []string
	if err := json.Unmarshal([]byte(acc), &ids); err != nil || len(ids) != 1 {
		t.Fatalf("fix step acceptance %q", acc)
	}
	var kind, scope, tests, status string
	Query(t, s.App, `SELECT kind, scope, failing_tests, status FROM findings WHERE id = '`+ids[0]+`'`, &kind, &scope, &tests, &status)
	if kind != "check" || scope != Step2 || tests != `["TestSumIntegration"]` || status != "open" {
		t.Errorf("finding %s: kind %s scope %s tests %s status %s", ids[0], kind, scope, tests, status)
	}
	if n := s.ReqCounter("fix_steps"); n != 1 {
		t.Errorf("fix_steps %d, want 1", n)
	}
	if s.Gh.Reruns() != 0 {
		t.Errorf("a real failure was rerun %d times", s.Gh.Reruns())
	}

	s.Q.Push("coder", CoderFor("document Sum", map[string]string{"sum.go": sumDocGo}, ids[0]))
	s.Finish()
	s.WantRows("S04", "S40", "S05", "S41", "S06", "S42", "S10", "S07", "S31",
		"S04", "S40", "S05", "S41", "S06", "S42", "S35", "S07", "S30", "S06", "S43", "S08", "S44")
	if s.Count("S29") != 0 || s.Count("S60") != 0 {
		t.Errorf("rows %v: a many-step requirement took the single-step path", s.Rows)
	}
	if n := s.ReqCounter("fix_steps"); n != 1 {
		t.Errorf("fix_steps %d after the fix, want 1", n)
	}

	// The fix coder's context carries the finding: acceptance line and the
	// integrate step's check failure as "Previous failure".
	coders := s.RunsOf("coder")
	if len(coders) != 2 {
		t.Fatalf("coder runs %+v", coders)
	}
	ctx := s.ContextOf(coders[1].ID)
	cur := ctx["Current step "+fix]
	if !strings.Contains(cur, ids[0]) || !strings.Contains(cur, "check failed: TestSumIntegration") {
		t.Errorf("fix step section %q lacks the finding", cur)
	}
	if prev := ctx["Previous failure"]; !strings.Contains(prev, "Failing tests: TestSumIntegration") {
		t.Errorf("Previous failure %q", prev)
	}

	// The PR head moved with the fix; the merge pinned the final head, L1 ran on
	// both heads, and the requirement branch holds both step commits.
	finalHead := s.RemoteHead()
	if finalHead == firstHead || s.Pr("head_sha") != finalHead {
		t.Errorf("heads: first %s final %s row %s", firstHead, finalHead, s.Pr("head_sha"))
	}
	if len(s.Gh.Created) != 1 || len(s.Gh.Merges) != 1 || s.Gh.Merges[0]["sha"] != finalHead {
		t.Errorf("created %d, merges %+v, want one PR and a merge pinned to %s", len(s.Gh.Created), s.Gh.Merges, finalHead)
	}
	if n, _ := s.F.Git.Line(context.Background(), s.F.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); n != "2" {
		t.Errorf("requirement branch has %s commits beyond main, want 2 (step and fix)", n)
	}
	var fs string
	Query(t, s.App, `SELECT status FROM findings WHERE id = '`+ids[0]+`'`, &fs)
	if fs != "closed" {
		t.Errorf("integrate step's check finding %s is %s after L1 passed again (S30), want closed (implicit write of l1_pass)", ids[0], fs)
	}
}

// Transient L1 failures are rerun through OP-09 without an event, once per
// head (ACR-10). Cancelled job then green: no l1_fail ever; the single-step
// shortcut (S29) goes on to the merge.
func TestM1L1ClassificationRerunsCancelledJob(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Plan = func(_ string, attempt int) CiOutcome {
		if attempt == 0 {
			return CiOutcome{Conclusion: "cancelled"}
		}
		return CiOutcome{Conclusion: "success"}
	}
	s.Finish()
	s.WantRows("S07", "S29", "S08", "S44")
	if s.Count("S31") != 0 || s.Count("S32") != 0 {
		t.Errorf("rows %v: a cancelled job reached l1_fail", s.Rows)
	}
	if n := s.Gh.Reruns(); n != 1 {
		t.Errorf("reruns %d, want exactly 1", n)
	}
	if got := s.Pr("l1_reruns"); got != `{"`+s.RemoteHead()+`":1}` {
		t.Errorf("l1_reruns %s, want one rerun of the head", got)
	}
}

// A failed job whose log shows no failing test is transient too.
func TestM1L1ClassificationNoFailingTestIsRerun(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Plan = func(_ string, attempt int) CiOutcome {
		if attempt == 0 {
			return CiOutcome{Conclusion: "failure", Log: "Error: the operation was canceled. runner lost communication\n"}
		}
		return CiOutcome{Conclusion: "success"}
	}
	s.Finish()
	s.WantRows("S07", "S29", "S08", "S44")
	if s.Count("S31") != 0 || s.Gh.Reruns() != 1 {
		t.Errorf("rows %v, reruns %d: want one rerun and no l1_fail", s.Rows, s.Gh.Reruns())
	}
}

// The second failure of a head is l1_fail: exactly one rerun was made, and the
// l1_fail follows the rerun's own result, not the stale failure the fake
// keeps listing for one poll after the rerun.
func TestM1L1SecondFailureIsL1Fail(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "cancelled"} }
	s.AtStep(Step2, "waiting", "check", "fix", 80)
	s.WantRows("S07", "S31")
	if n := s.Gh.Reruns(); n != 1 {
		t.Errorf("reruns %d, want exactly 1 for the head", n)
	}
	head := s.RemoteHead()
	s.Gh.Set(func() {
		if h := s.Gh.Heads[head]; h.Attempt != 1 || h.Phase != 1 {
			t.Errorf("l1_fail came at attempt %d phase %d: not after the rerun finished", h.Attempt, h.Phase)
		}
	})
	if s.Count("S31") != 1 || s.ReqCounter("fix_steps") != 1 {
		t.Errorf("S31 hit %d times, fix_steps %d", s.Count("S31"), s.ReqCounter("fix_steps"))
	}
}

// ci_progress extends the 35m deadline only when it passes (S38, ACR-24: a run
// in progress), never at each poll; the Run stays; at the cap (12) the next
// deadline holds the requirement for the owner (S38b, H7).
func TestM1CIProgressExtendsDeadlineOnlyAtDeadline(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Pending = true
	s.AtStep(Step2, "waiting", "check", "ci", 80)
	for i := 1; i <= 12; i++ {
		deadline := s.DeadlineOf(Step2)
		s.Clk.Advance(deadline.Add(-5 * time.Second).Sub(s.Clk.Now()))
		s.Tick() // polls just before the deadline: nothing happens
		s.Tick()
		if n := s.Count("S38"); n != i-1 {
			t.Fatalf("round %d: S38 hit %d times before the deadline", i, n)
		}
		s.Clk.Advance(5 * time.Second)
		s.Tick()
		s.Tick()
		if n := s.Count("S38"); n != i {
			t.Fatalf("round %d: S38 hit %d times after the deadline, want %d (once per deadline)", i, n, i)
		}
		if got := s.Counter(Step2, "ci_extensions"); got != i {
			t.Fatalf("ci_extensions %d, want %d", got, i)
		}
		if !s.DeadlineOf(Step2).After(deadline) {
			t.Fatalf("round %d: deadline not extended", i)
		}
		if st, _, why := s.StepPos(Step2); st != "waiting" || why != "ci" {
			t.Fatalf("round %d: step %s/%s", i, st, why)
		}
	}
	// The ci_watch Run lives on across extensions (same Run, never ended).
	if runs := s.RunsOf("ci_watch"); len(runs) != 1 || runs[0].Status == "ended" {
		t.Errorf("ci_watch runs %+v: the Run must continue across extensions", runs)
	}
	s.Clk.Advance(36 * time.Minute)
	s.Tick()
	s.WantRows("S07", "S38", "S38b")
	if st, _, why := s.StepPos(Step2); st != "waiting" || why != "hold" {
		t.Errorf("step %s/%s at the cap, want waiting/hold", st, why)
	}
	if got := s.OpenAsks(); len(got) != 1 || got[0] != "H7 "+Step2 {
		t.Errorf("open asks %v, want one H7 about the integrate step", got)
	}
	if h := s.Hold(); h != "owner" {
		t.Errorf("hold %s, want owner", h)
	}
}

// lease_wait: the poll hits the GitHub rate limit; the step stays silent until
// its deadline, then the deadline is extended (S37, not an infra count) and
// the Run goes on.
func TestM1LeaseWaitExtendsDeadlineOnlyAtDeadline(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.AtStep(Step2, "waiting", "check", "ci", 80)
	s.Gh.Set(func() { s.Gh.Limited, s.Gh.ResetUnix = true, s.Clk.Now().Unix() })
	for i := 0; i < 5; i++ {
		s.Tick()
	}
	if s.Count("S37") != 0 || s.Count("S38") != 0 {
		t.Fatalf("rows %v: deadline events before the deadline", s.Rows)
	}
	deadline := s.DeadlineOf(Step2)
	s.Clk.Advance(deadline.Add(time.Second).Sub(s.Clk.Now()))
	s.Tick()
	s.Tick()
	if s.Count("S37") != 1 {
		t.Fatalf("rows %v: want exactly one S37 at the deadline", s.Rows)
	}
	if got := s.Counter(Step2, "ci_extensions"); got != 1 {
		t.Errorf("ci_extensions %d, want 1", got)
	}
	if got := s.Counter(Step2, "infra"); got != 0 {
		t.Errorf("infra counter %d: a quota wait must not count as infra", got)
	}
	if runs := s.RunsOf("ci_watch"); len(runs) != 1 || runs[0].Status == "ended" {
		t.Errorf("ci_watch runs %+v", runs)
	}
	if !s.DeadlineOf(Step2).After(deadline) {
		t.Error("deadline not extended")
	}
}
