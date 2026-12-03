package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// failStage is one stage of the blueprint flow that is made to fail until the
// requirement is handed off (D-250). The scripts after the failures are the
// retry's: they only run when the owner taps retry.
type failStage struct {
	name string
	// reason is a fragment of the raw failure the owner must read in the ask and the notice.
	reason string
	// resumedRole is the role whose session the retry resumes; its brief must carry carry.
	resumedRole api.Role
	section     string
	carry       string
	setup       func(q *ScriptQueue)
}

func failStages() []failStage {
	return []failStage{
		{name: "test_planning", reason: "sum.go", resumedRole: api.RoleAuthor, section: "Previous failure", carry: "sum.go",
			setup: func(q *ScriptQueue) {
				for i := range 3 { // the gate refuses a production file in every round
					round := strings.Repeat("// round\n", i)
					s := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst + round, "sum.go": SumGo + round})
					s.NeedResume = i > 0
					q.Push(api.RoleAuthor, s)
				}
				fix := AuthorCommits("tests only", map[string]string{"sum_test.go": SumTst + "// fixed\n"})
				fix.Actions = append([]scripted.Action{{Git: []string{"rm", "-q", "-f", "sum.go"}}}, fix.Actions...)
				fix.NeedResume = true
				q.Push(api.RoleAuthor, fix)
				q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
			}},
		{name: "coding", reason: "bad Sum", resumedRole: api.RoleCoder, section: "Previous failure", carry: "bad Sum",
			setup: func(q *ScriptQueue) {
				q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
				q.Push(api.RoleCoder, CoderCommits("first try", map[string]string{"sum.go": "package sum\n\nfunc Sum(a, b int) int { return a - b }\n"}))
				second := CoderCommits("second try", map[string]string{"sum.go": "package sum\n\nfunc Sum(a, b int) int { return a * b }\n"})
				second.NeedResume = true
				q.Push(api.RoleCoder, second)
				fix := CoderCommits("third try", map[string]string{"sum.go": SumGo})
				fix.NeedResume = true
				q.Push(api.RoleCoder, fix)
			}},
		{name: "reviewing", reason: "third problem", resumedRole: api.RoleCoder, section: "Open findings", carry: "third problem",
			setup: func(q *ScriptQueue) {
				q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
				q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
				for i, p := range []string{"first problem", "second problem", "third problem"} {
					q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, p))
					if i < 2 {
						fix := CoderCommits("fix "+p, map[string]string{"sum.go": SumGo + strings.Repeat("// fix\n", i+1)})
						fix.NeedResume = i == 0 // the second repair round starts a new session (B51, repair2)
						q.Push(api.RoleCoder, fix)
					}
				}
				fix := CoderCommits("fix third", map[string]string{"sum.go": SumGo + "// fixed\n"})
				fix.NeedResume = true
				q.Push(api.RoleCoder, fix)
				q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
			}},
	}
}

// handedOffWorld drives a requirement whose stage fails until the hand-off.
func handedOffWorld(t *testing.T, fs failStage) (a *app.App, clk *clock.Fake, q *ScriptQueue, contexts map[string]string, drive func(want string)) {
	t.Helper()
	q = NewScriptQueue(t)
	fs.setup(q)
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts = map[string]string{}
	drive = func(want string) { driveBlueprint(t, a, clk, 300, want, collectContexts(f, contexts)) }
	drive("handed_off")
	return a, clk, q, contexts, drive
}

func tapHandoff(t *testing.T, a *app.App, opt string) {
	t.Helper()
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	an := ask.Answerer{Store: ask.Store{DB: a.Stores.Work}, Deliver: func(ctx context.Context, req, askID, o string) error {
		return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, o)
	}}
	if res, err := an.Answer(context.Background(), id, opt); err != nil || res.Stale {
		t.Fatalf("tap %s: %+v, %v", opt, res, err)
	}
}

// test:blueprint-flow-two-rounds-asks-owner (D-250): a stage that fails twice
// hands the requirement off; the owner's Telegram ask and notice carry the raw
// failure and the retry and abandon buttons, and a tap on retry resumes the
// same stage with the failure text in the resumed session's brief, after which
// the requirement reaches done. Covers test planning, coding and review.
func TestBlueprintFlowTwoRoundsAsksOwner(t *testing.T) {
	t.Parallel()
	for _, fs := range failStages() {
		t.Run(fs.name, func(t *testing.T) {
			t.Parallel()
			a, _, q, contexts, drive := handedOffWorld(t, fs)

			var what, opts, notice string
			Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &what)
			Query(t, a, `SELECT options FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &opts)
			Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &notice)
			for what, text := range map[string]string{"ask": what, "notice": notice} {
				if !strings.Contains(text, fs.reason) {
					t.Errorf("the %s lacks the raw reason %q:\n%s", what, fs.reason, text)
				}
			}
			if !strings.Contains(opts, "重试") || !strings.Contains(opts, "放弃") {
				t.Errorf("ask options lack retry and abandon: %s", opts)
			}
			before := q.Launches(fs.resumedRole)

			tapHandoff(t, a, "retry")
			drive("done")
			if q.Launches(fs.resumedRole) <= before {
				t.Fatalf("%s launches stayed at %d: the retry did not resume the stage", fs.resumedRole, before)
			}
			var last string
			Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = '`+string(fs.resumedRole)+`' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
			if got := Sections(contexts[last])[fs.section]; !strings.Contains(got, fs.carry) {
				t.Errorf("the resumed %s's %q lacks %q:\n%s", fs.resumedRole, fs.section, fs.carry, got)
			}
		})
	}
}

// test:blueprint-flow-abandon-ends-requirement (D-250): the abandon button of
// the hand-off ask ends the requirement for good: no run starts afterwards.
func TestBlueprintFlowAbandonEndsRequirement(t *testing.T) {
	t.Parallel()
	for _, fs := range failStages() {
		t.Run(fs.name, func(t *testing.T) {
			t.Parallel()
			a, clk, q, _, drive := handedOffWorld(t, fs)
			launches := map[api.Role]int{}
			for _, r := range []api.Role{api.RoleAuthor, api.RoleCoder, api.RoleReviewer} {
				launches[r] = q.Launches(r)
			}
			var runs int
			Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1'`, &runs)

			tapHandoff(t, a, "drop")
			drive("dropped")
			for range 20 {
				clk.Advance(time.Minute)
				if _, err := a.Sched.Tick(context.Background()); err != nil {
					t.Fatal(err)
				}
				a.Sched.WaitSessions()
			}
			for r, n := range launches {
				if q.Launches(r) != n {
					t.Errorf("%s launches %d after the abandon, was %d", r, q.Launches(r), n)
				}
			}
			var after, open int
			Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1'`, &after)
			Query(t, a, `SELECT count(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &open)
			if after != runs || open != 0 {
				t.Errorf("runs %d -> %d, open asks %d after the abandon, want none new", runs, after, open)
			}
			if got := bpField(t, a, "$.state"); got != "dropped" {
				t.Errorf("state %q, want dropped", got)
			}
		})
	}
}
