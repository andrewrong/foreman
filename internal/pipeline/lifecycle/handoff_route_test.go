package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// ledger is the hand-off ledger rows of one requirement as class|step|answerer|reason.
func (e *bpEnv) ledger(req string) []string {
	e.t.Helper()
	var out []string
	err := e.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT class || '|' || step || '|' || COALESCE(answerer, '') || '|' || COALESCE(reason, '') FROM handoffs WHERE req_id = ? ORDER BY id`, req)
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

func (e *bpEnv) handedOffAt(id, state string, m blueprint.Machine, ev blueprint.Event) {
	e.t.Helper()
	if !e.has(id) {
		e.req(id, "")
	}
	m.State, m.Branch = state, "foreman/"+id
	e.seed(id, m)
	if _, err := e.bp.Apply(context.Background(), id, ev); err != nil {
		e.t.Fatal(err)
	}
}

// test:handoff-routed-to-requirement-window (D-454 1, 2, 5): acceptance still
// failing after the repair rounds is the requirement window's: its mailbox gets
// the note, the owner gets no line, and the ledger has the row.
func TestHandoffRoutedToRequirementWindow(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	m := blueprint.New()
	m.RepairRounds = 2
	e.handedOffAt("R-p-5", blueprint.Checking, m, blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Detail: "acceptance A5 failed: ambiguous"})
	notes := e.outcomes("window_note")
	if len(notes) != 1 || !strings.Contains(notes[0], "R-p-5") || !strings.Contains(notes[0], "foreman continue R-p-5") {
		t.Fatalf("window note: %q", notes)
	}
	if got := e.outcomes("outcome_handoff"); len(got) != 0 {
		t.Fatalf("the owner was told at once: %q", got)
	}
	if got := e.openNotes(); len(got) != 0 {
		t.Fatalf("main was told of a requirement-level problem: %q", got)
	}
	if got := e.ledger("R-p-5"); len(got) != 1 || got[0] != "requirement|checking||" {
		t.Fatalf("ledger %q", got)
	}
}

// test:handoff-routed-to-main-window (D-454 1, 2): a failure whose finding carries
// an exact instruction (foreman's side) goes to main_notes with the failing
// output, not to the requirement window and not to the owner.
func TestHandoffRoutedToMainWindow(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	m := blueprint.New()
	m.RepairRounds = 2
	e.req("R-p-6", "")
	e.run("rk7", "R-p-6")
	e.handedOffAt("R-p-6", blueprint.Checking, m, blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Mechanical: true, LogTail: "no tests ran: name your test TestFoo"})
	notes := e.openNotes()
	if len(notes) != 1 {
		t.Fatalf("main notes: %q", notes)
	}
	for _, want := range []string{"foreman|", "R-p-6", "name your test TestFoo", "foreman continue R-p-6"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("note lacks %q:\n%s", want, notes[0])
		}
	}
	if strings.Contains(notes[0], "自动重试一次") {
		t.Errorf("a non-fault hand-off promises an automatic retry:\n%s", notes[0])
	}
	if w, o := e.outcomes("window_note"), e.outcomes("outcome_handoff"); len(w) != 0 || len(o) != 0 {
		t.Fatalf("window notes %q, owner lines %q", w, o)
	}
	if got := e.ledger("R-p-6"); len(got) != 1 || got[0] != "foreman|checking||" {
		t.Fatalf("ledger %q", got)
	}
}

// test:handoff-owner-class-tells-owner (D-454 1): what is the owner's (and what
// no rule recognises) reaches him at once, no window is asked.
func TestHandoffOwnerClassTellsOwner(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.handedOffAt("R-p-7", blueprint.CIWait, blueprint.New(), blueprint.Event{Name: "needs_action", Head: "h1", Detail: "the PR was closed by a person"})
	if got := e.outcomes("outcome_handoff"); len(got) != 1 || !strings.Contains(got[0], "R-p-7") {
		t.Fatalf("owner lines %q", got)
	}
	if got := e.openNotes(); len(got) != 0 {
		t.Fatalf("main notes %q", got)
	}
	if got := e.ledger("R-p-7"); len(got) != 1 || got[0] != "owner|ci_wait||" {
		t.Fatalf("ledger %q", got)
	}
}

// test:handoff-ledger-closes-with-answerer (D-454 2, 5): who settled the hand-off
// and the reason they gave are in the ledger; an unanswered window hand-off is
// escalated to the owner after the time and settling it later still records the
// answerer.
func TestHandoffLedgerClosesWithAnswerer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	m := blueprint.New()
	m.RepairRounds = 2
	e.handedOffAt("R-p-5", blueprint.Checking, m, blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Detail: "A5 unclear"})
	e.clk.Advance(2*time.Hour + time.Minute)
	if n, err := state.EscalateHandoffs(ctx, e.stores.Work, e.clk.Now(), 2*time.Hour); err != nil || n != 1 {
		t.Fatalf("escalated %d, %v", n, err)
	}
	if got := e.outcomes("outcome_handoff"); len(got) != 1 || !strings.Contains(got[0], "R-p-5") || !strings.Contains(got[0], "A5 unclear") {
		t.Fatalf("owner line: %q", got)
	}
	e.head = "h2" // the branch moved
	if _, err := e.bp.Continue(state.WithAnswerer(WithGuidance(ctx, "A5 reworded in the spec"), "requirement-window"), "R-p-5"); err != nil {
		t.Fatal(err)
	}
	if got := e.ledger("R-p-5"); len(got) != 1 || got[0] != "requirement|checking|requirement-window|A5 reworded in the spec" {
		t.Fatalf("ledger %q", got)
	}
}

// test:handoff-fault-no-owner-notice (D-456): a foreman-fault hand-off and a
// requirement-class hand-off give the owner no line at hand-off time; after the
// escalation time (fake clock) he gets exactly one, however often the tick runs.
func TestHandoffFaultNoOwnerNotice(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, class string
		ev          blueprint.Event
	}{
		{"fault", "foreman", blueprint.Event{Name: "infra", Head: "h1", Detail: "disk full"}},
		{"requirement", "requirement", blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", Detail: "A5 unclear"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e := newBPEnv(t)
			m := blueprint.New()
			m.RepairRounds = 2
			if c.class == "foreman" {
				m.Counters = map[string]int{"infra": blueprint.Cap("infra")}
			}
			e.handedOffAt("R-p-8", blueprint.Checking, m, c.ev)
			if got := e.outcomes("outcome_handoff"); len(got) != 0 {
				t.Fatalf("owner lines at hand-off time: %q", got)
			}
			if got := e.ledger("R-p-8"); len(got) != 1 || !strings.HasPrefix(got[0], c.class+"|") {
				t.Fatalf("ledger %q", got)
			}
			e.clk.Advance(time.Hour)
			if n, err := state.EscalateHandoffs(ctx, e.stores.Work, e.clk.Now(), 2*time.Hour); err != nil || n != 0 {
				t.Fatalf("escalated %d after 1h, %v", n, err)
			}
			e.clk.Advance(time.Hour + time.Minute)
			for i := 0; i < 2; i++ {
				if _, err := state.EscalateHandoffs(ctx, e.stores.Work, e.clk.Now(), 2*time.Hour); err != nil {
					t.Fatal(err)
				}
			}
			if got := e.outcomes("outcome_handoff"); len(got) != 1 || !strings.Contains(got[0], "R-p-8") || !strings.Contains(got[0], "foreman continue R-p-8") {
				t.Fatalf("owner lines after 2h: %q", got)
			}
		})
	}
}

func (e *bpEnv) has(id string) bool {
	var n int
	e.scan(`SELECT COUNT(*) FROM requirements WHERE id = '`+id+`'`, &n)
	return n > 0
}
