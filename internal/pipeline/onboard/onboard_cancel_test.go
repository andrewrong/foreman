package onboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// checkRows is the stored onboarding record of a project, one line per item.
func checkRows(t *testing.T, o *Onboarding, project string) string {
	t.Helper()
	var b strings.Builder
	err := o.DB.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(), `SELECT ob_id, status, detail, checked_at FROM onboarding_checks WHERE project = ? ORDER BY ob_id`, project)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, status, detail, at string
			if err := rows.Scan(&id, &status, &detail, &at); err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %s %s %s\n", id, status, detail, at)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// expiring reports its cancellation as a passed deadline, without a real timer.
type expiring struct{ context.Context }

func (e expiring) Err() error {
	if e.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

// test:onboarding-cancelled-check-keeps-state (D-643): a check whose context
// is cancelled or past its deadline once the items have run returns that error;
// the previous passing result stays in memory and in the store and nothing is
// dispatched.
func TestOnboardingCancelledCheckKeepsState(t *testing.T) {
	for name, want := range map[string]error{"cancelled": context.Canceled, "deadline": context.DeadlineExceeded} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			clk := clock.NewFake(time.Unix(1_800_000_000, 0))
			o := admissionDB(t, clk)
			good := map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x"}
			target := admissionTarget(t, admissionProbe(treeOf(good)), "p")
			dispatched := 0
			target.NotifyMain = func(context.Context, string) { dispatched++ }
			if _, err := o.Check(ctx, target); err != nil || !o.Served("p") {
				t.Fatalf("first check: served %v, %v\n%s", o.Served("p"), err, o.Report("p"))
			}
			report, rows := o.Report("p"), checkRows(t, o, "p")
			dispatched = 0 // the first check's own findings
			clk.Advance(time.Hour)

			// The next check finds a tree without go.sum (a finding to dispatch) and
			// loses its context while reading the workflows.
			target.Langs = admissionProbe(treeOf(map[string]string{"go.mod": "module x\n\nrequire a.b/c v1.0.0\n", "a.go": "", "mise.toml": "x"})).Facts
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if want == context.DeadlineExceeded {
				cctx = expiring{cctx}
			}
			target.Workflows = func(c context.Context) (map[string]string, error) {
				cancel()
				return nil, c.Err()
			}
			res, err := o.Check(cctx, target)
			if !errors.Is(err, want) || res != nil {
				t.Errorf("Check = %v, %v; want no results and %v", res, err, want)
			}
			if !o.Served("p") || o.Report("p") != report {
				t.Errorf("in-memory state was replaced:\n%s", o.Report("p"))
			}
			if got := checkRows(t, o, "p"); got != rows {
				t.Errorf("stored record was replaced:\n%s", got)
			}
			if dispatched != 0 {
				t.Errorf("%d dispatches from a cancelled check", dispatched)
			}
		})
	}
}

// test:onboarding-failed-check-still-recorded (D-643): with a live context a
// check that fails replaces the previous passing result and dispatches.
func TestOnboardingFailedCheckStillRecorded(t *testing.T) {
	ctx := context.Background()
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	target := admissionTarget(t, admissionProbe(treeOf(map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x"})), "p")
	if _, err := o.Check(ctx, target); err != nil || !o.Served("p") {
		t.Fatalf("first check: served %v, %v", o.Served("p"), err)
	}
	target.Workflows = func(context.Context) (map[string]string, error) { return nil, errors.New("connection refused") }
	if _, err := o.Check(ctx, target); err != nil {
		t.Fatal(err)
	}
	if o.Served("p") {
		t.Errorf("still served after a real failure:\n%s", o.Report("p"))
	}
	if rows := checkRows(t, o, "p"); !strings.Contains(rows, "OB-7 fail") {
		t.Errorf("failure not stored:\n%s", rows)
	}
}

// test:onboarding-removed-item-record-loads (D-681): the rows an older daemon
// stored for items that are now removed neither fail nor show after a restart,
// and the next check drops them.
func TestOnboardingRemovedItemRecordLoads(t *testing.T) {
	ctx := context.Background()
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	removed := []string{"OB-12", "OB-13", "OB-20", "OB-3", "S2", "S5"}
	if err := o.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range removed {
			if _, err := tx.ExecContext(ctx, `INSERT INTO onboarding_checks(project, ob_id, status, detail, actor, checked_at) VALUES ('p', ?, 'fail', 'stored', 'owner', '2026-12-01T00:00:00Z')`, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	target := admissionTarget(t, admissionProbe(treeOf(map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x"})), "p")
	if _, err := o.Check(ctx, target); err != nil {
		t.Fatal(err)
	}
	if !o.Served("p") || len(o.Unsettled()) != 0 {
		t.Errorf("a removed item still blocks:\n%s", o.Report("p"))
	}
	shown := o.Report("p") + strings.Join(o.Lines(), "\n") + checkRows(t, o, "p")
	for _, id := range removed {
		if strings.Contains(shown, id+" ") || strings.Contains(shown, id+"（") {
			t.Errorf("%s is still shown:\n%s", id, shown)
		}
	}
}
