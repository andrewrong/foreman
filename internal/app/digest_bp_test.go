package app

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// A blueprint requirement has no steps: the digest shows it by bp.state
// (D-254), not as "planning", and hides done ones.
func TestDigestShowsBlueprintPhase(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t, "")
	for id, bp := range map[string]string{"R-demo-1": "coding", "R-demo-2": "handed_off", "R-demo-3": "done"} {
		r.req(id, func(q *model.Requirement) { q.Flow = model.FlowBlueprint })
		r.exec(`UPDATE requirements SET bp = json_object('state', ?) WHERE id = ?`, bp, id)
	}
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	line := func(id string) string {
		for _, l := range strings.Split(text, "\n") {
			if strings.Contains(l, id) {
				return l
			}
		}
		return ""
	}
	if l := line("R-demo-1"); !strings.Contains(l, "编码中") {
		t.Errorf("coding requirement line %q in:\n%s", l, text)
	}
	if l := line("R-demo-2"); !strings.Contains(l, "已移交") {
		t.Errorf("handed_off requirement line %q in:\n%s", l, text)
	}
	if l := line("R-demo-3"); l != "" {
		t.Errorf("done requirement listed: %q", l)
	}
	if strings.Contains(text, "规划中") {
		t.Errorf("a blueprint requirement shows as planning:\n%s", text)
	}
}
