package recover

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// A failed project is looked at again after ObRetryAfter and a passing one
// after ObRecheckAfter; an unreachable GitHub (OB-7 read error) is a failure,
// not a pass; a project never checked is not served; tracking-only projects
// skip OB-8.
func TestOnboardingServedAndDue(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	o := &Onboarding{DB: stores.Global, Clock: clk}
	if o.Served("p") || !o.Due("p", clk.Now()) {
		t.Fatal("a project never checked must be unserved and due")
	}
	dir := t.TempDir()
	reachable := false
	target := ObTarget{Project: "p", Tracking: true, GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, "p.terms.txt"),
		Workflows: func(context.Context) (map[string]string, error) {
			if !reachable {
				return nil, errors.New("connection refused")
			}
			return map[string]string{"s.yml": "on: push\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"}, nil
		},
		Scan: func(context.Context, []string) (privguard.Baseline, error) {
			t.Error("a tracking-only project must not be scanned (OB-8)")
			return privguard.Baseline{}, nil
		}}
	res, err := o.Check(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if o.Served("p") || res[3].ID != "OB-7" || res[3].Status != ObFail {
		t.Fatalf("unreachable GitHub: served %v, %+v", o.Served("p"), res)
	}
	if o.Due("p", clk.Now().Add(ObRetryAfter-time.Second)) || !o.Due("p", clk.Now().Add(ObRetryAfter)) {
		t.Error("a failed project is rechecked after ObRetryAfter")
	}
	reachable = true
	if _, err := o.Check(ctx, target); err != nil || !o.Served("p") {
		t.Fatalf("after GitHub answers: served %v, %v", o.Served("p"), err)
	}
	if o.Due("p", clk.Now().Add(ObRecheckAfter-time.Second)) || !o.Due("p", clk.Now().Add(ObRecheckAfter)) {
		t.Error("a served project is rechecked after ObRecheckAfter")
	}
}
