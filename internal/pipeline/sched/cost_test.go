package sched

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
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

// merged makes a merged requirement of project a that cost usd.
func merged(t *testing.T, s *Scheduler, n int, usd float64) {
	t.Helper()
	id := fmt.Sprintf("R-a-%d", n)
	req := model.Requirement{ID: id, Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b-" + id, Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(context.Background(), s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO pull_requests (req_id, head_branch, state) VALUES (?, ?, 'merged')`, id, "b-"+id)
	spend(t, s, id, usd)
}

func askOf(t *testing.T, s *Scheduler, req string) (hold, h, what string, asks int) {
	t.Helper()
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT hold FROM requirements WHERE id = ?`, req).Scan(&hold); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT h_item, what FROM asks WHERE req_id = ? AND status = 'open'`, req)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			asks++
			if err := rows.Scan(&h, &what); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

// D-120 4: a requirement whose cumulative model cost passes 5x the median of
// the project's last 20 merged requirements (at least $1) goes on owner hold
// through the H4 ask, naming the cost and the median; below that it runs on.
func TestRequirementCostFarAboveMedianHoldsForOwner(t *testing.T) {
	ctx := context.Background()
	s := costEnv(t)
	for i := 2; i <= 7; i++ { // six merged requirements at $1 each: median $1, limit $5
		merged(t, s, i, 1)
	}
	spend(t, s, "R-a-1", 4.5)
	req, err := s.loadReq(ctx, "R-a-1")
	if err != nil {
		t.Fatal(err)
	}
	if over, _, err := s.overBudget(ctx, req); err != nil || over {
		t.Fatalf("$4.50 against a $5 limit: over=%v, %v", over, err)
	}
	spend(t, s, "R-a-1", 1) // $5.50 in all

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	hold, h, what, asks := askOf(t, s, "R-a-1")
	if hold != "owner" || asks != 1 || h != "H4" {
		t.Fatalf("hold=%s, %d open asks, H item %q; want owner hold on one H4 ask", hold, asks, h)
	}
	if !strings.Contains(what, "$5.50") || !strings.Contains(what, "$1.00") {
		t.Errorf("ask text %q lacks the cost and the median", what)
	}
}

// With fewer than 5 merged requirements there is no median: the fixed $3
// applies. A resume (budget_extensions + 1) widens the limit by one share.
func TestRequirementCostFixedLimitWithFewSamples(t *testing.T) {
	ctx := context.Background()
	s := costEnv(t)
	merged(t, s, 2, 100) // one expensive merged requirement is no sample set
	spend(t, s, "R-a-1", 2.5)
	req, _ := s.loadReq(ctx, "R-a-1")
	if over, _, err := s.overBudget(ctx, req); err != nil || over {
		t.Fatalf("$2.50 against the fixed $3: over=%v, %v", over, err)
	}
	spend(t, s, "R-a-1", 1)
	over, ask, err := s.overBudget(ctx, req)
	if err != nil || !over || ask == nil || ask.HItem != "H4" || !strings.Contains(ask.What, "$3.00") {
		t.Fatalf("$3.50 against the fixed $3: over=%v ask=%+v err=%v", over, ask, err)
	}
	req.BudgetExtensions = 1
	if over, _, err := s.overBudget(ctx, req); err != nil || over {
		t.Errorf("after one resume the limit is $6: over=%v, %v", over, err)
	}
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

// D-138 3: the H4 ask lists the signatures of the requirement's most recent
// failures, newest first and at most three, so the owner can tell spinning on
// one failure from a big requirement.
func TestBudgetAskShowsFailures(t *testing.T) {
	ctx := context.Background()
	s := costEnv(t)
	for i := 2; i <= 7; i++ {
		merged(t, s, i, 1)
	}
	spend(t, s, "R-a-1", 6) // over the $5 limit
	for i, reason := range []string{"oldest reason", "pr body lacks Contracts line", "pr body lacks Contracts line", "latest reason"} {
		execSQL(t, s, `INSERT INTO findings (id, req_id, kind, scope, severity, failing_tests, log_tail, problem, close_when, status, round)
			VALUES (?, 'R-a-1', 'check', 'R-a-1/S1', 'blocking', '["pr.body"]', ?, 'p', 'c', 'open', ?)`,
			fmt.Sprintf("F%d", i+1), reason, i+1)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	_, h, what, _ := askOf(t, s, "R-a-1")
	if h != "H4" {
		t.Fatalf("H item %q, want H4", h)
	}
	if n := strings.Count(what, "pr.body: pr body lacks Contracts line"); n != 2 {
		t.Errorf("ask lists the repeated signature %d times, want 2:\n%s", n, what)
	}
	if !strings.Contains(what, "pr.body: latest reason") || strings.Contains(what, "oldest reason") {
		t.Errorf("ask must list the 3 newest failures only:\n%s", what)
	}
}
