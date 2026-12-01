package state

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:req-priority-refuses-finished-requirement (D-187): `foreman req
// priority` changes an unfinished requirement and returns its previous value;
// a merged or dropped requirement, an unknown one and an illegal value are
// refused with a Chinese reason, and the stored priority stays as it was.
func TestReqPriorityRefusesFinishedRequirement(t *testing.T) {
	e := newEnv(t)
	e.req("R-p-1")
	e.req("R-p-2")
	e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-p-2', 1, 'b', 'h', 'merged')`)
	e.req("R-p-3")
	e.exec(`UPDATE requirements SET dropped_reason = 'x' WHERE id = 'R-p-3'`)

	prev, err := e.eng.SetPriority(e.ctx, e.db, "R-p-1", "P0")
	if err != nil || prev != string(model.P2) {
		t.Fatalf("SetPriority on an open requirement = %q, %v, want P2 and no error", prev, err)
	}
	cases := []struct{ id, prio, want string }{
		{"R-p-2", "P0", "已结束"}, // merged
		{"R-p-3", "P0", "已结束"}, // dropped
		{"R-p-9", "P0", "不存在"},
		{"R-p-1", "P9", "不合法"},
	}
	for _, c := range cases {
		if _, err := e.eng.SetPriority(e.ctx, e.db, c.id, c.prio); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("SetPriority(%s, %s) = %v, want an error mentioning %q", c.id, c.prio, err, c.want)
		}
	}
	for id, want := range map[string]string{"R-p-1": "P0", "R-p-2": "P2", "R-p-3": "P2"} {
		var got string
		e.read(`SELECT priority FROM requirements WHERE id = ?`, []any{id}, &got)
		if got != want {
			t.Errorf("%s priority = %s, want %s", id, got, want)
		}
	}
}
