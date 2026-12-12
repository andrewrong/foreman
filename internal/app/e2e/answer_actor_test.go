package e2e

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:answer-by-window-is-attributed (D-387): an ask answered by a window in
// the owner's name leaves an owner_actions row naming the actor, the ask, the
// option and the reason; the owner's own answer leaves none.
func TestAnswerByWindowIsAttributed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, by, reason string }{
		{"window", "owner-main", "the same digest again"},
		{"owner", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a, _, step := retryWorld(t)
			step("handed_off", 200)
			var id, rows string
			Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
			if _, err := a.Answer(context.Background(), id, "drop", c.by, c.reason); err != nil {
				t.Fatal(err)
			}
			Query(t, a, `SELECT COALESCE(group_concat(detail, '|'), '') FROM owner_actions WHERE req_id = 'R-m1'`, &rows)
			if c.by == "" {
				if rows != "" {
					t.Errorf("owner's own answer left owner_actions %q", rows)
				}
				return
			}
			for _, want := range []string{c.by, id, "drop", c.reason} {
				if !strings.Contains(rows, want) {
					t.Errorf("owner_actions %q lacks %q", rows, want)
				}
			}
		})
	}
}
