package toolver

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// handFiled submits a requirement the way an owner would: another title, and
// mise.toml named in spec.current. It returns the id.
func (e *planEnv) handFiled(p, title string, current ...string) string {
	e.t.Helper()
	diffs, err := Compare([]byte(e.mise[p]), map[string]string{"go": "1.27.2"})
	if err != nil {
		e.t.Fatal(err)
	}
	d := NewDraft(diffs)
	d.Spec.Title = title
	d.Spec.Current = nil
	for _, m := range current {
		d.Spec.Current = append(d.Spec.Current, model.Ref{Module: m})
	}
	id, problems, err := e.submit(p, d)
	if err != nil || len(problems) != 0 {
		e.t.Fatal(err, problems)
	}
	return id
}

func (e *planEnv) exec(q string, args ...any) {
	e.t.Helper()
	err := e.work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *planEnv) filedCount(p string) int {
	e.t.Helper()
	fs, err := e.store.filings(context.Background(), p)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(fs)
}

// test:toolver-foreign-requirement-blocks (D-537): an unfinished requirement
// the owner filed by hand that names mise.toml in spec.current (whatever its
// title) counts as the project's open tool requirement, in every state before
// it is merged or dropped: nothing is filed next to it and it is not one of the
// planner's own attempts (no filing is recorded, so the refile limit and the
// note are untouched). Once it is merged or dropped and the project is still
// behind, the next run files one. A requirement that does not name mise.toml
// does not block.
func TestToolverForeignRequirementBlocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		prep func(e *planEnv, id string)
	}{
		{"coding", func(*planEnv, string) {}},
		{"awaiting merge", func(e *planEnv, id string) {
			e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES (?, 1, ?, 'open')`, id, "foreman/"+id)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPlanEnv(t, "p")
			e.mise["p"] = miseWith(`go = "1.20"`)
			id := e.handFiled("p", "Go 升级到 1.27.5（安全修复）", "go.mod", "mise.toml")
			tc.prep(e, id)
			e.assertBlockedThenFiledOnce(t, id)
		})
	}
	t.Run("merged", func(t *testing.T) {
		e := newPlanEnv(t, "p")
		e.mise["p"] = miseWith(`go = "1.20"`)
		id := e.handFiled("p", "Go 升级到 1.27.5", "mise.toml")
		e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES (?, 1, ?, 'merged')`, id, "foreman/"+id)
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		if got := e.reqs("p"); len(got) != 2 {
			t.Fatalf("a merged hand-filed requirement still blocks: %v", got)
		}
	})
	t.Run("does not name mise.toml", func(t *testing.T) {
		e := newPlanEnv(t, "p")
		e.mise["p"] = miseWith(`go = "1.20"`)
		e.handFiled("p", "Rename a helper", "go.mod")
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		if got := e.reqs("p"); len(got) != 2 {
			t.Fatalf("an unrelated requirement blocks the tool requirement: %v", got)
		}
	})
}

// assertBlockedThenFiledOnce runs the planner over two days several times with
// the hand-filed requirement id still open, then ends it and runs once more.
func (e *planEnv) assertBlockedThenFiledOnce(t *testing.T, id string) {
	t.Helper()
	for range 3 {
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(48 * time.Hour)
	}
	if got := e.reqs("p"); len(got) != 1 {
		t.Fatalf("a second requirement was filed next to the hand-filed one: %v", got)
	}
	if n := e.filedCount("p"); n != 0 {
		t.Fatalf("the foreign requirement was recorded as %d of the planner's own filings", n)
	}
	if len(e.notes) != 0 {
		t.Fatalf("notes %v", e.notes)
	}
	e.exec(`UPDATE requirements SET dropped_reason = 'done' WHERE id = ?`, id)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if got := e.reqs("p"); len(got) != 2 || e.filedCount("p") != 1 {
		t.Fatalf("after it ended the difference is not filed once: reqs %v filings %d", got, e.filedCount("p"))
	}
}
