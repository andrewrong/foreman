package context

import (
	"context"
	"slices"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/privguard"
)

// BaseFailure is what failed on a red base sha (RES-BASE): the names of the
// failing workflows and jobs and a bounded, cleaned and redacted excerpt of the
// failing job logs. Everything but Workflows is best effort: a forge error
// leaves it empty rather than losing the report.
type BaseFailure struct {
	Workflows []string
	Jobs      []string
	LogTail   string
}

// BaseFailureReport reads the failing jobs of red.SHA and their logs, with the
// same excerpt rules as a failed L1 (jobTail, maxTailJobs, maxTailLines,
// maxTailChars).
func BaseFailureReport(ctx context.Context, o *ops.Ops, repo ops.Repo, call ops.Call, red ops.BaseRed) BaseFailure {
	var out BaseFailure
	for _, r := range red.Runs {
		if !slices.Contains(out.Workflows, r.Name) {
			out.Workflows = append(out.Workflows, r.Name)
		}
	}
	checks, err := o.ChecksForRef(ctx, call, repo, red.SHA)
	if err != nil {
		return out
	}
	failed := failedRuns(checks)
	for _, c := range failed {
		out.Jobs = append(out.Jobs, c.Name)
	}
	logs := map[int64]string{}
	for _, c := range failed[:min(len(failed), maxTailJobs)] {
		if raw, err := o.JobLogs(ctx, call, repo, c.ID); err == nil {
			logs[c.ID] = privguard.Redact(cleanLog(string(raw)))
		}
	}
	out.LogTail = logTail(failed, logs)
	return out
}
