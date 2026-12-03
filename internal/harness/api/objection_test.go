package api

import (
	"fmt"
	"testing"
)

// test:coder-objection-status-accepted (D-249): a coder says objection with the
// reason in its note and no commits; no other role may use the status.
func TestCoderObjectionStatusAccepted(t *testing.T) {
	const body = `{"schema_version":1,"run_id":"R/S1/r1","role":"%s","status":"objection"%s}`
	mk := func(role, extra string) string { return fmt.Sprintf(body, role, extra) }
	r, err := ValidateResult([]byte(mk("coder", `,"note":"TestSum expects 4 for Sum(1, 2)"`)), ctxFor("R/S1/r1", RoleCoder))
	if err != nil || r.Status != "objection" || r.Note == "" {
		t.Fatalf("coder objection: %+v, %v", r, err)
	}
	wantProblem(t, mk("coder", ""), ctxFor("R/S1/r1", RoleCoder), "note")
	wantProblem(t, mk("reviewer", `,"note":"n"`), ctxFor("R/S1/r1", RoleReviewer), "coder only")
	wantProblem(t, mk("author", `,"note":"n"`), ctxFor("R/S1/r1", RoleAuthor), "coder only")
}
