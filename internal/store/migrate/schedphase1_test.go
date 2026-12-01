package migrate

import (
	"context"
	"database/sql"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:work-migration-sched-phase1-keeps-old-rows (D-187, D-188): migration 10
// adds requirements.after and steps.queued_at; a requirement and a queued step
// written by the old code come out unchanged: no prerequisites, no queue
// timestamp (so they do not age retroactively).
func TestWorkMigrationSchedPhase1KeepsOldRows(t *testing.T) {
	ctx := context.Background()
	db := openRaw(t)
	full, err := FS(Work)
	if err != nil {
		t.Fatal(err)
	}
	old := fstest.MapFS{}
	entries, _ := fs.ReadDir(full, ".")
	for _, e := range entries {
		if e.Name() < "0010_" { // the schema before scheduling phase 1
			b, _ := fs.ReadFile(full, e.Name())
			old[e.Name()] = &fstest.MapFile{Data: b}
		}
	}
	// the rows of the old schema; the guard on step state writes (C-01) covers production code
	ins := "INSERT INTO "
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	if err := Apply(ctx, db, old, clk); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ins + `requirements (id, kind, source, priority, spec_version, spec, branch, status, size)
		VALUES ('R-a-1', 'feature', 'owner', 'P1', 1, '{}', 'b', 'submitted', 's')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ins + `steps (id, req_id, seq, type, code_role, goal, acceptance, touches, state, stage)
		VALUES ('R-a-1/S1', 'R-a-1', 1, 'build', 'coder', 'g', '[]', '[]', 'queued', 'code')`); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, db, full, clk); err != nil {
		t.Fatal(err)
	}
	var after, prio string
	var queued sql.NullString
	if err := db.QueryRow(`SELECT after, priority FROM requirements WHERE id = 'R-a-1'`).Scan(&after, &prio); err != nil {
		t.Fatal(err)
	}
	if after != "[]" || prio != "P1" {
		t.Errorf("old requirement: after=%q priority=%q, want [] and P1", after, prio)
	}
	if err := db.QueryRow(`SELECT queued_at FROM steps WHERE id = 'R-a-1/S1'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued.Valid {
		t.Errorf("old queued step got queued_at %q, want NULL", queued.String)
	}
}
