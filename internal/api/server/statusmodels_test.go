package server

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// D-586: status says which models the requirement's latest ended run really
// used (runs.usage models); rows from before the field exist show none.
func TestStatusShowsModelsOfLatestEndedRun(t *testing.T) {
	db := newWork(t)
	loc := time.UTC
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, loc)
	addReq(t, db, "R1", "new row", "submitted", "none", 0)
	addReq(t, db, "R2", "old row", "submitted", "none", 0)
	addReq(t, db, "R3", "live only", "submitted", "none", 0)
	for _, r := range []struct{ id, req, role, status, usage string }{
		{"a", "R1", "coder", "ended", `{"cost_usd":1,"models":["claude-opus-4-7"]}`},
		{"b", "R1", "reviewer", "ended", `{"cost_usd":1,"models":["claude-haiku-4-5","claude-sonnet-4-6"]}`},
		{"e", "R1", "check", "ended", ""}, // a later program run without usage does not hide them
		{"c", "R2", "coder", "ended", `{"cost_usd":1}`},
		{"d", "R3", "coder", "running", ""},
	} {
		var usage any
		if r.usage != "" {
			usage = r.usage
		}
		addRun(t, db, r.id, r.req, r.role, r.status, now.Add(-time.Hour), usage)
	}
	exec(t, db, `UPDATE runs SET ended_at = ? WHERE id = 'a'`, at(now.Add(-50*time.Minute)))
	exec(t, db, `UPDATE runs SET ended_at = ? WHERE id = 'b'`, at(now.Add(-40*time.Minute)))
	exec(t, db, `UPDATE runs SET ended_at = ? WHERE id = 'e'`, at(now.Add(-10*time.Minute)))
	exec(t, db, `UPDATE runs SET ended_at = ? WHERE id = 'c'`, at(now.Add(-40*time.Minute)))

	st, err := Collect(context.Background(), db, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Req{}
	for _, r := range st.Requirements {
		by[r.ID] = r
	}
	if r := by["R1"]; r.LastRole != "reviewer" || !reflect.DeepEqual(r.LastModels, []string{"claude-haiku-4-5", "claude-sonnet-4-6"}) {
		t.Errorf("R1: role %q models %v", r.LastRole, r.LastModels)
	}
	for _, id := range []string{"R2", "R3"} {
		if r := by[id]; len(r.LastModels) != 0 || r.LastRole != "" {
			t.Errorf("%s: want no models, got %q %v", id, r.LastRole, r.LastModels)
		}
	}
}
