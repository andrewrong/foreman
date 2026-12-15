package merge

import (
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:e2e-base-red-no-round (D-449): the requirement's CI job also fails on the
// default branch, whose latest push run is red. The failure is the base's, not the
// requirement's: the requirement waits (waiting/base_red), no coder session starts
// and no repair round or extra round is spent. Once the base is green again the
// failed jobs are rerun once, pass, and the requirement merges.
func TestE2eBaseRedNoRound(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	const baseSHA = "ba5e000000000000000000000000000000000000"
	baseRed := true
	ownHead := "" // the requirement's head; the base-fix requirement's PR (D-371) passes
	s.Gh.Set(func() {
		s.Gh.BaseRuns = []ops.Run{{ID: 7, Status: "completed", Conclusion: "failure", Event: "push", HeadBranch: "main", HeadSHA: baseSHA}}
		s.Gh.Heads[baseSHA] = &CiHead{Fixed: true}
		s.Gh.Plan = func(head string, attempt int) CiOutcome {
			if head != baseSHA && ownHead == "" {
				ownHead = head
			}
			switch {
			case head != baseSHA && head != ownHead:
				return CiOutcome{Conclusion: "success"}
			case head == baseSHA && baseRed:
				return CiOutcome{Conclusion: "failure", Log: ciFailLog}
			case head == baseSHA, attempt >= 2:
				return CiOutcome{Conclusion: "success"}
			}
			return CiOutcome{Conclusion: "failure", Log: ciFailLog} // the head: the base's failure, until the rerun after green
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.UntilBp(200, "waiting", "done", "handed_off")
	// the base-fix requirement (D-371) has coder runs of its own
	coderRuns := func() int {
		var n int
		Query(t, s.App, `SELECT count(*) FROM runs WHERE role = 'coder' AND req_id = '`+ReqID+`'`, &n)
		return n
	}
	var reason, resume string
	var rounds, extra int
	query := func() {
		Query(t, s.App, `SELECT COALESCE(json_extract(bp, '$.reason'), ''), COALESCE(json_extract(bp, '$.resume_stage'), ''),
			COALESCE(json_extract(bp, '$.repair_rounds'), 0), COALESCE(json_extract(bp, '$.counters.ci_extra_round'), 0)
			FROM requirements WHERE id = '`+ReqID+`'`, &reason, &resume, &rounds, &extra)
	}
	query()
	if s.Bp() != "waiting" || reason != "base_red" || resume != "ci_wait" {
		t.Fatalf("state %s reason %q resume %q, want waiting/base_red/ci_wait", s.Bp(), reason, resume)
	}
	if rounds != 0 || extra != 0 || coderRuns() != 1 {
		t.Fatalf("repair_rounds %d ci_extra_round %d coder runs %d: a red base must not reach the coder", rounds, extra, coderRuns())
	}
	// Still red after the wait bound: it waits again (a second wait), still no coder.
	var waits int
	s.Until(300, "a second base_red wait", func() bool {
		Query(t, s.App, `SELECT COALESCE(json_extract(bp, '$.counters.base_red_waits'), 0) FROM requirements WHERE id = '`+ReqID+`'`, &waits)
		return waits >= 2
	})
	query()
	if rounds != 0 || extra != 0 || coderRuns() != 1 {
		t.Fatalf("rounds %d extra %d coder runs %d after a second wait", rounds, extra, coderRuns())
	}
	s.Gh.Set(func() {
		baseRed = false
		s.Gh.BaseRuns = []ops.Run{{ID: 8, Status: "completed", Conclusion: "success", Event: "push", HeadBranch: "main", HeadSHA: baseSHA}}
	})
	s.UntilBp(300, "done", "handed_off")
	if s.Bp() != "done" {
		t.Fatalf("state %s, want done once the base is green", s.Bp())
	}
	if n := coderRuns(); n != 1 {
		t.Errorf("%d coder runs, want 1: the base's failure must never reach the coder", n)
	}
}
