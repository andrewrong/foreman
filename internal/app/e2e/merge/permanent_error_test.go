package merge

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// untilTolerant ticks like the daemon does: a handler error comes back from Tick, is logged and
// the next tick goes on.
func untilTolerant(s *Scenario, max int, what string, cond func() bool) {
	s.T.Helper()
	for i := 0; i < max && !cond(); i++ {
		s.Clk.Advance(app.DefaultTick - time.Second)
		s.Clk.Advance(time.Second)
		if _, err := s.App.Sched.Tick(context.Background()); err != nil {
			s.T.Logf("tick error (the daemon logs it): %v", err)
		}
		s.App.Sched.WaitSessions()
	}
	if !cond() {
		s.T.Fatalf("%s: not reached after %d ticks; rows %v", what, max, s.Rows)
	}
}

// test:permanent-merge-error-frees-slot (D-193): two requirements share the one merge slot. The
// first one's merge is refused with a 422 that is not a merge conflict, every time. After the
// second identical refusal the step stops in a hold, gives the slot back and sends one notice;
// the second requirement then takes the slot and merges. Nothing but the fake GitHub is faked: the
// daemon, the Gate, the state machine and the notify queue are the real wiring.
func TestPermanentMergeErrorFreesSlot(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, SeedTwo)
	s.Gh.Set(func() {
		s.Gh.MergeFail = func(branch string) (int, string) {
			if branch == "foreman/"+ReqID {
				return 422, "Validation Failed"
			}
			return 0, ""
		}
	})
	const first, second = ReqID + "/S2", "R-m2/S2"
	untilTolerant(s, 200, first+" in a hold", func() bool { st, _, r := s.StepPos(first); return st == "waiting" && r == "hold" })
	untilTolerant(s, 200, second+" done", func() bool { st, _, _ := s.StepPos(second); return st == "done" })

	if n := s.Counter(first, "det_errors"); n != 1 {
		t.Errorf("det_errors = %d, want 1 (the cap; the second error is the one that holds)", n)
	}
	if n := s.Gh.Count("PUT /repos/acme/widgets/pulls/7/merge"); n != 2 {
		t.Errorf("the refused merge was sent %d times, want exactly 2", n)
	}
	if n := s.Gh.Count("PUT /repos/acme/widgets/pulls/8/merge"); n != 1 {
		t.Errorf("the second requirement merged %d times, want 1", n)
	}
	var notices int
	Query(t, s.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'hold_notice'`, &notices)
	if notices != 1 {
		t.Errorf("%d hold notices, want exactly one", notices)
	}
	rounds := 0 // the held step stays put: no further merge calls, no further notices
	untilTolerant(s, 5, "five more ticks", func() bool { rounds++; return rounds > 5 })
	if st, _, reason := s.StepPos(first); st != "waiting" || reason != "hold" {
		t.Errorf("first step is %s/%s after more ticks, want waiting/hold", st, reason)
	}
	if n := s.Gh.Count("PUT /repos/acme/widgets/pulls/7/merge"); n != 2 {
		t.Errorf("a held step went on merging: %d calls", n)
	}
}
