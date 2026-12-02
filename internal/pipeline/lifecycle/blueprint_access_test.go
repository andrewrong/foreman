package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// A coder's access request puts the requirement to waiting(access) with an
// open ask; the owner's answer moves it at once (grant: the same session
// continues, deny: the denial is injected) instead of waiting for the
// deadline (D-230, B15, B16).
func TestBlueprintAccessAnswerTakesEffect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct{ answer, next string }{{"grant", "continue"}, {"deny", ""}} {
		e := newBPEnv(t)
		e.req("R-p-3", "")
		e.toCoding("R-p-3")
		if _, err := e.bp.Apply(ctx, "R-p-3", blueprint.Event{Name: "access_request", Detail: "read ~/.config/tool"}); err != nil {
			t.Fatal(err)
		}
		if m := e.machine("R-p-3"); m.State != blueprint.Waiting || m.Reason != "access" || !m.OpenAsk {
			t.Fatalf("after the request: %+v", m)
		}
		var id, what, opts string
		e.scan(`SELECT id, what, options FROM asks WHERE req_id = 'R-p-3' AND status = 'open'`, &id, &what, &opts)
		for _, want := range []string{"访问", "read ~/.config/tool", "1/5"} {
			if !strings.Contains(what, want) {
				t.Errorf("access ask %q lacks %q", what, want)
			}
		}
		if err := e.bp.OwnerAnswer(ctx, "R-p-3", id, tc.answer); err != nil {
			t.Fatalf("%s: %v", tc.answer, err)
		}
		m := e.machine("R-p-3")
		if m.State != blueprint.Queued || m.OpenAsk {
			t.Fatalf("after %s: %+v", tc.answer, m)
		}
		if tc.next != "" && m.NextSession != tc.next {
			t.Errorf("after %s next session %q, want %q", tc.answer, m.NextSession, tc.next)
		}
	}
}
