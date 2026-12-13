package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-flow-two-rounds-asks-owner (D-250): a stage that fails twice
// hands the requirement off; the owner's Telegram ask and notice carry the raw
// failure and the retry and abandon buttons, and a tap on retry resumes the
// same stage with the failure text in the resumed session's brief, after which
// the requirement reaches done. Covers test planning, coding and review.
func TestBlueprintFlowTwoRoundsAsksOwner(t *testing.T) {
	t.Parallel()
	for _, fs := range FailStages() {
		t.Run(fs.Name, func(t *testing.T) {
			t.Parallel()
			a, _, q, contexts, drive := HandedOffWorld(t, fs)

			var what, opts, notice string
			Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &what)
			Query(t, a, `SELECT options FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &opts)
			Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &notice)
			for what, text := range map[string]string{"ask": what, "notice": notice} {
				if !strings.Contains(text, fs.Reason) {
					t.Errorf("the %s lacks the raw reason %q:\n%s", what, fs.Reason, text)
				}
			}
			if !strings.Contains(opts, "重试") || !strings.Contains(opts, "放弃") {
				t.Errorf("ask options lack retry and abandon: %s", opts)
			}
			before := q.Launches(fs.ResumedRole)

			TapHandoff(t, a, "retry")
			drive("done")
			if q.Launches(fs.ResumedRole) <= before {
				t.Fatalf("%s launches stayed at %d: the retry did not resume the stage", fs.ResumedRole, before)
			}
			var last string
			Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = '`+string(fs.ResumedRole)+`' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
			if got := Sections(contexts[last])[fs.Section]; !strings.Contains(got, fs.Carry) {
				t.Errorf("the resumed %s's %q lacks %q:\n%s", fs.ResumedRole, fs.Section, fs.Carry, got)
			}
		})
	}
}

// test:blueprint-flow-abandon-ends-requirement (D-250): the abandon button of
// the hand-off ask ends the requirement for good: no run starts afterwards.
func TestBlueprintFlowAbandonEndsRequirement(t *testing.T) {
	t.Parallel()
	for _, fs := range FailStages() {
		t.Run(fs.Name, func(t *testing.T) {
			t.Parallel()
			a, clk, q, _, drive := HandedOffWorld(t, fs)
			launches := map[api.Role]int{}
			for _, r := range []api.Role{api.RoleCoder, api.RoleReviewer} {
				launches[r] = q.Launches(r)
			}
			var runs int
			Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1'`, &runs)

			TapHandoff(t, a, "drop")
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
			if got := BpField(t, a, "$.state"); got != "dropped" {
				t.Errorf("state %q, want dropped", got)
			}
		})
	}
}
