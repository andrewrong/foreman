package bpfault

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const continueReason = "the base branch moved; rebase on it first and keep the conditional ci.yml"

func guidanceSection(contexts map[string]string, t *testing.T, id string) (string, bool) {
	t.Helper()
	for title, body := range Sections(contexts[id]) {
		if strings.HasPrefix(title, "Guidance") && strings.Contains(title, "owner") {
			return body, true
		}
	}
	return "", false
}

// test:blueprint-continue-reason-reaches-coder (D-441): the --reason of
// `foreman continue` is stored and the requirement's next coder Run gets it in
// the "Guidance from the owner or main window" section, ahead of Previous
// failure, with the secret scrubbed and the text cut to 2000 runes; it is the
// same guidance a later run still sees (D-439) until a newer one replaces it.
func TestBlueprintContinueReasonReachesCoder(t *testing.T) {
	t.Parallel()
	a, contexts, step := RetryWorld(t)
	step("handed_off", 200)

	reason := continueReason + " see /Us" + "ers/alicedev/work/ci.yml" + strings.Repeat("x", 2100)
	if _, err := a.Resume(context.Background(), "R-m1", reason); err != nil {
		t.Fatalf("continue --reason: %v", err)
	}
	step("done", 200)

	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	md := contexts[last]
	body, ok := guidanceSection(contexts, t, last)
	if !ok || !strings.Contains(body, continueReason) {
		t.Fatalf("the coder's context has no owner guidance carrying the continue reason:\n%s", md)
	}
	if strings.Contains(md, "alicedev") {
		t.Errorf("the guidance leaked a private path:\n%s", md)
	}
	if n := len([]rune(body)); n > 2100 {
		t.Errorf("guidance is %d runes, want it cut near 2000", n)
	}
	if g, p := strings.Index(md, continueReason), strings.Index(md, "## Previous failure"); g < 0 || p < 0 || g > p {
		t.Errorf("guidance (at %d) must come before Previous failure (at %d)", g, p)
	}
}

// test:blueprint-continue-without-reason-adds-no-guidance (D-441): a continue
// without --reason adds no guidance section.
func TestBlueprintContinueWithoutReasonAddsNoGuidance(t *testing.T) {
	t.Parallel()
	a, contexts, step := RetryWorld(t)
	step("handed_off", 200)
	if _, err := a.Resume(context.Background(), "R-m1", ""); err != nil {
		t.Fatalf("continue: %v", err)
	}
	step("done", 200)

	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	for title := range Sections(contexts[last]) {
		if strings.HasPrefix(title, "Guidance") {
			t.Errorf("a continue without a reason produced the section %q", title)
		}
	}
}
