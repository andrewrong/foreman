package api

import (
	"strings"
	"testing"
)

// D-138 2: a coder or reviewer result may carry foreman_defect; the role's
// usual required fields are then waived.
func TestForemanDefectResultValidated(t *testing.T) {
	const defect = `"foreman_defect":{"reason":"CI reads a PR body line foreman does not write","evidence":"log: missing line","workaround":"put it in the commit message"}`
	t.Run("coder without commits", func(t *testing.T) {
		r, err := ValidateResult([]byte(`{"schema_version":1,"run_id":"R/S1/r1","role":"coder","status":"spec_conflict",`+defect+`}`), ctxFor("R/S1/r1", RoleCoder))
		if err != nil {
			t.Fatal(err)
		}
		if r.ForemanDefect == nil || r.ForemanDefect.Workaround == "" {
			t.Errorf("foreman_defect = %+v", r.ForemanDefect)
		}
	})
	t.Run("reviewer without verdict", func(t *testing.T) {
		if _, err := ValidateResult([]byte(`{"schema_version":1,"run_id":"R/S1/r2","role":"reviewer","status":"ok",`+defect+`}`), ctxFor("R/S1/r2", RoleReviewer)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("without it the role's fields are still required", func(t *testing.T) {
		wantProblem(t, `{"schema_version":1,"run_id":"R/S1/r1","role":"coder","status":"ok"}`, ctxFor("R/S1/r1", RoleCoder), "commits")
	})
	t.Run("reason and evidence are required", func(t *testing.T) {
		wantProblem(t, `{"schema_version":1,"run_id":"R/S1/r1","role":"coder","status":"ok","foreman_defect":{"reason":"r"}}`, ctxFor("R/S1/r1", RoleCoder), "evidence")
	})
	t.Run("evidence written as a list of lines is joined", func(t *testing.T) {
		r, err := ValidateResult([]byte(`{"schema_version":1,"run_id":"R/S1/r1","role":"coder","status":"spec_conflict","foreman_defect":{"reason":"r","evidence":["ci: line 1","ci: line 2"]}}`), ctxFor("R/S1/r1", RoleCoder))
		if err != nil {
			t.Fatal(err)
		}
		if r.ForemanDefect.Evidence != "ci: line 1\nci: line 2" {
			t.Errorf("evidence = %q", r.ForemanDefect.Evidence)
		}
	})
	t.Run("a workaround is optional and long text is cut", func(t *testing.T) {
		long := strings.Repeat("x", 900)
		r, err := ValidateResult([]byte(`{"schema_version":1,"run_id":"R/S1/r1","role":"coder","status":"ok","foreman_defect":{"reason":"`+long+`","evidence":"`+long+`"}}`), ctxFor("R/S1/r1", RoleCoder))
		if err != nil {
			t.Fatal(err)
		}
		if n := len([]rune(r.ForemanDefect.Reason)); n != maxDefectReason {
			t.Errorf("reason has %d characters, want %d", n, maxDefectReason)
		}
		if n := len([]rune(r.ForemanDefect.Evidence)); n != maxDefectEvidence {
			t.Errorf("evidence has %d characters, want %d", n, maxDefectEvidence)
		}
	})
	t.Run("other roles may not report it", func(t *testing.T) {
		wantProblem(t, `{"schema_version":1,"run_id":"R/p1","role":"planner","status":"ok",`+defect+`}`, ResultContext{RunID: "R/p1", Role: RolePlanner}, "coder or reviewer")
		// the retired rescuer role (D-270) is no exception
		wantProblem(t, `{"schema_version":1,"run_id":"R/r3","role":"rescuer","status":"ok","decision":"foreman_defect",`+defect+`}`, ResultContext{RunID: "R/r3", Role: Role("rescuer")}, "coder or reviewer")
	})
}
