package app

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

func (r *healthRig) requirements() (titles []string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT json_extract(spec, '$.title') FROM requirements ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t string
			if err := rows.Scan(&t); err != nil {
				return err
			}
			titles = append(titles, t)
		}
		return rows.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return titles
}

// D-105 1, 2 (health side): an environment-class failure closes the gate and
// goes to the issue log, shown in Chinese; a failure of the project's own
// tests leaves the gate open and submits one repair requirement per failure
// signature, not again on a later head or after a restart.
func TestFailureRoutingHealthGateAndRepair(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	ha := r.app.Projects[0].health
	own := []stagecheck.PkgFailure{{Pkg: "example.test/sum", Tests: []string{"TestA", "TestSum"}}}

	// Own test failure: the gate stays open, one repair requirement exists.
	r.script.failing[r.script.head] = own
	if !r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("health check did not run")
	}
	if !ha.Open() || len(ha.lines()) != 0 {
		t.Fatalf("a failure of the project's own tests closed the gate (lines %q)", ha.lines())
	}
	want := "修复主干上失败的测试 example.test/sum: TestA, TestSum"
	if got := r.requirements(); len(got) != 1 || got[0] != want {
		t.Fatalf("requirements %q, want exactly %q", got, want)
	}
	if st := r.stepState("R-a-1/S1"); st != "queued" {
		t.Errorf("repair step is %q, want queued (single step, size s)", st)
	}

	// The same failure on a later head, and after a restart: still one.
	r.script.head = "b2b2b2b2b2b2b2b2"
	r.script.failing[r.script.head] = own
	r.app.HealthTick(ctx, io.Discard)
	restarted := r.newHealth("cfg-1")
	r.app.Projects[0].health = restarted
	r.script.head = "c3c3c3c3c3c3c3c3"
	r.script.failing[r.script.head] = own
	r.app.HealthTick(ctx, io.Discard)
	if got := r.requirements(); len(got) != 1 {
		t.Fatalf("requirements %q, want the signature submitted once", got)
	}

	// Another signature gets its own requirement.
	r.script.head = "d4d4d4d4d4d4d4d4"
	r.script.failing[r.script.head] = []stagecheck.PkgFailure{{Pkg: "example.test/sum", Tests: []string{"TestOther"}}}
	r.app.HealthTick(ctx, io.Discard)
	if got := r.requirements(); len(got) != 2 {
		t.Fatalf("requirements %q, want one more for the new signature", got)
	}

	// Environment failure: the gate closes and the issue is logged once, in Chinese.
	r.script.head = "e5e5e5e5e5e5e5e5"
	r.script.broken[r.script.head] = true
	r.app.HealthTick(ctx, io.Discard)
	if ha = r.app.Projects[0].health; ha.Open() {
		t.Fatal("an environment failure left the gate open")
	}
	if got := r.requirements(); len(got) != 2 {
		t.Errorf("an environment failure submitted a requirement: %q", got)
	}
	r.app.HealthTick(ctx, io.Discard) // same head: not checked again
	es := r.issues.entries()
	if len(es) != 1 || es[0].Project != "a" || es[0].Where != "health" || es[0].Class != "env" ||
		es[0].Reason != "operation not permitted" || es[0].Command != "go test ./..." || len(es[0].Log) == 0 {
		t.Fatalf("issue log %+v, want one health entry of class env", es)
	}
	lines := r.app.IssueLines()
	if len(lines) == 0 || !strings.Contains(lines[0], "项目 a 体检") || !strings.Contains(lines[0], "operation not permitted") {
		t.Errorf("issue lines %q", lines)
	}

	// Once the project is healthy again the health entry is no longer open.
	r.script.head = "f6f6f6f6f6f6f6f6"
	r.app.HealthTick(ctx, io.Discard)
	if got := r.app.IssueLines(); len(got) != 0 {
		t.Errorf("issue lines after recovery %q, want none", got)
	}
}

// D-105 3 (check side): the routing a check stage uses submits the repair of
// failures found on the base once, excuses other steps for them, and never
// excuses the repair itself.
func TestFailureRoutingMainFailedExcusesOtherSteps(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	ha := r.app.Projects[0].health
	rep := &repairs{db: r.stores.Global, clock: r.clk, sched: func() *sched.Scheduler { return r.sched }, logf: t.Logf}
	rt := routing{project: "a", health: ha, issues: r.issues, repairs: rep}
	f := stagecheck.MainFailure{Step: "R-a-7/S1", Base: "abc", Failures: []stagecheck.PkgFailure{{Pkg: "p/x", Tests: []string{"TestX"}}}}
	if !rt.MainFailed(ctx, f) || !rt.MainFailed(ctx, f) {
		t.Fatal("another step was not excused for a failure on the base")
	}
	if got := r.requirements(); len(got) != 1 || !strings.Contains(got[0], "p/x: TestX") {
		t.Fatalf("requirements %q, want one repair", got)
	}
	f.Step = "R-a-1/S1" // the requirement just made is R-a-1
	if rt.MainFailed(ctx, f) {
		t.Error("the repair requirement's own step was excused for the failures it must fix")
	}
	if got := r.requirements(); len(got) != 1 {
		t.Errorf("requirements %q, want still one", got)
	}

	// BaseHealthy follows the health record: this head passed within a day.
	if rt.BaseHealthy("a1a1a1a1a1a1a1a1") {
		t.Error("base reported healthy before any health check")
	}
	r.app.HealthTick(ctx, io.Discard)
	if !rt.BaseHealthy("a1a1a1a1a1a1a1a1") || rt.BaseHealthy("other") {
		t.Error("BaseHealthy does not follow the passed head")
	}
	r.clk.Advance(25 * time.Hour)
	if rt.BaseHealthy("a1a1a1a1a1a1a1a1") {
		t.Error("a pass older than a day still counts")
	}
}

// Identical consecutive entries are written once; a different one after them
// is written, and the same one again after that is not "consecutive".
func TestIssueLogDedupesConsecutiveEntries(t *testing.T) {
	r := newHealthRig(t)
	l := newIssueLog(r.home, clock.NewFake(time.Unix(1_800_000_000, 0)))
	e := issueEntry{Project: "a", Where: "R-a-1/S1", Class: "env", Command: "go test ./...", Head: "h1", Reason: "operation not permitted"}
	for _, x := range []issueEntry{e, e, {Project: "a", Where: "health", Class: "env", Command: "go test ./...", Head: "h1", Reason: "operation not permitted"}, e} {
		if err := l.add(x); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(l.entries()); got != 3 {
		t.Errorf("%d entries, want 3 (the immediate repeat dropped)", got)
	}
	// A new process reads the last line before deciding.
	l2 := newIssueLog(r.home, clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err := l2.add(e); err != nil {
		t.Fatal(err)
	}
	if got := len(l2.entries()); got != 3 {
		t.Errorf("%d entries after a restart, want 3", got)
	}
}
