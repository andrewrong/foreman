package server

import (
	"context"
	"testing"
	"time"
)

// test:status-gate-wait (D-358): a requirement whose merge Run waits on the
// resource Gate shows the recorded reason; an ended Run's old note does not.
func TestStatusGateWait(t *testing.T) {
	db := newWork(t)
	addReq(t, db, "R1", "waits", "submitted", "none", 0)
	addReq(t, db, "R2", "free", "submitted", "none", 0)
	exec(t, db, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, note)
		VALUES ('m1', 'R1', 'merge', 'pending', 1, '/r', 1, '2026-11-01T00:00:00.000000000Z', 'gate: red_base:github/base-health/p')`)
	exec(t, db, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, note)
		VALUES ('m2', 'R2', 'merge', 'ended', 1, '/r', 1, '2026-11-01T00:00:00.000000000Z', '2026-11-01T01:00:00.000000000Z', 'ok', 'gate: red_base:github/base-health/p')`)
	st, err := Collect(context.Background(), db, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range st.Requirements {
		got[r.ID] = r.GateWait
	}
	if got["R1"] != "red_base:github/base-health/p" {
		t.Errorf("R1 gate wait = %q", got["R1"])
	}
	if got["R2"] != "" {
		t.Errorf("an ended Run's note shows as a gate wait: %q", got["R2"])
	}
}
