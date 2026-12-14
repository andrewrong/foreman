package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const guidanceReason = "workflows permission is granted now (D-436); keep the conditional ci.yml, do not revert it"

// lastCoderContext is the context.md the requirement's latest coder Run received.
func lastCoderContext(t *testing.T, a *app.App, contexts map[string]string) string {
	t.Helper()
	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	return contexts[last]
}

func answerHandoff(t *testing.T, a *app.App, option, by, reason string) {
	t.Helper()
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	if _, err := a.Answer(context.Background(), id, option, by, reason); err != nil {
		t.Fatalf("answer %s %s: %v", id, option, err)
	}
}

// test:blueprint-retry-guidance-reaches-coder (D-439): the --reason of a retry
// answer is the owner's or main window's guidance; the next coder Run's
// context.md carries it in a labelled section that comes before the stale
// "Previous failure" text, so the coder reads it first.
func TestBlueprintRetryGuidanceReachesCoder(t *testing.T) {
	t.Parallel()
	a, _, _, contexts, drive := HandedOffWorld(t, FailStages()[0])

	answerHandoff(t, a, "retry", "main", guidanceReason)
	drive("done")

	md := lastCoderContext(t, a, contexts)
	var guidance string
	for title, body := range Sections(md) {
		if strings.HasPrefix(title, "Guidance") && strings.Contains(title, "owner") && strings.Contains(title, "main window") {
			guidance = body
		}
	}
	if !strings.Contains(guidance, guidanceReason) {
		t.Fatalf("the coder's context has no owner/main-window guidance section carrying the reason:\n%s", md)
	}
	if !strings.Contains(Sections(md)["Previous failure"], "bad Sum") {
		t.Fatalf("the previous failure should still be listed after the guidance:\n%s", md)
	}
	if g, p := strings.Index(md, guidanceReason), strings.Index(md, "## Previous failure"); g < 0 || p < 0 || g > p {
		t.Errorf("the guidance (at %d) must come before the Previous failure section (at %d)", g, p)
	}
}

// test:blueprint-retry-without-reason-adds-no-guidance (D-439): a retry
// answered without a reason (a Telegram tap) adds no guidance section.
func TestBlueprintRetryWithoutReasonAddsNoGuidance(t *testing.T) {
	t.Parallel()
	a, _, _, contexts, drive := HandedOffWorld(t, FailStages()[0])

	answerHandoff(t, a, "retry", "", "")
	drive("done")

	for title := range Sections(lastCoderContext(t, a, contexts)) {
		if strings.HasPrefix(title, "Guidance") {
			t.Errorf("a retry without a reason produced the section %q", title)
		}
	}
}
