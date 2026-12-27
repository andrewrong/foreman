package bpexec

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// roleModels is a Host that only answers which model a role runs on.
type roleModels struct {
	Host
	dir string
}

func (r roleModels) Launched(string) bool  { return false }
func (r roleModels) Dir(run string) string { return filepath.Join(r.dir, run) }

func (roleModels) Model(role string) string {
	return map[string]string{"coder": "sonnet", "reviewer": "opus"}[role]
}

// test:tier-applies-to-sessions-not-started (D-651): a switch reaches a run that
// is still pending; a running one keeps the model and tier it was started with.
func TestTierAppliesToSessionsNotStarted(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	seedReq(t, ctx, st)
	tier := "normal"
	e := &Exec{DB: st.Work, Host: roleModels{dir: t.TempDir()}, Tier: func(context.Context, *sql.Tx) (string, error) { return tier, nil }}
	insert := func(id, role, status string) {
		if err := st.Work.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO runs(id, req_id, role, status, model, tier, spec_version, dir, config_rev, started_at, pid, pid_start)
				VALUES (?, 'R-1', ?, ?, 'sonnet', 'normal', 1, 'd', 1, '2026-12-01T00:00:00Z', 1, '1')`, id, role, status)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	row := func(id string) (got string) {
		if err := st.Work.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT model || '/' || tier FROM runs WHERE id = ?`, id).Scan(&got)
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	insert("queued", "coder", "pending")
	insert("busy", "reviewer", "running")
	tier = tierHigh
	big := view{m: blueprint.New(), estLines: largeLines}
	for role, want := range map[string]struct{ run, model, row string }{
		"coder":    {"queued", "opus", "opus/high"},
		"reviewer": {"busy", "sonnet", "sonnet/normal"},
	} {
		id, mdl, _, err := e.openRun(ctx, "R-1", role, big)
		if err != nil {
			t.Fatal(err)
		}
		if id != want.run || mdl != want.model || row(id) != want.row {
			t.Errorf("%s: run %s model %s row %s, want %v", role, id, mdl, row(id), want)
		}
	}
}
