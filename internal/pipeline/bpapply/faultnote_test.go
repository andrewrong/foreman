package bpapply

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// column is the string column a query returns, row by row.
func (e *bpEnv) column(query string, args ...any) []string {
	e.t.Helper()
	var out []string
	err := e.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// openNotes is the open rows of main_notes, oldest first.
func (e *bpEnv) openNotes() []string {
	e.t.Helper()
	return e.column(`SELECT from_window || '|' || text FROM main_notes WHERE status = 'open' ORDER BY id`)
}

func (e *bpEnv) run(id, req string) {
	e.t.Helper()
	e.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, started_at, dir, config_rev) VALUES (?, ?, 'check', 'ended', 1, '2026-12-12T00:00:00Z', '/r/x', 1)`, id, req)
}

// TestFaultHandoffLeavesNoteForMainWindow: a hand-off that is foreman's own
// fault (a failure signature shared by two requirements) leaves one note in
// main_notes for the development window: both requirement ids, the signature,
// the log tail and the run id (task 406, D-384). After the next release both
// requirements resume by themselves, the first of the pair included.
func TestFaultHandoffLeavesNoteForMainWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.bp.Release = "rel-1"
	e.req("R-p-1", "")
	e.req("R-p-2", "")
	first := blueprint.New()
	first.State, first.Branch, first.Signatures, first.HandoffFrom = blueprint.HandedOff, "foreman/R-p-1", []string{"sigX"}, blueprint.Checking
	e.seed("R-p-1", first)
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds, m.Signatures = blueprint.Checking, "foreman/R-p-2", 1, []string{"sigX"}
	e.seed("R-p-2", m)
	e.run("rk9", "R-p-2")
	if _, err := e.bp.Apply(ctx, "R-p-2", blueprint.Event{Name: "check_fail", Signature: "sigX", Head: "h1", LogTail: "mise ERROR failed to install node@22\nerror sending request"}); err != nil {
		t.Fatal(err)
	}
	notes := e.openNotes()
	if len(notes) != 1 {
		t.Fatalf("%d notes: %q", len(notes), notes)
	}
	for _, want := range []string{"foreman|", "R-p-1", "R-p-2", "sigX", "failed to install node@22", "error sending request", "rk9", "owner 没有被通知"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("note lacks %q:\n%s", want, notes[0])
		}
	}
	if len(notes[0]) > 2000 {
		t.Errorf("note is %d bytes, the store takes 2000", len(notes[0]))
	}
	// The first of the pair is a fault now too (it was told as the code's).
	if got := e.machine("R-p-1").Fault; got == "" {
		t.Errorf("R-p-1 stayed a plain hand-off: it would never resume by itself")
	}

	// The next release resumes both.
	e.bp.Release = "rel-2"
	for _, id := range []string{"R-p-1", "R-p-2"} {
		if _, err := e.bp.Apply(ctx, id, blueprint.Event{Name: "new_release"}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if st := e.machine(id).State; st == blueprint.HandedOff {
			t.Errorf("%s still handed off after the new release", id)
		}
	}
}

// TestEnvFaultHandoffLeavesNoteForMainWindow: an environment failure that ran
// out of infra retries is a fault hand-off and reaches main too, and resumes on
// the next release.
func TestEnvFaultHandoffLeavesNoteForMainWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.bp.Release = "rel-1"
	e.req("R-p-6", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.Checking, "foreman/R-p-6"
	m.Counters = map[string]int{"infra": blueprint.Cap("infra")}
	e.seed("R-p-6", m)
	e.run("rk1", "R-p-6")
	if _, err := e.bp.Apply(ctx, "R-p-6", blueprint.Event{Name: "infra", Head: "h1", Detail: "environment: mise ERROR install in l0", LogTail: "npm error code ENOTFOUND"}); err != nil {
		t.Fatal(err)
	}
	notes := e.openNotes()
	if len(notes) != 1 {
		t.Fatalf("%d notes: %q", len(notes), notes)
	}
	for _, want := range []string{"R-p-6", "environment: mise ERROR install in l0", "npm error code ENOTFOUND", "rk1"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("note lacks %q:\n%s", want, notes[0])
		}
	}
	e.bp.Release = "rel-2"
	if _, err := e.bp.Apply(ctx, "R-p-6", blueprint.Event{Name: "new_release"}); err != nil {
		t.Fatal(err)
	}
	if st := e.machine("R-p-6").State; st == blueprint.HandedOff {
		t.Errorf("still handed off after the new release")
	}
}

// TestPlainHandoffLeavesNoNote: a requirement's own failure is the owner's to
// decide; main is not bothered.
func TestPlainHandoffLeavesNoNote(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Checking, "foreman/R-p-5", 2
	e.seed("R-p-5", m)
	if _, err := e.bp.Apply(context.Background(), "R-p-5", blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Detail: "--- FAIL: TestMin"}); err != nil {
		t.Fatal(err)
	}
	if n := e.openNotes(); len(n) != 0 {
		t.Errorf("notes for a plain hand-off: %q", n)
	}
}
