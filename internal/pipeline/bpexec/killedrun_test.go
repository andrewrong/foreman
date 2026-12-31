package bpexec

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// revokedRig is a check that the owner's late "it is real" overtakes: the
// requirement is sent back and the run marked while the stage still works.
type revokedRig struct{ *checkRig }

func (r *revokedRig) Exec(context.Context, string, string, string) (*model.Event, error) {
	r.sql(`UPDATE requirements SET bp = json_set(bp, '$.state', 'queued')`)
	r.sql(`UPDATE runs SET status = 'killing'`)
	return &model.Event{Name: model.EventCheckPass}, nil
}

func (r *revokedRig) runs() (n int, status string) {
	r.t.Helper()
	if err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(status), '') FROM runs WHERE role = 'check'`).Scan(&n, &status)
	}); err != nil {
		r.t.Fatal(err)
	}
	return n, status
}

// test:killed-run-verdict-is-dropped (D-720): the verdict of a run that was
// killed while its stage worked changes nothing, neither the state nor the
// run's row; and a stage of a state the requirement has left opens no run.
func TestKilledRunVerdictIsDropped(t *testing.T) {
	t.Parallel()
	r := &revokedRig{newCheckRig(t, nil)}
	r.e.Host = r
	r.sql(`UPDATE requirements SET bp = json_set(COALESCE(bp, '{}'), '$.state', 'checking', '$.branch', 'b')`)
	stale, err := r.e.load(r.ctx, slowReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.step(r.ctx, slowReq); err != nil {
		t.Errorf("the late verdict: %v", err)
	}
	if m := r.state(); m.State != blueprint.Queued {
		t.Errorf("state %s after the late verdict", m.State)
	}
	if n, st := r.runs(); n != 1 || st != "killing" {
		t.Errorf("%d runs, status %s", n, st)
	}
	if id, _, _, err := r.e.openRun(r.ctx, slowReq, "check", stale); err != nil || id != "" {
		t.Errorf("opened run %q for a state already left: %v", id, err)
	}
	if n, _ := r.runs(); n != 1 {
		t.Errorf("%d check runs", n)
	}
}
