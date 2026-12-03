package retry

import (
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// test:usage-limit-waits-without-failing (D-210): a coder session ends on the
// subscription's usage limit (a message with no reset time). Nothing is counted
// against the step and no rescuer starts; no session starts during the pause
// nor during the scarce window after it (the step is P2); once both are over the
// same step is launched again and the requirement finishes.
func TestUsageLimitWaitsWithoutFailing(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, Seed, func(c *app.Config) {
		c.Run = schema.Run{QuotaFallback: schema.Duration(30 * time.Minute), QuotaScarceFor: schema.Duration(time.Hour)}
	})
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		{Finish: &scripted.Finish{Turns: 1, IsError: true, Text: "You've hit your 5-hour limit"}},
	}})
	s.Q.Push("coder", CoderCommits("after the reset", OkFiles()))

	launched := func() int { return s.Q.Launches("coder") }
	for i := 0; i < 12 && !(launched() == 1 && pendingCoder(s)); i++ {
		s.Tick()
	}
	if launched() != 1 || !pendingCoder(s) {
		t.Fatalf("after the usage limit: %d coder launches, runs %+v; want the one Run back to pending", launched(), s.RunsOf("coder"))
	}
	for _, wait := range []time.Duration{10 * time.Minute, 25 * time.Minute, 30 * time.Minute} { // pause (31m), then scarce window
		s.Clk.Advance(wait)
		s.Tick()
		s.Tick()
		if launched() != 1 {
			t.Fatalf("a session started %v after the limit; launches %d, want none until the scarce window is over", wait, launched())
		}
	}
	s.Clk.Advance(30 * time.Minute) // 95 minutes after the hit: pause and scarce window are over
	s.Finish()

	for _, c := range []string{"infra", "bad_result", "silent", "retry"} {
		if n := s.Counter(Step1, c); n != 0 {
			t.Errorf("counter %s = %d, a usage limit must not count against the step", c, n)
		}
	}
	if r := s.RunsOf("rescuer"); len(r) != 0 {
		t.Errorf("rescuer runs %+v, want none", r)
	}
	if coders := s.RunsOf("coder"); len(coders) == 0 || coders[len(coders)-1].Outcome != "ok" {
		t.Errorf("coder runs %+v, want the last one ok", coders)
	}
}

func pendingCoder(s *Scenario) bool {
	runs := s.RunsOf("coder")
	return len(runs) == 1 && runs[0].Status == "pending"
}
