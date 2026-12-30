package integrate

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:pr-body-must-match, stage side (D-101): the appended text reaches the
// pull request; a body that misses pr.body_must_match opens no pull request
// and ends in l1_fail carrying the reason.
func TestPrBodyMustMatchGatesPRCreate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	must := []string{`^Contracts: unchanged$`}

	req := w.req(false, 0)
	req.Body, req.BodyMustMatch = JoinBody("Add b.", ""), must
	res, err := Run(ctx, w.env, req)
	if err != nil || res.Event == nil || res.Event.Name != model.EventL1Fail || res.PR != 0 {
		t.Fatalf("a body missing the line must fail the attempt: %+v err %v", res, err)
	}
	if !strings.Contains(res.Event.LogTail, "Contracts: unchanged") || res.Event.Head != w.headSHA {
		t.Errorf("the reason and head must be recorded: %+v", res.Event)
	}
	for _, r := range w.gh.requests {
		if r == "POST /repos/acme/widgets/pulls" {
			t.Fatal("a pull request was opened although the body does not match")
		}
	}

	req.Body = JoinBody("Add b.", "Contracts: unchanged")
	res, err = Run(ctx, w.env, req)
	if err != nil || res.Event != nil || res.PR != 7 {
		t.Fatalf("a matching body opens the PR: %+v err %v", res, err)
	}
	if w.gh.createdBody != "Add b.\n\nContracts: unchanged\n" {
		t.Errorf("PR body sent to the forge = %q", w.gh.createdBody)
	}
}

// test:pr-body-must-match (D-100 ③): the body is checked against the
// project's regex list before the pull request is opened; a miss names the
// pattern, and the line the integrate review gives (pr_body_extra) is what
// makes the body pass.
func TestPrBodyMustMatch(t *testing.T) {
	t.Parallel()
	must := []string{`^Contracts: (unchanged|\S+ r\d+->r\d+)$`, `(?i)^closes #\d+$`}
	goal := "Add the quote cache."
	probs, err := BodyProblems(goal, must)
	if err != nil || len(probs) != 2 {
		t.Fatalf("a bare goal matches neither pattern: %q, %v", probs, err)
	}
	if !strings.Contains(probs[0], "Contracts") {
		t.Errorf("the reason must name the pattern: %q", probs[0])
	}

	body := JoinBody(goal, "Contracts: unchanged\r\nCloses #12")
	if probs, err = BodyProblems(body, must); err != nil || len(probs) != 0 {
		t.Errorf("body %q with the extra lines: %q, %v", body, probs, err)
	}
	// Anchors work per line, not per body.
	if probs, _ = BodyProblems("Contracts: unchanged and more\nCloses #1", must); len(probs) != 1 {
		t.Errorf("a line with trailing text must not match ^...$: %q", probs)
	}
	if got := JoinBody(goal, "  \n"); got != goal {
		t.Errorf("an empty extra leaves the body alone: %q", got)
	}
	if _, err = BodyProblems(goal, []string{"("}); err == nil {
		t.Error("an invalid pattern must be an error")
	}
	if probs, err = BodyProblems("anything", nil); err != nil || len(probs) != 0 {
		t.Errorf("no patterns, no problems: %q, %v", probs, err)
	}
}
