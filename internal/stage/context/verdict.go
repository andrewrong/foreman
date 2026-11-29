package context

import (
	"slices"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// okConclusion reports whether a completed check run did not fail; these are the conclusions of a completed check run that do not fail L1.
func okConclusion(c string) bool {
	return slices.Contains([]string{"success", "neutral", "skipped"}, c)
}

// Verdict folds what was triggered on the head commit (D-100 ④): its check
// runs and its workflow runs. "pass" only when something was triggered and
// all of it has completed without failing (nothing triggered is not a pass);
// "fail" when any completed check run failed, whatever else is still running,
// or when a workflow run failed and nothing is left running (the check runs
// and the workflow runs are read at different moments: a failed run is trusted
// once the check runs have caught up, so a failure that created no job at all
// still fails L1); otherwise "pending". A workflow whose path filter kept it
// from starting has no run and takes no part.
func Verdict(checks []ops.CheckRun, runs []ops.Run) string {
	if len(checks) == 0 && len(runs) == 0 {
		return "pending"
	}
	pending, runFailed := false, false
	for _, c := range checks {
		if c.Status != "completed" {
			pending = true
		} else if !okConclusion(c.Conclusion) {
			return "fail"
		}
	}
	for _, w := range runs {
		if w.Status != "completed" {
			pending = true
		} else if !okConclusion(w.Conclusion) {
			runFailed = true
		}
	}
	switch {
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
		if w.Status == "completed" && !okConclusion(w.Conclusion) {
			out = append(out, w.Name)
		}
	}
	return out
}

func failedChecks(checks []ops.CheckRun) []string {
	var out []string
	for _, c := range checks {
		if c.Status == "completed" && !okConclusion(c.Conclusion) {
			out = append(out, c.Name)
		}
	}
	return out
}
