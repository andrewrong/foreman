package state

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:first-ci-result-persisted
// The first CI verdict of the pull request (D-194 2) is written in the transition that handles it and a later round does
// not change it; an l1_fail without CI says nothing.
func TestFirstCiResultPersisted(t *testing.T) {
	ci := true
	cases := []struct {
		name string
		evs  []Event
		want string
	}{
		{"fail then pass stays fail", []Event{
			{Name: "l1_fail", FailingTests: []string{"x"}, LogTail: "boom", CI: ci}, {Name: "l1_pass", SingleStep: "one", Head: "h1", CI: ci}}, "fail"},
		{"pass first", []Event{{Name: "l1_pass", SingleStep: "one", Head: "h1", CI: ci}}, "pass"},
		{"failure without CI is skipped", []Event{
			{Name: "l1_fail", FailingTests: []string{"x"}, LogTail: "conflict"}, {Name: "l1_pass", SingleStep: "one", Head: "h1", CI: ci}}, "pass"},
		{"no verdict", nil, ""},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			req := fmt.Sprintf("R-t-9%d", i)
			e.req(req)
			e.exec(`INSERT INTO pull_requests (req_id, head_branch) VALUES (?, 'b')`, req)
			integ := e.step(req, model.StepIntegrate, model.StateWaiting, model.StageCheck, func(s *model.Step) { s.Reason = "ci" })
			for _, ev := range tc.evs {
				e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'ci' WHERE id = ?`, integ)
				e.transition(integ, ev)
			}
			var got sql.NullString
			e.read(`SELECT first_ci FROM pull_requests WHERE req_id = ?`, []any{req}, &got)
			if got.String != tc.want {
				t.Errorf("first_ci = %q, want %q", got.String, tc.want)
			}
		})
	}
}
