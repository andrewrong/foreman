package shipci

import (
	"context"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// CI implements ship's CI interface over the forge REST client. ship is a one-shot
// command run beside the daemon, so it does not take part in the daemon's
// budget gate; the client's own error mapping and meters still apply.
type CI struct {
	Client      *client.Client
	Owner, Repo string
	Workflow    string // only runs of this workflow name count
}

// free marks ship's requests as lease-free: it runs beside the daemon and takes
// no part in its budget gate.
func free() client.Use { return client.Use{Free: true} }

// Runs lists the workflow runs of branch.
func (g CI) Runs(ctx context.Context, branch string) ([]Run, error) {
	ctx = client.WithUse(ctx, free())
	list, _, err := g.Client.REST().Actions.ListRepositoryWorkflowRuns(ctx, g.Owner, g.Repo,
		&github.ListWorkflowRunsOptions{Branch: branch, ListOptions: github.ListOptions{PerPage: 30}})
	if err != nil {
		return nil, g.Client.MapError(free(), err)
	}
	var out []Run
	for _, r := range list.WorkflowRuns {
		if g.Workflow != "" && r.GetName() != g.Workflow {
			continue
		}
		out = append(out, Run{
			ID: r.GetID(), Name: r.GetName(), Event: r.GetEvent(), Status: r.GetStatus(), Conclusion: r.GetConclusion(),
			Number: r.GetRunNumber(), Attempt: r.GetRunAttempt(), Created: r.GetCreatedAt().Time, Started: r.GetRunStartedAt().Time, Updated: r.GetUpdatedAt().Time, SHA: r.GetHeadSHA(),
		})
	}
	return out, nil
}

// Rerun reruns the failed jobs of a run.
func (g CI) Rerun(ctx context.Context, id int64) error {
	ctx = client.WithUse(ctx, free())
	_, err := g.Client.REST().Actions.RerunFailedJobsByID(ctx, g.Owner, g.Repo, id)
	if err != nil {
		return g.Client.MapError(free(), err)
	}
	return nil
}

// FailedLogs returns the tail of the log of every failed job of a run, one
// "job N: line" entry per interesting line.
func (g CI) FailedLogs(ctx context.Context, id int64) ([]string, error) {
	ctx = client.WithUse(ctx, free())
	jobs, _, err := g.Client.REST().Actions.ListWorkflowJobs(ctx, g.Owner, g.Repo, id, &github.ListWorkflowJobsOptions{})
	if err != nil {
		return nil, g.Client.MapError(free(), err)
	}
	var out []string
	for _, j := range jobs.Jobs {
		if j.GetConclusion() != "failure" {
			continue
		}
		u, _, err := g.Client.REST().Actions.GetWorkflowJobLogs(ctx, g.Owner, g.Repo, j.GetID(), 1)
		if err != nil {
			out = append(out, "job "+j.GetName()+": cannot fetch log: "+err.Error())
			continue
		}
		body, err := g.Client.Download(ctx, u)
		if err != nil {
			out = append(out, "job "+j.GetName()+": cannot download log: "+err.Error())
			continue
		}
		out = append(out, "job "+j.GetName()+" failed:")
		for _, l := range failureLines(string(body)) {
			out = append(out, "  "+l)
		}
	}
	return out, nil
}

// failureLines keeps the lines of a job log that name a failure (go test and
// build errors), capped so a huge log stays readable.
func failureLines(log string) []string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "--- FAIL") || strings.Contains(l, "FAIL\t") || strings.Contains(l, "panic:") ||
			strings.Contains(l, "##[error]") || strings.Contains(l, ".go:") && strings.Contains(l, "error") {
			out = append(out, l)
			if len(out) == 40 {
				break
			}
		}
	}
	return out
}

// Run is one CI workflow run as the forge reports it.
type Run struct {
	ID                 int64
	Name, Event        string
	Status, Conclusion string
	Number, Attempt    int
	Created            time.Time
	Started, Updated   time.Time // run start and last update; zero when the forge gave none
	SHA                string
}
