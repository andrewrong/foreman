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
	digest := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a"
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
