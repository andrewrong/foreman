package app

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

func (r *healthRig) requirements() []string {
	r.t.Helper()
	return mustColumn[string](r.t, r.stores.Work, `SELECT json_extract(spec, '$.title') FROM requirements ORDER BY id`)
}

// D-105 1, 2 (health side): an environment-class failure closes the gate and
// goes to the issue log, shown in Chinese; a failure of the project's own
// tests leaves the gate open, is named in the status and submits nothing
// (D-676).
func TestFailureRoutingHealthGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newHealthRig(t)
	ha := r.app.Projects[0].health

	r.script.failing[r.script.head] = []stagecheck.PkgFailure{{Pkg: "example.test/sum", Tests: []string{"TestA", "TestSum"}}}
	if !r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("health check did not run")
	}
	if got := strings.Join(r.app.HealthLines(), "\n"); !ha.Open() || !strings.Contains(got, "example.test/sum: TestA, TestSum") {
		t.Fatalf("gate open %v, status %q, want an open gate and the failing tests", ha.Open(), got)
	}
	if got := r.requirements(); len(got) != 0 {
		t.Fatalf("requirements %q, want none", got)
	}

	// Environment failure: the gate closes and the issue is logged once, in Chinese.
	r.script.head = "e5e5e5e5e5e5e5e5"
	r.script.broken[r.script.head] = true
	r.app.HealthTick(ctx, io.Discard)
	if ha = r.app.Projects[0].health; ha.Open() {
		t.Fatal("an environment failure left the gate open")
	}
	if got := r.requirements(); len(got) != 0 {
		t.Errorf("an environment failure submitted a requirement: %q", got)
	}
	r.app.HealthTick(ctx, io.Discard) // same head: not checked again
	es := r.issues.Entries()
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

// D-105 3: BaseHealthy follows the health record.
func TestFailureRoutingBaseHealthy(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	rt := failure.Routing{Project: "a", Healthy: r.app.Projects[0].health.PassedAt, Issues: r.issues}
	if rt.BaseHealthy("a1a1a1a1a1a1a1a1") {
		t.Error("base reported healthy before any health check")
	}
	r.app.HealthTick(context.Background(), io.Discard)
	if !rt.BaseHealthy("a1a1a1a1a1a1a1a1") || rt.BaseHealthy("other") {
		t.Error("BaseHealthy does not follow the passed head")
	}
	r.clk.Advance(25 * time.Hour)
	if rt.BaseHealthy("a1a1a1a1a1a1a1a1") {
		t.Error("a pass older than a day still counts")
	}
}
