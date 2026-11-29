package api

import (
	"strings"
	"testing"
)

// pr_body_extra (D-100 ③) is optional, reviewer-only plain text of bounded size.
func TestResultPRBodyExtra(t *testing.T) {
	rctx := ctxFor("R-foreman-12/S2/r2", RoleReviewer)
	with := strings.Replace(reviewerChanges, `"verdict":"changes"`, `"verdict":"changes","pr_body_extra":"Contracts: unchanged\nCloses #4"`, 1)
	res, err := ValidateResult([]byte(with), rctx)
	if err != nil || res.PRBodyExtra != "Contracts: unchanged\nCloses #4" {
		t.Fatalf("reviewer with pr_body_extra: %+v, %v", res, err)
	}
	wantProblem(t, strings.Replace(coderOK, `"status":"ok"`, `"status":"ok","pr_body_extra":"x"`, 1), ctxFor("R-foreman-12/S2/r1", RoleCoder), "only be written by a reviewer")
	wantProblem(t, strings.Replace(with, `Contracts: unchanged\n`, `a\u0007b\n`, 1), rctx, "plain text")
	wantProblem(t, strings.Replace(with, `Contracts: unchanged`, strings.Repeat("x", MaxPRBodyExtra+1), 1), rctx, "longer than")
}
