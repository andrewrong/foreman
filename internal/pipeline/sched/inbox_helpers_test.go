package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// inboxDraft is a valid draft.json (protocol-intake.yaml small_ready) as a map,
// so a test can break one field at a time.
func inboxDraft(reqID, size string) map[string]any {
	d := map[string]any{"schema_version": 1, "req_id": reqID, "size": size, "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 100,
		"spec": map[string]any{"title": "add Min", "goal": "Package calc gains Min.", "current": []any{},
			"change": []any{"calc/calc.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Min(2, 3) 时，系统应当返回 2",
				"verify": "test", "verify_detail": "go test ./calc/... runs TestMin", "sandbox_ok": true}}}}
	if size == "s" {
		d["single_step"] = map[string]any{"goal": "add func Min to calc", "acceptance": []any{"A1"}, "touches": []any{"calc"}}
	}
	return d
}

func putInbox(t *testing.T, home, name string, body any) {
	t.Helper()
	raw, ok := body.([]byte)
	if !ok {
		var err error
		if raw, err = json.MarshalIndent(body, "", "  "); err != nil {
			t.Fatal(err)
		}
	}
	dir := lifecycle.InboxDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// idleForge is a Forge that does nothing (a Tick with no steps never needs it).
type idleForge struct{}

func (idleForge) EnsureFresh(context.Context) error { return nil }
func (idleForge) RefreshBase(context.Context, Call) {}

// inboxEnv is a scheduler over real stores and an empty home.
type inboxEnv struct {
	t    *testing.T
	s    *Scheduler
	home string
}

func newInboxEnv(t *testing.T) *inboxEnv {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.OpenTemplated(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	home := t.TempDir()
	s := &Scheduler{d: Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: home, Project: "p", Forge: idleForge{}}}
	return &inboxEnv{t: t, s: s, home: home}
}

func (e *inboxEnv) row(q string, dst ...any) {
	e.t.Helper()
	err := e.s.d.DB.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// The scheduler's own Tick reads the inbox first (D-092): a size-m draft put
// there becomes a submitted requirement with its one build step and no planner
// Run (D-220).
func TestTickRunsInbox(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	putInbox(t, e.home, "plan.json", inboxDraft("R-p-2", "m"))
	if progressed, err := e.s.Drafts().Inbox(context.Background()); err != nil || !progressed {
		t.Fatalf("Inbox = %v, %v, want progress from the inbox", progressed, err)
	}
	var status, hold string
	var planners, steps int
	e.row(`SELECT status, hold FROM requirements WHERE id = 'R-p-2'`, &status, &hold)
	e.row(`SELECT COUNT(*) FROM runs WHERE req_id = 'R-p-2' AND role = 'planner'`, &planners)
	e.row(`SELECT COUNT(*) FROM steps WHERE req_id = 'R-p-2' AND type = 'build'`, &steps)
	if status != "submitted" || hold != "none" || planners != 0 || steps != 1 {
		t.Errorf("requirement: %s hold %s with %d planner Runs and %d build steps, want submitted none with 0 and 1", status, hold, planners, steps)
	}
}
