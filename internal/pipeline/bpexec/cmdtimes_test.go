package bpexec

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:run-end-stores-cmd-times (D-541 3): when a check Run ends, the slowest
// command times its stage left in the Run directory are stored on the run row, bounded
// and with offsets from the first command; a Run with no file keeps NULL (unknown).
func TestRunEndStoresCmdTimes(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	var lines strings.Builder
	for i := 0; i < 25; i++ {
		fmt.Fprintf(&lines, `{"p":"l0","l":"cmd%d","s":%d,"d":%d,"x":0}`+"\n", i, 5_000+i*100, (i+1)*10)
	}
	writeFile(t, filepath.Join(dir, model.CmdTimesFile), lines.String())
	if err := state.InsertRequirement(ctx, st.Work, model.Requirement{ID: "R-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "b", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Flow: model.FlowBlueprint,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Work.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO runs(id, req_id, role, status, spec_version, dir, config_rev, started_at) VALUES ('c1', 'R-1', 'check', 'running', 1, 'd', 1, '2026-12-01T00:00:00Z')`,
			`INSERT INTO runs(id, req_id, role, status, spec_version, dir, config_rev, started_at) VALUES ('c2', 'R-1', 'check', 'running', 1, 'd', 1, '2026-12-01T00:00:00Z')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		if err := storeCmdTimes(ctx, tx, "c1", dir); err != nil {
			return err
		}
		return storeCmdTimes(ctx, tx, "c2", t.TempDir())
	}); err != nil {
		t.Fatal(err)
	}
	var c1, c2 sql.NullString
	if err := st.Work.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT cmd_times FROM runs WHERE id = 'c1'`).Scan(&c1); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT cmd_times FROM runs WHERE id = 'c2'`).Scan(&c2)
	}); err != nil {
		t.Fatal(err)
	}
	got := model.ParseCmdTimes(c1.String)
	if len(got) != model.StoredCmdTimes || got[0].Label != "cmd24" || got[0].DurMS != 250 || got[0].StartMS != 2_400 {
		t.Errorf("stored %+v, want the %d slowest, cmd24 first at offset 2400ms", got, model.StoredCmdTimes)
	}
	if c2.Valid {
		t.Errorf("a run without a times file stored %q, want NULL", c2.String)
	}
}
