package sched

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// costEnv is a scheduler over real stores with requirement R-a-1 submitted
// and its first step queued.
func costEnv(t *testing.T) *Scheduler {
	t.Helper()
	a := newTestProject()
	s, home := multiEnv(t, a.project("a"))
	putInbox(t, home, "a.json", inboxDraft("R-a-1", "s"))
	if handled, err := s.Drafts().Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	return s
}

func execSQL(t *testing.T, s *Scheduler, q string, args ...any) {
	t.Helper()
	err := s.d.DB.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// spend adds an ended coder Run of req costing usd.
func spend(t *testing.T, s *Scheduler, req string, usd float64) string {
	t.Helper()
	var n int
	if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	n++
	execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, usage)
		VALUES (?, ?, 'coder', 'ended', 1, '/r', 1, ?, ?, 'ok', ?)`,
		fmt.Sprintf("rc%d", n), req, fmt.Sprintf("2026-11-%02dT00:00:00.000000000Z", n%28+1),
		fmt.Sprintf("2026-11-%02dT01:00:00.000000000Z", n%28+1), fmt.Sprintf(`{"cost_usd": %v}`, usd))
	return fmt.Sprintf("rc%d", n)
}

// D-120 1: an ended Run's tokens and cost land in the hourly history under
// the requirement's project and the Run's role.
func TestEndedRunUsageReachesResourceHistory(t *testing.T) {
	ctx := context.Background()
	s := costEnv(t)
	stores, err := sqlite.OpenTemplated(ctx, filepath.Join(t.TempDir(), "db"), s.d.Clock)
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	h := history.New(stores.Global, s.d.Clock)
	s.d.Usage = h
	id := spend(t, s, "R-a-1", 0)
	execSQL(t, s, `UPDATE runs SET status = 'running', pid = 4242, pid_start = 'x', ended_at = NULL, outcome = NULL, usage = NULL WHERE id = ?`, id)
	ev := model.Event{Name: model.EventRunOK, Usage: model.Usage{Known: true, Input: 1000, Output: 200, CostUSD: 0.75}}
	if err := s.endRun(ctx, id, ev); err != nil {
		t.Fatal(err)
	}
	now := s.d.Clock.Now()
	rows, err := h.Query(ctx, "", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]history.Row{}
	for _, r := range rows {
		got[r.Resource] = r
	}
	if r := got[history.ResModelTokens]; r.Consumed != 1200 || r.Project != "a" || r.CallerStage != "coder" {
		t.Errorf("tokens row %+v", r)
	}
	if r := got[history.ResModelCost]; r.Consumed != 750_000 || r.Project != "a" {
		t.Errorf("cost row %+v", r)
	}
}
