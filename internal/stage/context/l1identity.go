package context

import (
	"path"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// workflowFile is the base name of the workflow file whose run owns the check
// suite of c ("" when the run list does not say). Two workflows may both have
// a job "test": the name alone cannot tell them apart, the check suite can
// (D-319). The jobs read through the Actions fallback carry their run's suite
// too, so both reading paths join the same way.
func workflowFile(runs []ops.Run, c ops.CheckRun) string {
	if c.SuiteID == 0 {
		return ""
	}
	for _, w := range runs {
		if w.CheckSuiteID == c.SuiteID && w.Path != "" {
			p, _, _ := strings.Cut(w.Path, "@") // ".github/workflows/ci.yml@refs/heads/main"
			return path.Base(p)
		}
	}
	return ""
}

// jobLabel names a job for people: "file#job" when its workflow is known.
func jobLabel(file, name string) string {
	if file == "" {
		return name
	}
	return file + "#" + name
}

// failedChecksIn lists the failed check runs of checks as parallel names,
// workflow files ("" when unknown) and "file#job" labels.
func failedChecksIn(checks []ops.CheckRun, runs []ops.Run) (names, files, labels []string) {
	for _, c := range checks {
		if checkStatus(c) == "completed" && conclusionFailed(c.Conclusion) {
			f := workflowFile(runs, c)
			names, files, labels = append(names, c.Name), append(files, f), append(labels, jobLabel(f, c.Name))
		}
	}
	return
}

// labelled copies failed with each Name replaced by its "file#job" label.
func labelled(failed []ops.CheckRun, runs []ops.Run) []ops.CheckRun {
	out := make([]ops.CheckRun, len(failed))
	for i, c := range failed {
		out[i] = c
		out[i].Name = jobLabel(workflowFile(runs, c), c.Name)
	}
	return out
}
