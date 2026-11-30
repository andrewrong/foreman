package migrate

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:running-run-needs-process (D-148): migration 8 puts the Runs the old
// code left running without a pid back to pending, keeps the rest, and from
// then on work.db refuses a running session Run without a pid.
func TestWorkMigrationRunningNeedsPid(t *testing.T) {
	ctx := context.Background()
	db := openRaw(t)
	full, err := FS(Work)
	if err != nil {
		t.Fatal(err)
	}
	old := fstest.MapFS{}
	entries, _ := fs.ReadDir(full, ".")
	for _, e := range entries {
		if e.Name() < "0008_" { // the schema before D-148, and nothing after it
			b, _ := fs.ReadFile(full, e.Name())
			old[e.Name()] = &fstest.MapFile{Data: b}
		}
	}
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	if err := Apply(ctx, db, old, clk); err != nil {
		t.Fatal(err)
	}
	ins := func(id, role, status, pid string) error {
		_, err := db.Exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, pid, pid_start)
			VALUES (?, 'q', ?, ?, 1, 'd', 1, 'x', `+pid+`)`, id, role, status)
		return err
	}
	for _, r := range [][4]string{{"held", "coder", "running", "NULL, NULL"}, {"live", "coder", "running", "4242, 't'"},
		{"l0", "check", "running", "NULL, NULL"}} {
		if err := ins(r[0], r[1], r[2], r[3]); err != nil {
			t.Fatal(err)
		}
	}
	if err := Apply(ctx, db, full, clk); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, err := db.Query(`SELECT id, status FROM runs`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			t.Fatal(err)
		}
		got[id] = st
	}
	rows.Close()
	if got["held"] != "pending" || got["live"] != "running" || got["l0"] != "running" {
		t.Fatalf("after the migration: %v, want held pending, live and l0 running", got)
	}
	if err := ins("bad", "coder", "running", "NULL, NULL"); err == nil || !strings.Contains(err.Error(), "needs pid") {
		t.Fatalf("insert of a running coder Run without pid: %v", err)
	}
	if _, err := db.Exec(`UPDATE runs SET status = 'running' WHERE id = 'held'`); err == nil {
		t.Fatal("marking a pid-less Run running was accepted")
	}
	if err := ins("l0b", "merge", "running", "NULL, NULL"); err != nil {
		t.Fatalf("an L0 Run runs without a pid: %v", err)
	}
}
