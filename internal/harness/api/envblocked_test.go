package api

import (
	"fmt"
	"testing"
)

// D-223 2: a coder says env_blocked with the failing command in its note; the
// role's commits are then not required, and no other role may use the status.
func TestResultEnvBlockedStatusAccepted(t *testing.T) {
	const body = `{"schema_version":1,"run_id":"R/S1/r1","role":"%s","status":"env_blocked"%s}`
	mk := func(role, extra string) []byte {
		return []byte(fmt.Sprintf(body, role, extra))
	}
	r, err := ValidateResult(mk("coder", `,"note":"go test: fork/exec git: operation not permitted"`), ctxFor("R/S1/r1", RoleCoder))
	if err != nil || r.Status != "env_blocked" || r.Note == "" {
		t.Fatalf("coder env_blocked: %+v, %v", r, err)
	}
	wantProblem(t, string(mk("coder", "")), ctxFor("R/S1/r1", RoleCoder), "note")
	wantProblem(t, string(mk("reviewer", `,"note":"n"`)), ctxFor("R/S1/r1", RoleReviewer), "coder only")
}
