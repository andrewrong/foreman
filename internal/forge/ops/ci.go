package ops

import "context"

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
	runs, err := o.RunsList(ctx, call, r, RunsFilter{HeadSHA: sha, PerPage: 100})
	if err != nil {
		return "", err
	}
	var newest *Run
	for i := range runs {
		if runs[i].Name == "test" && (newest == nil || runs[i].ID > newest.ID) {
			newest = &runs[i]
		}
	}
	switch {
	case newest == nil:
		return CINone, nil
	case newest.Status != "completed":
		return CIPending, nil
	case newest.Conclusion != "success":
		return CIFailed, nil
	}
	return CIGreen, nil
}
