package bpapply

import (
	"context"
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// grantAt holds a merging requirement for a guardrail hit, then answers grant
// with the session head "local-A" and the given remote reader; it returns the
// head the grant recorded (B94 guardrail_approved_sha).
func grantAt(t *testing.T, remote func(context.Context, string) (string, error)) string {
	t.Helper()
	ctx := context.Background()
	e := newBPEnv(t)
	e.head = "local-A"
	e.bp.RemoteHead = remote
	e.req("R-g-1", "")
	m := blueprint.New()
	m.State, m.Branch, m.Plan = blueprint.Merging, "foreman/R-g-1", "done"
	e.seed("R-g-1", m)
	if _, err := e.bp.Apply(ctx, "R-g-1", blueprint.Event{Name: "guardrail_hit", Head: "remote-B", Detail: "cmd/x.go"}); err != nil {
		t.Fatal(err)
	}
	var id string
	e.scan(`SELECT id FROM asks WHERE req_id = 'R-g-1' AND status = 'open'`, &id)
	if err := e.bp.OwnerAnswer(ctx, "R-g-1", id, "grant"); err != nil {
		t.Fatal(err)
	}
	m = e.machine("R-g-1")
	if m.State != blueprint.Merging {
		t.Fatalf("after grant state %s, want merging", m.State)
	}
	return m.ApprovedSHA
}

// test:guardrail-grant-records-remote-head (D-624): the merge step compares the
// grant with the PR head on the remote, so that is what the grant records.
func TestGuardrailGrantRecordsRemoteHead(t *testing.T) {
	t.Parallel()
	got := grantAt(t, func(context.Context, string) (string, error) { return "remote-B", nil })
	if got != "remote-B" {
		t.Errorf("grant recorded %q, want the remote head remote-B", got)
	}
}

// test:guardrail-grant-falls-back-to-local-head (D-624): no remote head known
// (unwired, unreadable or empty): the session head is recorded, as before.
func TestGuardrailGrantFallsBackToLocalHead(t *testing.T) {
	t.Parallel()
	for name, remote := range map[string]func(context.Context, string) (string, error){
		"unwired": nil,
		"error":   func(context.Context, string) (string, error) { return "", errors.New("offline") },
		"empty":   func(context.Context, string) (string, error) { return "", nil },
	} {
		if got := grantAt(t, remote); got != "local-A" {
			t.Errorf("%s: grant recorded %q, want the session head local-A", name, got)
		}
	}
}
