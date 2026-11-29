package api

import (
	"strings"
	"testing"
	"unicode/utf8"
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

// D-107: text limits count characters, not bytes: a Chinese finding of 250
// characters (750 bytes) is within problem's 300; 301 characters is not.
// Counting bytes rejected two optdesk reviews for findings of about 120
// Chinese characters.
func TestResultTextCutToLimit(t *testing.T) {
	rctx := ctxFor("R-foreman-12/S2/r2", RoleReviewer)
	ok := strings.Replace(reviewerChanges, `"problem":"p","close_when":"c"`,
		`"problem":"`+strings.Repeat("删", 250)+`","close_when":"`+strings.Repeat("测", 200)+`"`, 1)
	if _, err := ValidateResult([]byte(ok), rctx); err != nil {
		t.Fatalf("250/200 Chinese characters rejected: %v", err)
	}
	// D-107: over the limit is cut, not rejected.
	long := strings.Replace(reviewerChanges, `"problem":"p"`, `"problem":"`+strings.Repeat("删", 301)+`"`, 1)
	res, err := ValidateResult([]byte(long), rctx)
	if err != nil {
		t.Fatalf("an overlong problem is rejected: %v", err)
	}
	got := (*res.Findings)[0].Problem
	if n := utf8.RuneCountInString(got); n != 300 || !strings.HasSuffix(got, "…") {
		t.Errorf("problem cut to %d characters (%q...), want 300 ending in …", n, got[:12])
	}
	if len(res.Truncated) != 1 || res.Truncated[0] != "finding 0 problem 301→300" {
		t.Errorf("truncation record %q", res.Truncated)
	}
}

// D-109: a non-blocking severity word other than "minor" is accepted as
// minor (a review was rejected for "info"); an unknown word is still bad.
func TestResultSeverityNormalized(t *testing.T) {
	rctx := ctxFor("R-foreman-12/S2/r2", RoleReviewer)
	info := strings.Replace(reviewerChanges, `"severity":"blocking"`, `"severity":"info"`, 1)
	res, err := ValidateResult([]byte(info), rctx)
	if err != nil {
		t.Fatalf("severity info rejected: %v", err)
	}
	if got := (*res.Findings)[0].Severity; got != "minor" || len(res.Truncated) != 1 {
		t.Errorf("severity %q, record %q; want minor and one record", got, res.Truncated)
	}
	wantProblem(t, strings.Replace(reviewerChanges, `"severity":"blocking"`, `"severity":"urgent"`, 1), rctx, "must be blocking or minor")
}
