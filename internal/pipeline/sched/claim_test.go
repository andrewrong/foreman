package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func claimEnv(t *testing.T, bpState string) *Scheduler {
	t.Helper()
	s, _ := multiEnv(t, newTestProject().project("a"))
	req := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", Flow: model.FlowBlueprint, SpecVersion: 1,
		Branch: "b", Size: "s", Status: "submitted", Spec: model.Spec{Goal: "g"}}
	if err := state.InsertRequirement(context.Background(), s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE requirements SET bp = json_object('state', ?)`, bpState)
	return s
}

// test:merge-claim-only-while-merging (D-720): the merge request is recorded
// before it goes out, and refused once the requirement left merging; seeing the
// pull request unmerged afterwards clears the record.
func TestMergeClaimOnlyWhileMerging(t *testing.T) {
	ctx := context.Background()
	sent := func(s *Scheduler) (n int) {
		t.Helper()
		if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.merge_sent'), 0) FROM requirements`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	s := claimEnv(t, "merging")
	if ok, err := s.claimMerge(ctx, "R-a-1"); err != nil || !ok || sent(s) != 1 {
		t.Fatalf("merging: %v %v, recorded %d", ok, err, sent(s))
	}
	if err := s.unclaimMerge(ctx, "R-a-1"); err != nil || sent(s) != 0 {
		t.Fatalf("not merged after all: %v, recorded %d", err, sent(s))
	}
	s = claimEnv(t, "queued")
	if ok, err := s.claimMerge(ctx, "R-a-1"); err != nil || ok || sent(s) != 0 {
		t.Fatalf("queued: %v %v, recorded %d", ok, err, sent(s))
	}
}

// test:killed-stage-gives-its-lease-back (D-720): a stage that was stopped
// leaves its slot, so the session that follows asks for its own.
func TestKilledStageGivesItsLeaseBack(t *testing.T) {
	ctx := context.Background()
	for status, held := range map[string]bool{"killing": false, "running": true} {
		s := claimEnv(t, "queued")
		req, err := s.loadReq(ctx, "R-a-1")
		if err != nil {
			t.Fatal(err)
		}
		if l, err := s.leaseFor(ctx, BPHost{s}.step(req, "checking"), req); err != nil || l == nil {
			t.Fatalf("no lease: %v %v", l, err)
		}
		execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, scope, spec_version, dir, config_rev, input, pid, pid_start, started_at) VALUES ('r1', 'R-a-1', 'reviewer', ?, 'requirement', 1, 'd', 0, '{}', 4242, 't0', '2026-11-01T00:00:00.000000000Z')`, status)
		if _, err := s.reclaim(ctx); err != nil {
			t.Fatal(err)
		}
		if got := s.peekLease("R-a-1/S1") != nil; got != held {
			t.Errorf("run %s: lease held %v, want %v", status, got, held)
		}
	}
}
