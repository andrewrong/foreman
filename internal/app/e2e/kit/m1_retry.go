package kit

import (
	"context"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/app"
)

func OkFiles() map[string]string {
	return map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}
}

// Finish ticks until every requirement is done.
func (s *Scenario) Finish() {
	s.T.Helper()
	s.Until(80, "all steps done", s.AllDone)
}

// Bp is the blueprint machine state of the seeded requirement.
func (s *Scenario) Bp() string {
	s.T.Helper()
	var st string
	Query(s.T, s.App, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = '`+ReqID+`'`, &st)
	return st
}

// UntilTolerant ticks like the daemon does (a handler error comes back from
// Tick, is logged and the next tick goes on) until cond holds.
func (s *Scenario) UntilTolerant(max int, what string, cond func() bool) {
	s.T.Helper()
	for i := 0; i < max && !cond(); i++ {
		s.Clk.Advance(app.DefaultTick)
		if _, err := s.App.Sched.Tick(context.Background()); err != nil {
			s.T.Logf("tick error (the daemon logs it): %v", err)
		}
		s.App.Sched.WaitSessions()
	}
	if !cond() {
		s.T.Fatalf("%s: not reached after %d ticks; bp state %s", what, max, s.Bp())
	}
}

// UntilBp ticks until the machine is in one of the states.
func (s *Scenario) UntilBp(max int, want ...string) {
	s.T.Helper()
	s.UntilTolerant(max, "blueprint state "+strings.Join(want, "/"), func() bool { return slices.Contains(want, s.Bp()) })
}
