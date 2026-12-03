package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// Every data effect any table row names is carried out by dataEffect: none
// falls through to errNoHandler (D-244). Together with the blueprint package's
// walk of the table this means an effect added to a row cannot be skipped.
func TestBlueprintEveryDataEffectCarriedOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-9", "")
	seen := map[string]bool{}
	for _, row := range blueprint.Table() {
		for _, fx := range row.Effects {
			if blueprint.EffectKind(fx) != blueprint.EffectData || seen[fx] {
				continue
			}
			seen[fx] = true
			out := blueprint.Outcome{RowID: row.ID, To: blueprint.HandedOff, Machine: blueprint.New()}
			err := e.stores.Work.Write(ctx, func(tx *sql.Tx) error {
				return dataEffect(ctx, tx, fx, "R-p-9", blueprint.New(), out, blueprint.Event{Name: row.Event, Detail: "d"}, "2027-01-01T00:00:00Z", "")
			})
			if errors.Is(err, errNoHandler) {
				t.Errorf("%s: data effect %q has no handler", row.ID, fx)
			}
		}
	}
	if len(seen) < 6 {
		t.Fatalf("walked only %d data effects: %v", len(seen), seen)
	}
}

// The reviewer's items reach the findings table redacted and bounded, with the
// location in the classic format, (D-244; closing on approval is covered by the e2e test).
func TestBlueprintReviewFindingsRowsRedacted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-7", "")
	m := blueprint.New()
	m.State, m.Branch = blueprint.Reviewing, "foreman/R-p-7"
	e.seed("R-p-7", m)
	digest := strings.Repeat("9f86d081", 8)
	long := strings.Repeat("x", 400)
	ev := blueprint.Event{Name: "review_changes", Signature: "s", Head: "h1", Findings: []blueprint.Finding{
		{Severity: "blocking", Path: "a.go", Line: 4, Problem: "leaks " + digest, CloseWhen: "fixed"},
		{Severity: "blocking", Path: "b.go", Line: 9, Problem: long},
	}}
	if _, err := e.bp.Apply(ctx, "R-p-7", ev); err != nil {
		t.Fatal(err)
	}
	var n int
	e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-p-7/S1' AND kind = 'review' AND status = 'open'`, &n)
	if n != 2 {
		t.Fatalf("%d open review findings, want 2", n)
	}
	var problem, loc, closeWhen string
	e.scan(`SELECT problem, location, close_when FROM findings WHERE scope = 'R-p-7/S1' AND problem LIKE 'leaks%'`, &problem, &loc, &closeWhen)
	if strings.Contains(problem, digest[:32]) || !strings.Contains(loc, `"path":"a.go"`) || !strings.Contains(loc, `"line":4`) || closeWhen != "fixed" {
		t.Errorf("finding row: problem %q location %s close_when %q", problem, loc, closeWhen)
	}
	e.scan(`SELECT length(problem) FROM findings WHERE scope = 'R-p-7/S1' AND location LIKE '%b.go%'`, &n)
	if n > 300 {
		t.Errorf("problem is %d runes, want at most 300", n)
	}
}

// A failed test plan becomes one open finding in the plan scope with the gate
// output verbatim (redacted); the next plan_ok closes it, and the coder's
// scope is untouched (D-247).
func TestBlueprintPlanFindingsWrittenAndClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-8", "")
	m := blueprint.New()
	m.State, m.Branch, m.AuthorSession, m.Plan = blueprint.TestPlanning, "foreman/R-p-8", "R-p-8-a1", "pending"
	e.seed("R-p-8", m)
	digest := strings.Repeat("9f86d081", 8)
	if _, err := e.bp.Apply(ctx, "R-p-8", blueprint.Event{Name: "plan_fail", Detail: "tests did not fail " + digest, LogTail: "FAIL TestX\nok TestY " + digest}); err != nil {
		t.Fatal(err)
	}
	var kind, logTail, status string
	e.scan(`SELECT kind, log_tail, status FROM findings WHERE scope = 'R-p-8/P1'`, &kind, &logTail, &status)
	if kind != "check" || status != "open" || !strings.Contains(logTail, "FAIL TestX") || strings.Contains(logTail, digest[:32]) {
		t.Errorf("plan finding: kind %q status %q log %q", kind, status, logTail)
	}
	var n int
	e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-p-8/S1'`, &n)
	if n != 0 {
		t.Errorf("%d findings in the coder scope, want 0", n)
	}
	e.seed("R-p-8", m) // the retry is dispatched again: back in the stage
	if _, err := e.bp.Apply(ctx, "R-p-8", blueprint.Event{Name: "plan_ok"}); err != nil {
		t.Fatal(err)
	}
	e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-p-8/P1' AND status = 'open'`, &n)
	if n != 0 {
		t.Errorf("%d open plan findings after plan_ok, want 0", n)
	}
}
