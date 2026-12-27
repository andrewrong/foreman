package merge

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// noChange is a repair coder that finds nothing to fix: the head stays.
func noChange() scripted.Script {
	return scripted.Script{NeedFresh: true, Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "nothing to change"}},
	}}
}

// staleWorld fails the first attempt of every head; a rerun concludes retried.
func staleWorld(t *testing.T, retried string) *Scenario {
	s := NewScenario(t)
	s.Gh.Set(func() {
		s.Gh.Now = s.Clk.Now
		s.Gh.RerunLag = 2
		s.Gh.Plan = func(_ string, attempt int) CiOutcome {
			if attempt == 0 {
				return CiOutcome{Conclusion: "failure", Log: ciFailLog}
			}
			if retried == "success" {
				return CiOutcome{Conclusion: retried}
			}
			return CiOutcome{Conclusion: retried, Log: ciFailLog}
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", noChange())
	return s
}

// test:e2e-ci-stale-failure-reruns-unchanged-head (D-646): the repair round
// left the head as it was. Entering ci_wait again reruns the failed jobs once
// and merges on the new result, also while GitHub still lists the old one.
func TestE2eCiStaleFailureRerunsUnchangedHead(t *testing.T) {
	t.Parallel()
	s := staleWorld(t, "success")
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "done" || s.Gh.Reruns() != 1 || len(s.RunsOf("coder")) != 2 {
		t.Fatalf("state %s reruns %d coders %d, want done, 1, 2", s.Bp(), s.Gh.Reruns(), len(s.RunsOf("coder")))
	}
}

// test:e2e-ci-stale-rerun-fails-hands-off (D-646): the rerun fails too: the
// repeat signature hands the requirement off, with no second rerun.
func TestE2eCiStaleRerunFailsHandsOff(t *testing.T) {
	t.Parallel()
	s := staleWorld(t, "failure")
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "handed_off" || s.Gh.Reruns() != 1 {
		t.Fatalf("state %s reruns %d, want handed_off and 1", s.Bp(), s.Gh.Reruns())
	}
}

// test:e2e-ci-stale-handed-off-retry-reruns (D-646): a requirement handed off
// by the old rule (no rerun spent, nothing new stored) is retried on the same
// head: the coder runs, then CI is rerun once and the requirement merges.
func TestE2eCiStaleHandedOffRetryReruns(t *testing.T) {
	t.Parallel()
	s := staleWorld(t, "success")
	s.Gh.Set(func() { s.Gh.HideTimes = true }) // nothing to judge by: the old behaviour
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "handed_off" || s.Gh.Reruns() != 0 {
		t.Fatalf("setup: state %s reruns %d, want handed_off and 0", s.Bp(), s.Gh.Reruns())
	}
	s.Gh.Set(func() { s.Gh.HideTimes = false })
	s.Q.Push("coder", noChange())
	TapHandoff(t, s.App, "retry")
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "done" || s.Gh.Reruns() != 1 || len(s.RunsOf("coder")) != 3 {
		t.Fatalf("state %s reruns %d coders %d, want done, 1, 3", s.Bp(), s.Gh.Reruns(), len(s.RunsOf("coder")))
	}
}
