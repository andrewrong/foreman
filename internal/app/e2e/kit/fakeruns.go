package kit

import (
	"time"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// fakeRun is a workflow run as GitHub encodes it: ops.Run plus updated_at.
type fakeRun struct {
	ops.Run
	Updated time.Time `json:"updated_at,omitzero"`
}

// WorkflowRuns is OP-08 filtered by head sha: one workflow run per head.
func (f *FakeGitHub) WorkflowRuns(head string) []fakeRun {
	if f.NoRuns {
		return []fakeRun{}
	}
	if f.NoChecks { // no check-runs read creates the head
		f.Head(head)
	}
	h, ok := f.Heads[head]
	if !ok {
		return []fakeRun{}
	}
	run := fakeRun{Run: ops.Run{ID: h.Run, Name: "ci", Status: "in_progress", HeadSHA: head, RunAttempt: h.Attempt + 1}}
	switch {
	case h.lag > 0: // the rerun is accepted, the listing is not updated yet
		h.lag--
		run.Status, run.Conclusion = "completed", f.Outcome(head, h.Attempt-1).Conclusion
	case h.Phase == 1 && !f.Pending:
		run.Status, run.Conclusion = "completed", f.Outcome(head, h.Attempt).Conclusion
		if f.Now != nil && (h.done.IsZero() || h.doneAttempt != h.Attempt) {
			h.done, h.doneAttempt = f.Now(), h.Attempt
		}
	default:
		return []fakeRun{run}
	}
	if !f.HideTimes {
		run.Updated = h.done
	}
	return []fakeRun{run}
}
