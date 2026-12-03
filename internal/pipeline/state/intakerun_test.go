package state

import "testing"

// TestStartIntakeRunInsertsPendingRun: the intake Run of a draft is a pending
// row of the requirement with the configured model (or the caller's), the
// configured harness and its own directory under the runs dir (D-098).
func TestStartIntakeRunInsertsPendingRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	eng := NewEngine(e.clk, Config{Models: map[string]string{"intake": "sonnet"}, Harness: "claude", RunsDir: "/runs", ConfigRev: 3})
	e.req("R-t-1")
	id, err := eng.StartIntakeRun(e.ctx, e.db, "R-t-1", "")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := eng.StartIntakeRun(e.ctx, e.db, "R-t-1", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if id == id2 {
		t.Fatalf("two intake runs share id %s", id)
	}
	for _, c := range []struct{ id, model string }{{id, "sonnet"}, {id2, "opus"}} {
		var role, status, model, harness, dir, input, started string
		var rev, spec int
		e.read(`SELECT role, status, model, harness, dir, config_rev, spec_version, input, started_at FROM runs WHERE id = ? AND req_id = 'R-t-1' AND step_id IS NULL`,
			[]any{c.id}, &role, &status, &model, &harness, &dir, &rev, &spec, &input, &started)
		if role != "intake" || status != "pending" || model != c.model || harness != "claude" || dir != "/runs/"+c.id || rev != 3 || spec != 1 || input != "[]" || started == "" {
			t.Errorf("run %s = %s %s %s %s %s rev=%d spec=%d input=%s started=%s", c.id, role, status, model, harness, dir, rev, spec, input, started)
		}
	}
}
