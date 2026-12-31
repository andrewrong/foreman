package notice

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// quotaAnnotation is CONSTRUCTED from GitHub's documented wording; no real
// sample of a job refused for billing reasons was available (D-684).
const quotaAnnotation = "The job was not started because recent account payments have failed or your spending limit needs to be increased. Please check the 'Billing & plans' section in your settings"

func ciTick(t *testing.T, a *app.App, clk *clock.Fake, by time.Duration) {
	t.Helper()
	clk.Advance(by)
	if _, err := a.Sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.Sched.WaitSessions()
}

func count(t *testing.T, a *app.App, q string) (n int) {
	t.Helper()
	Query(t, a, q, &n)
	return n
}

const waiting = `SELECT COUNT(*) FROM requirements WHERE json_extract(bp, '$.state') = 'waiting' AND json_extract(bp, '$.reason') = 'ci_quota'`

// look is one look at CI after wait: the wait ends, CI is read, maybe rerun and
// read again, until n requirements wait once more or, if they go on, six ticks.
func look(t *testing.T, a *app.App, clk *clock.Fake, wait time.Duration, n int) {
	t.Helper()
	ciTick(t, a, clk, wait)
	for range 6 {
		ciTick(t, a, clk, 61*time.Second)
		if count(t, a, waiting) == n {
			return
		}
	}
}

// lastAttempt is the newest CI attempt of any head; call it with the fake locked.
func lastAttempt(gh *FakeGitHub) (n int) {
	for _, h := range gh.Heads {
		n = max(n, h.Attempt)
	}
	return n
}

// test:blueprint-ci-quota-waits-and-resumes (D-684): the hosted jobs end as
// failure without a step and the annotation names billing. No coder, no repair
// round, no hand-off however long it lasts; one notice for two requirements;
// the failed jobs are rerun at most once per interval and the requirement
// merges once they run again.
func TestBlueprintCiQuotaWaitsAndResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, gh := FlowWorldGh(t, q)
	greenAfter := math.MaxInt // attempts after this one start
	gh.Set(func() {
		gh.Now = clk.Now
		gh.Plan = func(_ string, attempt int) CiOutcome {
			if attempt > greenAfter {
				return CiOutcome{Conclusion: "success"}
			}
			return CiOutcome{Conclusion: "failure", NoSteps: true, Annotation: quotaAnnotation}
		}
	})
	SubmitUnflowed(t, a)
	second := model.Requirement{ID: "R-m2", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/R-m2", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum again", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, second, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600 && count(t, a, waiting) < 2; i++ {
		ciTick(t, a, clk, 5*time.Second)
	}
	if n := count(t, a, waiting); n != 2 {
		var bp string
		Query(t, a, `SELECT group_concat(id || ' ' || bp, char(10)) FROM requirements`, &bp)
		t.Fatalf("%d requirements wait for the CI quota, want 2:\n%s", n, bp)
	}

	const coders = `SELECT COUNT(*) FROM runs WHERE role = 'coder'`
	const handedOff = `SELECT COUNT(*) FROM requirements WHERE json_extract(bp, '$.state') = 'handed_off'`
	const rounds = `SELECT COALESCE(SUM(json_extract(bp, '$.repair_rounds')), 0) FROM requirements`
	for range 5 { // over 5 hours: past the 4 hour hand-off of a red default branch
		look(t, a, clk, 70*time.Minute, 2)
	}
	if n := count(t, a, handedOff); n != 0 {
		t.Fatalf("%d requirements handed off while the quota is empty", n)
	}
	if n, r := count(t, a, coders), count(t, a, rounds); n != 2 || r != 0 {
		t.Errorf("coder runs %d repair rounds %d, want 2 and 0", n, r)
	}
	// 15m between the first reruns of a run, then 16h: GitHub allows 50 reruns.
	if n := gh.Reruns(); n < 2 || n > 6 {
		t.Errorf("%d reruns in 5 looks, want one a run at first, then none", n)
	}
	notices, err := ask.Store{DB: a.Stores.Work}.Notices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	for _, n := range notices {
		if strings.Contains(n.Msg, "GitHub") {
			told = append(told, n.Msg)
		}
	}
	if len(told) != 1 {
		t.Fatalf("owner notices %q, want one for the whole project", told)
	}
	for _, want := range []string{"GitHub 没有分配机器", "很可能是免费额度用完或账单问题", "代码没有问题的迹象", "自动重试", "Billing", "foreman continue R-m"} {
		if !strings.Contains(told[0], want) {
			t.Errorf("notice lacks %q:\n%s", want, told[0])
		}
	}

	gh.Set(func() { greenAfter = lastAttempt(gh) })
	const done = `SELECT COUNT(*) FROM requirements WHERE json_extract(bp, '$.state') = 'done'`
	for i := 0; i < 6 && count(t, a, done) == 0; i++ {
		look(t, a, clk, 17*time.Hour, 2)
	}
	if count(t, a, done) == 0 {
		var bp string
		Query(t, a, `SELECT group_concat(id || ' ' || bp, char(10)) FROM requirements`, &bp)
		t.Fatalf("nothing merged after the jobs run again:\n%s", bp)
	}
	if n := count(t, a, coders); n != 2 {
		t.Errorf("coder runs %d after recovery, want 2", n)
	}
}

// test:blueprint-ci-quota-only-with-annotation (D-684 4): a job without steps
// but without a billing annotation, and a job that ran its steps, are ordinary
// failures: the coder gets a repair round and nothing is said about quota.
func TestBlueprintCiQuotaOnlyWithAnnotation(t *testing.T) {
	t.Parallel()
	for name, out := range map[string]CiOutcome{
		"no steps, other annotation": {Conclusion: "failure", NoSteps: true, Annotation: "Process completed with exit code 1."},
		"no steps, no annotation":    {Conclusion: "failure", NoSteps: true},
		"steps ran, billing text":    {Conclusion: "failure", Annotation: quotaAnnotation, Log: "--- FAIL: TestSum\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := NewScriptQueue(t)
			q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
			q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
			_, a, clk, gh := FlowWorldGh(t, q)
			gh.Set(func() { gh.Plan = func(string, int) CiOutcome { return out } })
			SubmitUnflowed(t, a)
			for i := 0; i < 600 && BpField(t, a, "$.repair_rounds") != "1"; i++ {
				ciTick(t, a, clk, 5*time.Second)
			}
			if n := BpField(t, a, "$.repair_rounds"); n != "1" {
				t.Fatalf("repair rounds %q, want 1 (state %s reason %s)", n, BpField(t, a, "$.state"), BpField(t, a, "$.reason"))
			}
			if n := count(t, a, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'outcome_ci_quota'`); n != 0 {
				t.Errorf("%d quota notices for an ordinary failure", n)
			}
		})
	}
}

// quotaWorld is one requirement whose CI never starts until green is set.
func quotaWorld(t *testing.T) (*app.App, *clock.Fake, *FakeGitHub, *int) {
	t.Helper()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, gh := FlowWorldGh(t, q)
	greenAfter := new(int)
	*greenAfter = math.MaxInt
	gh.Set(func() {
		gh.Now = clk.Now
		gh.Plan = func(_ string, attempt int) CiOutcome {
			if attempt > *greenAfter {
				return CiOutcome{Conclusion: "success"}
			}
			return CiOutcome{Conclusion: "failure", NoSteps: true, Annotation: quotaAnnotation}
		}
	})
	SubmitUnflowed(t, a)
	for i := 0; i < 600 && BpField(t, a, "$.reason") != "ci_quota"; i++ {
		ciTick(t, a, clk, 5*time.Second)
	}
	if st, why := BpField(t, a, "$.state"), BpField(t, a, "$.reason"); st != "waiting" || why != "ci_quota" {
		t.Fatalf("state %s reason %s, want waiting ci_quota", st, why)
	}
	return a, clk, gh, greenAfter
}

// test:blueprint-ci-quota-rerun-refused-keeps-waiting (D-684 3): GitHub refuses
// the rerun: no hand-off, no coder, the requirement goes on waiting.
func TestBlueprintCiQuotaRerunRefusedKeepsWaiting(t *testing.T) {
	t.Parallel()
	a, clk, gh, _ := quotaWorld(t)
	gh.Set(func() { gh.RerunStatus = 422 })
	for range 6 {
		ciTick(t, a, clk, 16*time.Minute)
		for range 3 {
			ciTick(t, a, clk, 61*time.Second)
		}
	}
	if gh.Reruns() == 0 {
		t.Fatal("no rerun was asked for")
	}
	if st, why := BpField(t, a, "$.state"), BpField(t, a, "$.reason"); st != "waiting" || why != "ci_quota" {
		t.Fatalf("state %s reason %s, want waiting ci_quota", st, why)
	}
	if n := count(t, a, `SELECT COUNT(*) FROM runs WHERE role = 'coder'`); n != 1 {
		t.Errorf("coder runs %d, want 1", n)
	}
}

// test:blueprint-ci-quota-continue-reruns (D-684 6): `foreman continue` of a
// requirement waiting for the quota reruns the jobs at once, however long the
// next rerun would still wait.
func TestBlueprintCiQuotaContinueReruns(t *testing.T) {
	t.Parallel()
	a, clk, gh, greenAfter := quotaWorld(t)
	for range 6 { // past the four quick reruns: the next one is 16h away
		look(t, a, clk, 16*time.Minute, 1)
	}
	before := gh.Reruns()
	gh.Set(func() { *greenAfter = lastAttempt(gh) })
	msg, err := a.Resume(context.Background(), "R-m1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "重跑 CI") {
		t.Errorf("reply %q does not say CI is rerun", msg)
	}
	for i := 0; i < 30 && BpField(t, a, "$.state") != "done"; i++ {
		ciTick(t, a, clk, 61*time.Second)
	}
	if st := BpField(t, a, "$.state"); st != "done" || gh.Reruns() != before+1 {
		t.Fatalf("state %s reruns %d (before %d), want done after one more rerun", st, gh.Reruns(), before)
	}
}

// test:blueprint-ci-quota-base-is-no-excuse (D-684 4): the default branch failed
// only for the quota, so a real failure of the same job on the head is the
// coder's, not a base_red wait.
func TestBlueprintCiQuotaBaseIsNoExcuse(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, gh := FlowWorldGh(t, q)
	gh.Set(func() {
		gh.Head("base1").Fixed = true
		gh.BaseRuns = []ops.Run{{ID: 1, Name: "ci", Status: "completed", Conclusion: "failure", Event: "push", HeadBranch: "main", HeadSHA: "base1"}}
		gh.Plan = func(head string, _ int) CiOutcome {
			if head == "base1" {
				return CiOutcome{Conclusion: "failure", NoSteps: true, Annotation: quotaAnnotation}
			}
			return CiOutcome{Conclusion: "failure", Log: "--- FAIL: TestSum\n"}
		}
	})
	SubmitUnflowed(t, a)
	for i := 0; i < 600 && BpField(t, a, "$.repair_rounds") != "1" && BpField(t, a, "$.reason") != "base_red"; i++ {
		ciTick(t, a, clk, 5*time.Second)
	}
	if r, why := BpField(t, a, "$.repair_rounds"), BpField(t, a, "$.reason"); r != "1" || why == "base_red" {
		t.Fatalf("repair rounds %q reason %q, want a repair round", r, why)
	}
}

// test:blueprint-ci-quota-without-annotations (D-684): the token reads neither
// check runs nor annotations (403), as on the private repository of the sample:
// the shape of the refused job makes the requirement wait, with no coder. The
// same shape on a public repository or a self-hosted runner, and a job that ran
// a step, are code failures.
func TestBlueprintCiQuotaWithoutAnnotations(t *testing.T) {
	t.Parallel()
	refused := CiOutcome{Conclusion: "failure", NoSteps: true}
	for name, c := range map[string]struct {
		out    CiOutcome
		public bool
		waits  bool
	}{
		"refused":           {out: refused, waits: true},
		"public repository": {out: refused, public: true},
		"self-hosted label": {out: CiOutcome{Conclusion: "failure", NoSteps: true, Labels: []string{"self-hosted"}}},
		"a step ran":        {out: CiOutcome{Conclusion: "failure", Log: "--- FAIL: TestSum\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := NewScriptQueue(t)
			q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
			q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
			_, a, clk, gh := FlowWorldGh(t, q)
			gh.Set(func() {
				gh.NoChecks, gh.Public, gh.Now = true, c.public, clk.Now
				gh.Plan = func(string, int) CiOutcome { return c.out }
			})
			SubmitUnflowed(t, a)
			for i := 0; i < 600 && BpField(t, a, "$.repair_rounds") != "1" && BpField(t, a, "$.reason") != "ci_quota"; i++ {
				ciTick(t, a, clk, 5*time.Second)
			}
			rounds, why := BpField(t, a, "$.repair_rounds"), BpField(t, a, "$.reason")
			if !c.waits {
				if rounds != "1" || why == "ci_quota" {
					t.Fatalf("repair rounds %q reason %q, want a repair round", rounds, why)
				}
				return
			}
			if why != "ci_quota" || (rounds != "" && rounds != "0") {
				t.Fatalf("repair rounds %q reason %q, want the quota wait", rounds, why)
			}
			if n := count(t, a, `SELECT COUNT(*) FROM runs WHERE role = 'coder'`); n != 1 {
				t.Errorf("coder runs %d, want 1", n)
			}
		})
	}
}

// test:blueprint-ci-quota-after-old-repair (D-684): a requirement an older
// release already sent to the coder for a refused job ends in the quota wait
// after the coder pushes, without another repair round.
func TestBlueprintCiQuotaAfterOldRepair(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	repair := CoderCommits("repair CI", map[string]string{"notes.txt": "ci\n"})
	repair.NeedFresh = true
	q.Push(api.RoleCoder, repair)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, gh := FlowWorldGh(t, q)
	first := "" // the head the old release judged as a code failure
	gh.Set(func() {
		gh.NoChecks, gh.Now = true, clk.Now
		gh.Plan = func(head string, _ int) CiOutcome {
			if first == "" || head == first {
				first = head
				return CiOutcome{Conclusion: "failure", Log: "--- FAIL: TestSum\n"}
			}
			return CiOutcome{Conclusion: "failure", NoSteps: true}
		}
	})
	SubmitUnflowed(t, a)
	for i := 0; i < 900 && BpField(t, a, "$.reason") != "ci_quota"; i++ {
		ciTick(t, a, clk, 5*time.Second)
	}
	if why, r := BpField(t, a, "$.reason"), BpField(t, a, "$.repair_rounds"); why != "ci_quota" || r != "1" {
		t.Fatalf("reason %q repair rounds %q, want the quota wait with the one round already used", why, r)
	}
	if n := count(t, a, `SELECT COUNT(*) FROM runs WHERE role = 'coder'`); n != 2 {
		t.Errorf("coder runs %d, want the old repair only", n)
	}
}
