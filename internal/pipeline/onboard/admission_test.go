package onboard

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

func admissionProbe(tree TreeSource, hy model.Hygiene) LangProbe {
	p := tsProbe(tree)
	p.Profiles = append(p.Profiles, model.Profile{Lang: "go", Markers: []string{"go.mod"}, Exts: []string{".go"}, Tools: []string{"go"}})
	p.ParseMise = func(string) map[string]bool { return map[string]bool{"node": true, "go": true} }
	p.Hygiene = func() model.Hygiene { return hy }
	return p
}

func admissionTarget(t *testing.T, probe LangProbe, project string) ObTarget {
	t.Helper()
	dir := t.TempDir()
	testkit.WriteFile(t, filepath.Join(dir, "g.txt"), "# no words\n")
	return ObTarget{Project: project, GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, "p.terms.txt"),
		Workflows: func(context.Context) (map[string]string, error) {
			return map[string]string{"s.yml": "on: push\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"}, nil
		},
		Scan:  func(context.Context, []string) (privguard.Baseline, error) { return privguard.Baseline{}, nil },
		Langs: probe.Facts}
}

func admissionDB(t *testing.T, clk clock.Clock) *Onboarding {
	t.Helper()
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return &Onboarding{DB: stores.Global, Clock: clk}
}

func treeOf(files map[string]string) *fakeTree {
	return &fakeTree{heads: map[string]string{"default": "d"}, files: map[string]map[string]string{"d": files}}
}

// test:admission-s1-offline-build-gate (D-323 S1): the static reader fails a
// project whose detected language has no lockfile, or that uses an unsupported
// package manager, or lacks a mise tool, each with its fixed hint naming the
// file; a clean tree passes; for a new project (no onboarding_ci row) a failed
// S1 is a refusal: not served, and `foreman onboard` prints S1 and the hint.
func TestAdmissionS1OfflineBuildGate(t *testing.T) {
	ctx := context.Background()
	ts := map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x"}
	with := func(base map[string]string, extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // "" : S1 passes
	}{
		{"node without lockfile", ts, "package-lock.json"},
		{"bun", with(ts, map[string]string{"bun.lockb": ""}), "bun.lockb"},
		{"go with requires but no go.sum", map[string]string{"go.mod": "module x\n\nrequire a.b/c v1.0.0\n", "a.go": "", "mise.toml": "x"}, "go.sum"},
		{"go without dependencies", map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x"}, ""},
		{"node with lockfile", with(ts, map[string]string{"package-lock.json": "{}"}), ""},
		{"no mise.toml", map[string]string{"package.json": "{}", "a.ts": "", "package-lock.json": "{}"}, "mise.toml"},
	} {
		f, err := admissionProbe(treeOf(c.files), model.Hygiene{}).Facts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		s1 := byID(AdmissionResults(f))["S1"]
		if c.want == "" {
			if s1.Status != ObPass {
				t.Errorf("%s: S1 %+v, want pass", c.name, s1)
			}
			continue
		}
		if s1.Status != ObFail || !strings.Contains(s1.Detail, c.want) || s1.Actor == "" {
			t.Errorf("%s: S1 %+v, want fail naming %q", c.name, s1, c.want)
		}
	}

	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	o := admissionDB(t, clk)
	tgt := admissionTarget(t, admissionProbe(treeOf(with(ts, map[string]string{"bun.lockb": ""})), model.Hygiene{}), "p")
	if _, err := o.Check(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	if o.Served("p") {
		t.Error("a new project with a failed S1 must not be served")
	}
	rep := o.Report("p")
	if !strings.Contains(rep, "S1") || !strings.Contains(rep, "bun.lockb") {
		t.Errorf("onboard report lacks S1 and the file:\n%s", rep)
	}
}

// D-323 S2, the onboarding-report half of the classifier: the hygiene verdict of the last health record becomes an
// S2 item: a classified failure fails with class, first test and fixed hint,
// a passing L0 passes, no record is unknown (not a pass).
func TestAdmissionS2ReportsClassifiedFailure(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}
	for _, c := range []struct {
		name   string
		hy     model.Hygiene
		status string
		want   []string
	}{
		{"fail", model.Hygiene{Known: true, Items: []model.HygieneItem{{Class: "H1", Pkg: "x/pg", Test: "TestOpen", Hint: "use TMPDIR"}}}, ObFail, []string{"H1", "TestOpen", "x/pg", "use TMPDIR"}},
		{"pass", model.Hygiene{Known: true, OK: true}, ObPass, nil},
		{"unknown", model.Hygiene{}, ObUnchecked, []string{"unknown"}},
	} {
		f, err := admissionProbe(treeOf(files), c.hy).Facts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		s2 := byID(AdmissionResults(f))["S2"]
		if s2.Status != c.status {
			t.Errorf("%s: S2 %+v, want %s", c.name, s2, c.status)
		}
		for _, w := range c.want {
			if !strings.Contains(s2.Detail, w) {
				t.Errorf("%s: S2 detail %q lacks %q", c.name, s2.Detail, w)
			}
		}
	}
}

// test:admission-onboarded-grace-deadline-from-first-check (D-323 3, owner
// Q1, Q2, Q6): a project with an onboarding_ci row keeps being served while S1
// fails; the first admission check date is recorded (from the fake clock) and
// the deadline is that date + 30 days: before it the project still accepts
// requirements, after it intake is refused with the S1 reason while the
// project stays served (running requirements go on); an explicit
// rectify_until wins; a new project ignores it.
func TestAdmissionOnboardedGraceDeadlineFromFirstCheck(t *testing.T) {
	ctx := context.Background()
	bad := treeOf(map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "bun.lockb": ""})
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	o := admissionDB(t, clk)
	seed := func(project string) {
		if err := o.markOnboarded(ctx, project, t0.Add(-48*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	seed("old")
	tgt := admissionTarget(t, admissionProbe(bad, model.Hygiene{}), "old")
	check := func() {
		t.Helper()
		if _, err := o.Check(ctx, tgt); err != nil {
			t.Fatal(err)
		}
	}
	check()
	if !o.Served("old") {
		t.Fatal("an onboarded project with a failed S1 is still served")
	}
	if ok, why := o.Accepting("old"); !ok || why != "" {
		t.Fatalf("within the grace period: accepting %v %q", ok, why)
	}
	if rep := o.Report("old"); !strings.Contains(rep, "2027-02-09") {
		t.Errorf("report should say the deadline (first check + 30 days):\n%s", rep)
	}
	clk.Advance(30 * 24 * time.Hour) // 2027-02-09: the deadline day itself is still grace
	check()
	if ok, _ := o.Accepting("old"); !ok {
		t.Error("on the deadline day the project still accepts")
	}
	clk.Advance(24 * time.Hour)
	check()
	ok, why := o.Accepting("old")
	if ok || !strings.Contains(why, "S1") || !strings.Contains(why, "bun.lockb") {
		t.Errorf("after the deadline: accepting %v %q, want refused with the S1 reason", ok, why)
	}
	if !o.Served("old") {
		t.Error("after the deadline the project stays served: only intake is refused (Q1)")
	}

	seed("dated")
	d := admissionTarget(t, admissionProbe(bad, model.Hygiene{}), "dated")
	d.RectifyUntil = "2027-03-01"
	if _, err := o.Check(ctx, d); err != nil {
		t.Fatal(err)
	}
	if ok, _ := o.Accepting("dated"); !ok {
		t.Error("an explicit rectify_until later than today still accepts")
	}
	d.RectifyUntil = "2027-01-01"
	if _, err := o.Check(ctx, d); err != nil {
		t.Fatal(err)
	}
	if ok, _ := o.Accepting("dated"); ok {
		t.Error("an explicit rectify_until in the past refuses intake")
	}

	n := admissionTarget(t, admissionProbe(bad, model.Hygiene{}), "fresh")
	n.RectifyUntil = "2099-01-01"
	if _, err := o.Check(ctx, n); err != nil {
		t.Fatal(err)
	}
	if o.Served("fresh") {
		t.Error("a new project ignores rectify_until: S1 fails, not served")
	}
}
