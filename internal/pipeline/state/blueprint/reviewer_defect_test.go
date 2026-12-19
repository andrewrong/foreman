package blueprint

import (
	"slices"
	"testing"
)

// TestBlueprintReviewerForemanDefectRow (D-534): a reviewer result that carries
// foreman_defect has its own row in reviewing, like the coder's B33: the run
// hands off as the session's foreman defect (a foreman fault, D-368), not as an
// "unexpected" event. No finding is written: no coder session follows a
// reviewer hand-off, so nothing would read it.
func TestBlueprintReviewerForemanDefectRow(t *testing.T) {
	r := inReview(t)
	r.do("foreman_defect", detail("cannot render the page"))
	r.want(HandedOff)
	if r.last.RowID != "B37" {
		t.Fatalf("row %s, want B37 (the table had none; bpexec turned it into unexpected, B35)", r.last.RowID)
	}
	if !slices.Equal(r.last.Effects, []string{"notify_handoff"}) {
		t.Errorf("effects %v, want [notify_handoff]", r.last.Effects)
	}
	if r.m.Fault == "" {
		t.Error("a reviewer's foreman defect is a foreman fault (D-368)")
	}
}
