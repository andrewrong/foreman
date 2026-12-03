package server

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func exec(t *testing.T, db *sqlite.DB, q string, args ...any) {
	t.Helper()
	err := db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), q, args...)
		return err
	})
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func at(t time.Time) string { return t.UTC().Format(timeLayout) }

func addReq(t *testing.T, db *sqlite.DB, id, title, status, hold string, parked int) {
	t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P1", SpecVersion: 1,
		Spec: model.Spec{Title: title}, Branch: "b", Parked: parked == 1, Hold: model.Hold(hold),
		Status: model.ReqStatus(status), Size: "m"}
	if err := state.InsertRequirement(context.Background(), db, r); err != nil {
		t.Fatal(err)
	}
}

func addStep(t *testing.T, db *sqlite.DB, req string, seq int, typ, stepState, stage, reason string) {
	t.Helper()
	s := model.Step{ReqID: req, Type: model.StepType(typ), State: model.StepState(stepState), Stage: model.Stage(stage), Reason: reason}
	if err := state.InsertStep(context.Background(), db, clock.NewFake(time.Unix(1_700_000_000, 0)), s); err != nil {
		t.Fatal(err)
	}
}

func addRun(t *testing.T, db *sqlite.DB, id, req, role, status string, started time.Time, usage any) {
	t.Helper()
	exec(t, db, `INSERT INTO runs (id, req_id, role, status, model, spec_version, dir, config_rev, started_at, usage, pid, pid_start)
		VALUES (?, ?, ?, ?, 'm1', 1, 'd', 1, ?, ?, 4242, 'x')`, id, req, role, status, at(started), usage)
}

func newWork(t *testing.T) *sqlite.DB {
	t.Helper()
	s, err := sqlite.Open(context.Background(), t.TempDir(), clock.NewFake(time.Unix(1_700_000_000, 0)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.Work
}

func writeBeat(t *testing.T, home string, beat time.Time) {
	t.Helper()
	if err := os.WriteFile(HeartbeatFile(home), []byte(beat.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// 2026-11-28 is a Saturday: the week began Monday 2026-11-23.
func TestStatusCollectsRequirementsSessionsWaitingAndCost(t *testing.T) {
	db := newWork(t)
	loc := time.FixedZone("x", 8*3600)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, loc)

	addReq(t, db, "R1", "build it", "submitted", "none", 0)
	addStep(t, db, "R1", 1, "build", "done", "review", "")
	addStep(t, db, "R1", 2, "build", "running", "code", "")
	addReq(t, db, "R2", "waits", "submitted", "owner", 0)
	addStep(t, db, "R2", 1, "build", "waiting", "code", "hold")
	addReq(t, db, "R3", "draft one", "draft", "none", 0)
	addReq(t, db, "R4", "parked one", "submitted", "parked", 1)

	exec(t, db, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, sent_at, deadline)
		VALUES ('Q-p-1', 'R2', 'H4', 'R2', 'extend budget?', 'c', 'k', '["a","b"]', 'a', ?, ?)`, at(now), at(now.Add(48*time.Hour)))
	exec(t, db, `UPDATE requirements SET hold_deadline = ? WHERE id = 'R2'`, at(now.Add(72*time.Hour)))

	addRun(t, db, "r1", "R1", "coder", "running", now.Add(-5*time.Minute), nil)
	addRun(t, db, "r2", "R1", "reviewer", "ended", now.Add(-3*time.Hour), `{"cost_usd":1.5}`)
	addRun(t, db, "r3", "R1", "coder", "ended", time.Date(2026, 11, 28, 0, 30, 0, 0, loc), `{"cost_usd":0.25}`) // just after midnight
	addRun(t, db, "r4", "R1", "coder", "ended", time.Date(2026, 11, 27, 23, 59, 0, 0, loc), `{"cost_usd":2}`)   // yesterday
	addRun(t, db, "r5", "R1", "coder", "ended", time.Date(2026, 11, 23, 0, 0, 0, 0, loc), `{"cost_usd":4}`)     // Monday 00:00
	addRun(t, db, "r6", "R1", "coder", "ended", time.Date(2026, 11, 22, 23, 59, 0, 0, loc), `{"cost_usd":100}`) // last week
	addRun(t, db, "r7", "R1", "coder", "ended", now.Add(-time.Hour), `{"input_tokens":5}`)                      // usage without cost_usd

	st, err := Collect(context.Background(), db, now, loc)
	if err != nil {
		t.Fatal(err)
	}

	if len(st.Requirements) != 3 || st.Requirements[0].ID != "R1" || st.Requirements[1].ID != "R2" || st.Requirements[2].ID != "R4" {
		t.Fatalf("active requirements (draft excluded, parked kept): %+v", st.Requirements)
	}
	r1 := st.Requirements[0]
	if r1.Phase != "legacy (archived)" || r1.Step != "" || r1.State != "" || r1.Title != "build it" { // D-262: archived rows keep no steps expansion
		t.Errorf("R1: %+v", r1)
	}
	if r2 := st.Requirements[1]; r2.Hold != "owner" || r2.Phase != "legacy (archived)" || r2.State != "" {
		t.Errorf("R2: %+v", r2)
	}
	if len(st.Sessions) != 1 || st.Sessions[0].RunID != "r1" || st.Sessions[0].Role != "coder" {
		t.Errorf("sessions: %+v", st.Sessions)
	}
	if len(st.Waiting) != 3 || st.Waiting[0].Kind != "ask" || st.Waiting[0].Ref != "Q-p-1 H4" ||
		st.Waiting[1].Kind != "hold" || st.Waiting[1].Deadline.IsZero() || st.Waiting[2].Ref != "parked" {
		t.Errorf("waiting: %+v", st.Waiting)
	}
	if st.Cost.TodayUSD != 1.75 || st.Cost.TodayRuns != 3 { // r2, r3, r7 (no cost_usd counts as 0)
		t.Errorf("today: %+v", st.Cost)
	}
	if st.Cost.WeekUSD != 7.75 || st.Cost.WeekRuns != 5 {
		t.Errorf("week: %+v", st.Cost)
	}
}

func TestStatusWeekStartsMonday(t *testing.T) {
	loc := time.FixedZone("x", -5*3600)
	for _, c := range []struct{ now, want time.Time }{
		{time.Date(2026, 11, 23, 0, 0, 0, 0, loc), time.Date(2026, 11, 23, 0, 0, 0, 0, loc)},  // Monday
		{time.Date(2026, 11, 29, 23, 0, 0, 0, loc), time.Date(2026, 11, 23, 0, 0, 0, 0, loc)}, // Sunday
		{time.Date(2026, 12, 2, 12, 0, 0, 0, loc), time.Date(2026, 11, 30, 0, 0, 0, 0, loc)},  // Wednesday
	} {
		if got := weekStart(c.now, loc); !got.Equal(c.want) {
			t.Errorf("weekStart(%s) = %s, want %s", c.now, got, c.want)
		}
	}
}

func TestStatusStaleHeartbeatIsNotUp(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	src := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: home, Loc: time.UTC}
	snap := func() Status {
		st, err := src.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := snap(); st.Daemon != DaemonStalled || !st.HeartbeatAt.IsZero() {
		t.Errorf("no heartbeat file: %+v", st)
	}
	writeBeat(t, home, now.Add(-HeartbeatStale+time.Second))
	if st := snap(); st.Daemon != DaemonUp {
		t.Errorf("fresh heartbeat: %s", st.Daemon)
	}
	writeBeat(t, home, now.Add(-HeartbeatStale-time.Second))
	if st := snap(); st.Daemon != DaemonStalled {
		t.Errorf("stale heartbeat: %s", st.Daemon)
	}
}

// test:req-after-status-lists-prerequisites (D-188): status lists, per requirement, the
// prerequisites that are not merged yet and those that are dropped (a merged
// one is not listed), and on the prerequisite the requirements waiting for it.
func TestReqAfterStatusListsPrerequisites(t *testing.T) {
	db := newWork(t)
	ctx := context.Background()
	addReq(t, db, "R-p-1", "first", "submitted", "none", 0)
	addStep(t, db, "R-p-1", 1, "build", "running", "code", "")
	addReq(t, db, "R-p-2", "dropped one", "submitted", "none", 0)
	exec(t, db, `UPDATE requirements SET dropped_reason = 'x' WHERE id = 'R-p-2'`)
	addReq(t, db, "R-p-3", "merged one", "submitted", "none", 0)
	exec(t, db, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-p-3', 1, 'b', 'h', 'merged')`)
	addReq(t, db, "R-p-4", "dependent", "submitted", "none", 0)
	addStep(t, db, "R-p-4", 1, "build", "waiting", "code", "deps")
	if err := state.NewEngine(clock.NewFake(time.Unix(1_700_000_000, 0)), state.Config{}).SetAfter(ctx, db, "R-p-4", model.AfterOf([]string{"R-p-1", "R-p-2", "R-p-3"})); err != nil {
		t.Fatal(err)
	}
	st, err := Collect(ctx, db, time.Unix(1_700_000_100, 0), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Req{}
	for _, r := range st.Requirements {
		got[r.ID] = r
	}
	dep, ok := got["R-p-4"]
	if !ok {
		t.Fatal("R-p-4 is not in status")
	}
	if len(dep.WaitFor) != 1 || dep.WaitFor[0] != "R-p-1" || len(dep.Gone) != 1 || dep.Gone[0] != "R-p-2" {
		t.Errorf("WaitFor=%v Gone=%v, want [R-p-1] and [R-p-2]", dep.WaitFor, dep.Gone)
	}
	if w := got["R-p-1"].WaitedBy; len(w) != 1 || w[0] != "R-p-4" {
		t.Errorf("R-p-1 WaitedBy=%v, want [R-p-4]", w)
	}
	if w := dep.WaitedBy; len(w) != 0 {
		t.Errorf("R-p-4 WaitedBy=%v, want none", w)
	}
}

// test:status-counts-l0-waivers (D-224 3): Collect counts the l0_waivers of the
// last 24 hours and leaves older ones out.
func TestStatusCountsL0Waivers(t *testing.T) {
	db := newWork(t)
	now := time.Unix(1_700_000_000, 0)
	for _, age := range []time.Duration{time.Hour, 23 * time.Hour, 25 * time.Hour} {
		exec(t, db, `INSERT INTO l0_waivers (run_id, step_id, reason, at) VALUES ('r', 's', 'golangci-lint broke', ?)`, at(now.Add(-age)))
	}
	st, err := Collect(context.Background(), db, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if st.L0Waivers != 2 {
		t.Errorf("L0Waivers = %d, want 2", st.L0Waivers)
	}
}
