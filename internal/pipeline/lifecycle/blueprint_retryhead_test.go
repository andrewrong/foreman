package lifecycle

import (
	"context"
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// A CI hand-off records the PR head the remote reports (a merge-main commit
// integrate pushed), while the session repository's branch ref lags behind it.
// The owner's retry on the unchanged branch must compare against the remote
// head, not the lagging session ref: B101 (a new repair round), not B97
// (task 336). A head a human really pushed still goes to checking.
func TestBlueprintRetryComparesRemoteHead(t *testing.T) {
	t.Parallel()
	const merge, session = "merge-commit", "pre-merge-commit"
	for _, tc := range []struct {
		name, remote string
		remoteErr    error
		viaContinue  bool
		state        string
		rounds       int
		post         bool
	}{
		{"unchanged-button", merge, nil, false, blueprint.Queued, 1, false},
		{"unchanged-continue", merge, nil, true, blueprint.Queued, 1, false},
		{"human-pushed", "human-commit", nil, false, blueprint.Checking, blueprint.RepairCap, true},
		{"remote-unreadable", "", errors.New("offline"), false, blueprint.Checking, blueprint.RepairCap, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newBPEnv(t)
			e.head = session
			e.bp.RemoteHead = func(context.Context, string) (string, error) { return tc.remote, tc.remoteErr }
			e.req("R-p-8", "")
			m := blueprint.New()
			m.State, m.Branch, m.Plan = blueprint.CIWait, "foreman/R-p-8", "done"
			m.SessionIDs = []string{"s1"}
			m.RepairRounds = blueprint.RepairCap
			m.Counters = map[string]int{"ci_extra_round": 1}
			e.seed("R-p-8", m)
			ev := blueprint.Event{Name: "ci_fail", Head: merge, Signature: "sigC", Detail: "job failed"}
			if _, err := e.bp.Apply(ctx, "R-p-8", ev); err != nil {
				t.Fatal(err)
			}
			if got := e.machine("R-p-8"); got.State != blueprint.HandedOff || got.HandoffHead != merge {
				t.Fatalf("after ci_fail: state %s handoff_head %q, want handed_off at %s", got.State, got.HandoffHead, merge)
			}
			if tc.viaContinue {
				if _, err := e.bp.Continue(ctx, "R-p-8"); err != nil {
					t.Fatal(err)
				}
			} else {
				var id string
				e.scan(`SELECT id FROM asks WHERE req_id = 'R-p-8' AND status = 'open'`, &id)
				if err := e.bp.OwnerAnswer(ctx, "R-p-8", id, "retry"); err != nil {
					t.Fatal(err)
				}
			}
			got := e.machine("R-p-8")
			if got.State != tc.state || got.RepairRounds != tc.rounds || got.PostHandoff != tc.post {
				t.Fatalf("after retry: state %s repair_rounds %d post_handoff %v, want %s %d %v", got.State, got.RepairRounds, got.PostHandoff, tc.state, tc.rounds, tc.post)
			}
			if tc.state == blueprint.Queued && got.NextSession != "repair" {
				t.Fatalf("next_session %q, want repair (the next coder session repairs)", got.NextSession)
			}
		})
	}
}
