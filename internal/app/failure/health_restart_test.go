package failure

import (
	"context"
	"testing"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// restart is a foremand restart with the given foreman version and project
// config identity.
func (r *preflightRig) restart(ver, cfg string) {
	r.ver, r.cfg = ver, cfg
	r.h = r.build()
}

// test:health-restart-same-version-keeps-verdict (D-411): a healthy project,
// restarted under the same foreman version and its own unchanged config, is
// not re-checked; a new head keeps the normal once-a-day schedule.
func TestHealthRestartSameVersionKeepsVerdict(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	if !r.tick() || r.runs != 1 {
		t.Fatalf("first check: runs=%d", r.runs)
	}
	r.restart("v1", "cfg")
	if r.tick() || r.runs != 1 {
		t.Fatalf("healthy project re-checked after a same-version restart (runs=%d)", r.runs)
	}
	r.head = "bbbbbbbbbbbb"
	if r.tick() {
		t.Fatal("a new head inside the day was checked")
	}
	r.clk.Advance(HealthEvery)
	if !r.tick() || r.runs != 2 {
		t.Fatalf("the daily schedule did not resume (runs=%d)", r.runs)
	}
}

// test:health-restart-new-version-forces (D-411): a different foreman version
// forces the re-check, and the record carries the version it was made with.
func TestHealthRestartNewVersionForces(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	r.tick()
	if last := r.h.Last(); last == nil || last.Version != "v1" {
		t.Fatalf("record %+v lacks the foreman version", last)
	}
	r.restart("v2", "cfg")
	if !r.tick() || r.runs != 2 {
		t.Fatalf("no re-check under a new foreman version (runs=%d)", r.runs)
	}
	if last := r.h.Last(); last.Version != "v2" {
		t.Errorf("record version %q after the re-check", last.Version)
	}
	r.restart("v2", "cfg")
	if r.tick() {
		t.Error("re-checked again under the same version")
	}
}

// test:health-restart-own-config-forces (D-411): only the project whose own
// config changed is re-checked after a same-version restart.
func TestHealthRestartOwnConfigForces(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	r.tick()
	r.restart("v1", "cfg-changed")
	if !r.tick() || r.runs != 2 {
		t.Fatalf("changed project config not re-checked (runs=%d)", r.runs)
	}
}

// test:health-restart-unhealthy-forces (D-411): a project whose last record
// is unhealthy (environment or its own tests) is re-checked after a restart.
func TestHealthRestartUnhealthyForces(t *testing.T) {
	t.Parallel()
	for name, v := range map[string]stagecheck.Health{
		"env":  probeFailure(),
		"test": {OK: false, Detail: "tests failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newPreflightRig(t)
			r.verdict = v
			r.tick()
			r.restart("v1", "cfg")
			if !r.tick() || r.runs != 2 {
				t.Fatalf("unhealthy project not re-checked after a restart (runs=%d)", r.runs)
			}
		})
	}
}

// test:health-restart-record-without-version-forces (D-411): a record written
// before the version was stored counts as a different version, once.
func TestHealthRestartRecordWithoutVersionForces(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	r.tick()
	last := r.h.Last()
	last.Version = ""
	if err := r.h.save(context.Background(), *last); err != nil { // the old record shape
		t.Fatal(err)
	}
	r.restart("v1", "cfg")
	if !r.tick() || r.runs != 2 {
		t.Fatalf("record without a version not re-checked (runs=%d)", r.runs)
	}
	r.restart("v1", "cfg")
	if r.tick() {
		t.Error("forced a second time")
	}
}
