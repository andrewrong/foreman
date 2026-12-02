package ops

import (
	"context"
	"slices"
)

// The answers of CITestState.
const (
	CIGreen   = "green"   // the newest "test" run of the commit completed successfully
	CIPending = "pending" // it has not completed
	CIFailed  = "failed"  // it completed without success
	CINone    = "none"    // the commit has no "test" run
)

// CITestState judges a commit by its newest (highest run id) workflow run
// named "test", the rule of tools/hooks/prepush-ci-gate.sh (D-115): only that
// run counts, and only completed/success is green.
func (o *Ops) CITestState(ctx context.Context, call Call, r Repo, sha string) (string, error) {
	return o.CIWorkflowsState(ctx, call, r, sha, []string{"test"})
}

// CIWorkflowsState is CITestState over several workflows (a project whose CI
// is not one workflow named "test", D-171): each named workflow is judged by
// its newest run on the commit, and the answer is failed when any failed, else
// pending when any has not completed, else none when any has no run, else
// green. No names means "test".
func (o *Ops) CIWorkflowsState(ctx context.Context, call Call, r Repo, sha string, names []string) (string, error) {
	if len(names) == 0 {
		names = []string{"test"}
	}
	runs, err := o.RunsList(ctx, call, r, RunsFilter{HeadSHA: sha, PerPage: 100})
	if err != nil {
		return "", err
	}
	state := CIGreen
	for _, name := range names {
		var newest *Run
		for i := range runs {
			if runs[i].Name == name && (newest == nil || runs[i].ID > newest.ID) {
				newest = &runs[i]
			}
		}
		switch {
		case newest == nil:
			state = worse(state, CINone)
		case newest.Status != "completed":
			state = worse(state, CIPending)
		case newest.Conclusion == "success":
		case slices.Contains([]ConclusionClass{ConclAction, ConclWaiting, ConclUnknown}, ClassifyConclusion(newest.Conclusion)):
			state = worse(state, CIPending) // stale, action_required and unknown are not yet a result
		default: // only success is green (D-115): neutral and skipped are not, nor a failure
			state = worse(state, CIFailed)
		}
	}
	return state, nil
}

// worse is the less green of two states: failed, pending, none, green.
func worse(a, b string) string {
	rank := map[string]int{CIGreen: 0, CINone: 1, CIPending: 2, CIFailed: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}
