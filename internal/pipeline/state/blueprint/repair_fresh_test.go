package blueprint

import (
	"errors"
	"slices"
	"testing"
)

// test:repair-round-fresh-session (D-301): every repair round, whatever started
// it, runs in a new coder session; the previous session is never resumed.
func TestRepairRoundFreshSession(t *testing.T) {
	causes := map[string]func(r *run){
		"check_fail": func(r *run) { r.toChecking(); r.do("check_fail", sig("a")) },
		"ci_fail": func(r *run) {
			r.toChecking()
			r.do("check_pass")
			r.do("review_approve")
			r.do("ci_fail", sig("a"))
		},
		"merge_conflict": func(r *run) {
			r.toChecking()
			r.do("check_pass")
			r.do("review_approve")
			r.do("ci_pass")
			r.do("merge_conflict", sig("a"))
		},
	}
	for name, cause := range causes {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			cause(r)
			r.want(Queued)
			if _, err := Decide(r.m, r.event("dispatch", func(e *Event) { e.SessionID = "s1" })); !errors.Is(err, ErrInvalid) {
				t.Fatalf("round 1 reusing the first session id: %v", err)
			}
			out := r.dispatch()
			if out.Mode != "repair" || out.Session == "s1" || !slices.Equal(r.m.SessionIDs, []string{"s1", out.Session}) {
				t.Fatalf("round 1 must be a fresh session: %+v ids %v", out, r.m.SessionIDs)
			}
			if r.m.RepairKind != name || !r.m.FreshRepair {
				t.Fatalf("repair kind %q fresh %v, want %q true", r.m.RepairKind, r.m.FreshRepair, name)
			}
			// a max_turns continue inside the round resumes that session and is no longer a repair start
			r.do("max_turns", func(e *Event) { e.Turns = 60 })
			if out := r.dispatch(); out.Mode != "continue" || r.m.FreshRepair {
				t.Fatalf("continue after the repair start: mode %q fresh %v", out.Mode, r.m.FreshRepair)
			}
		})
	}
}
