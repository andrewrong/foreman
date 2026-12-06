package context

import (
	"github.com/andrewrong/foreman/internal/forge/ops"
)

// conclusionFailed reports whether a completed run's conclusion is a failure
// (D-196): failure, timed_out, cancelled, startup_failure. success, neutral and
// skipped pass; action_required, stale and a value not known yet are not a
// result either way.
func conclusionFailed(c string) bool {
	return ops.ClassifyConclusion(c) == ops.ConclFail
}

// checkStatus is a check run's status with GitHub's contradictory state
// repaired (D-308): GitHub sets a conclusion and completed_at only when the run
// finished, so a run that carries both is completed even when its status field
// still reads in_progress. Anything else keeps the reported status.
func checkStatus(c ops.CheckRun) string {
	if c.Conclusion != "" && !c.CompletedAt.IsZero() {
		return "completed"
	}
	return c.Status
}

// Current drops what a newer attempt superseded: of the workflow runs of one
// workflow on the head only the newest (highest run id) counts, and the check
// runs of an older run's check suite are ignored with it. Job names collide
// across workflows, so check runs are matched by check suite, never by name.
// Check runs with no matching workflow run (not created by Actions) and runs
// without a workflow id are kept.
func Current(checks []ops.CheckRun, runs []ops.Run) ([]ops.CheckRun, []ops.Run) {
	newest := map[int64]int64{} // workflow id -> newest run id
	for _, w := range runs {
		if w.WorkflowID != 0 && w.ID > newest[w.WorkflowID] {
			newest[w.WorkflowID] = w.ID
		}
	}
	stale := map[int64]bool{} // check suites of superseded runs
	var keptRuns []ops.Run
	for _, w := range runs {
		if w.WorkflowID != 0 && w.ID < newest[w.WorkflowID] {
			if w.CheckSuiteID != 0 {
				stale[w.CheckSuiteID] = true
			}
			continue
		}
		keptRuns = append(keptRuns, w)
	}
	var keptChecks []ops.CheckRun
	for _, c := range checks {
		if c.SuiteID == 0 || !stale[c.SuiteID] {
			keptChecks = append(keptChecks, c)
		}
	}
	return keptChecks, keptRuns
}

// Verdict folds what was triggered on the head commit (D-100 ④): its check
// runs and its workflow runs. "pass" only when something was triggered and
// all of it has completed without failing (nothing triggered is not a pass);
// "fail" when any completed check run failed, whatever else is still running,
// or when a workflow run failed and nothing is left running (the check runs
// and the workflow runs are read at different moments: a failed run is trusted
// once the check runs have caught up, so a failure that created no job at all
// still fails L1); "action_required" when a completed run waits for a person to
// approve it in GitHub and nothing failed; otherwise "pending" (stale and
// conclusions not known yet count as not reported, never as a pass). A
// workflow whose path filter kept it from starting has no run and takes no part.
func Verdict(checks []ops.CheckRun, runs []ops.Run) string {
	checks, runs = Current(checks, runs)
	if len(checks) == 0 && len(runs) == 0 {
		return "pending"
	}
	pending, runFailed, action := false, false, false
	note := func(status, conclusion string) (checkFailed bool) {
		if status != "completed" {
			pending = true
			return false
		}
		switch ops.ClassifyConclusion(conclusion) {
		case ops.ConclFail:
			return true
		case ops.ConclAction:
			action = true
		case ops.ConclWaiting, ops.ConclUnknown:
			pending = true
		}
		return false
	}
	for _, c := range checks {
		if note(checkStatus(c), c.Conclusion) {
			return "fail"
		}
	}
	for _, w := range runs {
		if note(w.Status, w.Conclusion) {
			runFailed = true
		}
	}
	switch {
	case action:
		return "action_required"
	case pending:
		return "pending"
	case runFailed:
		return "fail"
	}
	return "pass"
}

// failedRunNames lists the workflows whose run failed.
func failedRunNames(runs []ops.Run) []string {
	var out []string
	for _, w := range runs {
		if w.Status == "completed" && conclusionFailed(w.Conclusion) {
			out = append(out, w.Name)
		}
	}
	return out
}

func failedChecks(checks []ops.CheckRun) []string {
	var out []string
	for _, c := range checks {
		if checkStatus(c) == "completed" && conclusionFailed(c.Conclusion) {
			out = append(out, c.Name)
		}
	}
	return out
}
