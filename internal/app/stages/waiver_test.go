package stages

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:coder-waiver-recorded-on-run (D-224 3): finishing a coder run whose
// result carries an l0_waiver records it with the run and step; a result
// without one records nothing; the finish's own outcome is unchanged.
func TestCoderWaiverRecordedOnRun(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	s, err := sqlite.Open(context.Background(), t.TempDir(), clock.NewFake(now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	finish := RecordWaivers(s.Work, func() time.Time { return now }, CodeFinish)
	job := sched.SessionJob{RunID: "run1", StepID: "r/S1", Role: sched.RoleCoder}
	for _, w := range []string{"", "  ", "golangci-lint cannot load its config in the sandbox"} {
		res := ctxmd.Result{Parsed: &api.Result{Status: "ok", L0Waiver: w}}
		if _, err := finish(context.Background(), ctxmd.Env{}, job, ctxmd.Request{}, res); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var runID, reason string
	err = s.Work.Read(context.Background(), func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM l0_waivers`).Scan(&n); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT run_id, reason FROM l0_waivers`).Scan(&runID, &reason)
	})
	if err != nil || n != 1 || runID != "run1" || reason == "" {
		t.Fatalf("waivers = %d, run %q, reason %q, err %v; want the one real waiver", n, runID, reason, err)
	}
}
