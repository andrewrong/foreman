package cikit

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/privguard"
)

func ob19(res []recover.ObResult) recover.ObResult {
	for _, r := range res {
		if r.ID == "OB-19" {
			return r
		}
	}
	return recover.ObResult{}
}

// test:onboarding-ci-gate (D-192), from the onboarding entry point (Check) to
// the visible effect (Served and the owner's report) with the real Kit,
// workflow parser and database: a new project whose CI checks have no local L0
// is not served and its report lists every gap with a pasteable [[ci]]; once the
// rows cover them it is served; afterwards a new CI job only warns (the project
// keeps being served); a workflow file that does not parse only warns.
func TestOnboardingCiGate(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	o := &recover.Onboarding{DB: e.k.DB, Clock: e.clk}
	dir := t.TempDir()
	target := func() recover.ObTarget {
		return recover.ObTarget{Project: "p", GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, "p.txt"),
			Workflows: func(context.Context) (map[string]string, error) { return e.files, e.rerr },
			Scan:      func(context.Context, []string) (privguard.Baseline, error) { return privguard.Baseline{}, nil },
			CIGaps:    func(ctx context.Context) (string, int, error) { return e.k.Check(ctx, e.src()) }}
	}
	e.files["scan.yml"] = "on: push\njobs:\n  secrets:\n    steps:\n      - run: gitleaks detect\n"
	res, err := o.Check(ctx, target())
	if err != nil {
		t.Fatal(err)
	}
	r := ob19(res)
	if r.Status != recover.ObFail || o.Served("p") {
		t.Fatalf("a new project with CI gaps must not be served: %+v served=%v", r, o.Served("p"))
	}
	for _, want := range []string{"ci.yml", "build", "lint", "scan.yml", "[[ci]]", "foreman onboard"} {
		if !strings.Contains(r.Detail, want) {
			t.Fatalf("the gaps must be listed, missing %q:\n%s", want, r.Detail)
		}
	}
	if !strings.Contains(o.Report("p"), "OB-19") {
		t.Fatalf("the owner's report must carry OB-19:\n%s", o.Report("p"))
	}
	e.cfg = coverAll()
	res, err = o.Check(ctx, target())
	if err != nil || ob19(res).Status != recover.ObPass {
		t.Fatalf("every check covered: %+v %v", ob19(res), err)
	}
	if !o.Served("p") {
		t.Fatalf("every item passes, yet not served: %v", o.Failures("p"))
	}
	e.files["extra.yml"] = "on: push\njobs:\n  e2e:\n    steps:\n      - run: make e2e\n"
	res, _ = o.Check(ctx, target())
	if ob19(res).Status != recover.ObWarn || !o.Served("p") {
		t.Fatalf("an onboarded project keeps being served with a warning: %+v", ob19(res))
	}
	e.files["bad.yml"] = "jobs: ["
	res, _ = o.Check(ctx, target())
	if ob19(res).Status != recover.ObWarn || !o.Served("p") {
		t.Fatalf("a parse failure only warns: %+v", ob19(res))
	}
}
