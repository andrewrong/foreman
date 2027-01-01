package sched

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-160 2: when the requirement was already refused by privguard for the same
// file and rule, the coder's next context restates it; a first refusal and a
// refusal of another file carry no restatement.
func TestPrivacyRepeatRestatedToCoder(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	e.s.d.Workspace = noDiff{}
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-2", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-2/S1", ReqID: "R-p-2", Type: "build", Goal: "g", State: "running", Stage: "code"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	n := 0
	addFinding := func(status, tail string) {
		t.Helper()
		n++
		err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO findings (id, req_id, kind, scope, severity, failing_tests, log_tail, problem, close_when, status, round)
				VALUES (?, 'R-p-2', 'check', 'R-p-2/S1', 'blocking', '["privguard"]', ?, 'check failed: privguard', 'the failing checks pass', ?, ?)`,
				"F"+string(rune('0'+n)), tail, status, n)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	repeats := func() []string {
		t.Helper()
		st, err := e.s.loadStep(ctx, "R-p-2/S1")
		if err != nil {
			t.Fatal(err)
		}
		rq, err := e.s.loadReq(ctx, "R-p-2")
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.s.contextInput(ctx, st, rq, RoleCoder)
		if err != nil {
			t.Fatal(err)
		}
		if b.LastFailure == nil {
			t.Fatal("no last failure")
		}
		return b.LastFailure.Repeats
	}
	head := "step refused by privguard: remove it\n"
	addFinding("open", head+"fixtures/m.json@aaaa1111:4: email [P2]")
	if got := repeats(); len(got) != 0 {
		t.Fatalf("first refusal restated: %q", got)
	}
	addFinding("closed", head+"other.json@bbbb2222:1: email [P2]")
	if got := repeats(); len(got) != 0 {
		t.Fatalf("another file restated: %q", got)
	}
	// The newest finding (the one the coder sees) repeats the first one's file.
	addFinding("open", head+"fixtures/m.json@cccc3333:9: email [P2]\n- email [P2] matches text")
	err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE findings SET status = 'closed' WHERE id = 'F1'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got := repeats()
	if len(got) != 1 || !strings.Contains(got[0], "fixtures/m.json:9") || !strings.Contains(got[0], "already refused 1 earlier") ||
		!strings.Contains(got[0], "an email address that is not a noreply") || strings.Contains(got[0], "marker") {
		t.Fatalf("restatement = %q", got)
	}
}
