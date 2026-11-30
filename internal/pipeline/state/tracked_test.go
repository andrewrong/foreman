package state

import (
	"strings"
	"testing"
)

func TestAddTrackedRequirementNumbersPerProject(t *testing.T) {
	e := newEnv(t)
	e.req("R-other-7")
	e.req("R-fore-man-3") // project "fore-man": its number must not count for "fore"
	got := make([]string, 0, 2)
	for _, title := range []string{"  first   task ", "second task"} {
		id, err := AddTrackedRequirement(e.ctx, e.db, "fore", title)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if got[0] != "R-fore-1" || got[1] != "R-fore-2" {
		t.Fatalf("ids = %v, want R-fore-1 and R-fore-2", got)
	}
	var title, status, hold string
	var steps int
	e.read(`SELECT json_extract(spec, '$.title'), status, hold FROM requirements WHERE id = ?`, []any{"R-fore-1"}, &title, &status, &hold)
	e.read(`SELECT COUNT(*) FROM steps WHERE req_id = ?`, []any{"R-fore-1"}, &steps)
	if title != "first task" || status != "submitted" || hold != "none" || steps != 0 {
		t.Fatalf("stored title %q status %q hold %q steps %d", title, status, hold, steps)
	}
	if _, err := AddTrackedRequirement(e.ctx, e.db, "fore", strings.Repeat("x", 81)); err == nil {
		t.Fatal("a title over 80 characters was accepted")
	}
	if _, err := AddTrackedRequirement(e.ctx, e.db, "fore", "   "); err == nil {
		t.Fatal("an empty title was accepted")
	}
}
