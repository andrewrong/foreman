package ops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// refusedWithin is how long after its start a job GitHub never gave a runner
// has ended (7 to 9 seconds in the sample of 2026-12-29).
const refusedWithin = time.Minute

// QuotaBlocked reports that the failed jobs of commit sha (Actions job ids,
// which are also their check run ids) were never started by GitHub, for billing
// reasons (D-684). Each must have failed without a step. Where the annotations
// are readable they decide: each must name billing, payment or a spending
// limit. A token without the Checks permission reads none (403): then the shape
// of all the commit's jobs decides (quotaShaped). Anything GitHub does not show
// reads as false.
func (o *Ops) QuotaBlocked(ctx context.Context, call Call, r Repo, sha string, failed []int64) (bool, error) {
	refused := false // some annotation was not readable
	for _, id := range failed {
		var job *github.WorkflowJob
		err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (resp *github.Response, err error) {
			job, resp, err = gh.Actions.GetWorkflowJobByID(ctx, r.Owner, r.Name, id)
			return resp, err
		})
		if err != nil {
			return false, unreadable(r, err)
		}
		if job.GetConclusion() != "failure" || len(job.Steps) > 0 {
			return false, nil
		}
		var notes []*github.CheckRunAnnotation
		err = o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (resp *github.Response, err error) {
			notes, resp, err = gh.Checks.ListCheckRunAnnotations(ctx, r.Owner, r.Name, id, nil)
			return resp, err
		})
		switch {
		case accessRefused(err):
			refused = true
		case err != nil:
			return false, unreadable(r, err)
		case !slices.ContainsFunc(notes, namesQuota):
			return false, nil
		}
	}
	if !refused {
		return len(failed) > 0, nil
	}
	return o.quotaShaped(ctx, call, r, sha, failed)
}

// quotaShaped is the judgement without annotations (D-684): the repository is
// private (a public one has free minutes), no job of the commit ran a step, and
// every failed one is a hosted job that got no runner and ended at once. It is
// a guess: an environment rule or a policy can leave the same traces.
func (o *Ops) quotaShaped(ctx context.Context, call Call, r Repo, sha string, failed []int64) (bool, error) {
	var repo *github.Repository
	err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (resp *github.Response, err error) {
		repo, resp, err = gh.Repositories.Get(ctx, r.Owner, r.Name)
		return resp, err
	})
	if err != nil || !repo.GetPrivate() {
		return false, unreadable(r, err)
	}
	runs, err := o.RunsList(ctx, call, r, RunsFilter{HeadSHA: sha, PerPage: 100})
	if err != nil {
		return false, unreadable(r, err)
	}
	left := len(failed)
	for _, run := range runs {
		jobs, err := o.runJobs(ctx, call, r, run.ID)
		if err != nil {
			return false, unreadable(r, err)
		}
		for _, j := range jobs {
			if len(j.Steps) > 0 {
				return false, nil
			}
			if !slices.Contains(failed, j.GetID()) {
				continue
			}
			if !neverAssigned(j) {
				return false, nil
			}
			left--
		}
	}
	return left == 0 && len(failed) > 0, nil
}

// runJobs lists the jobs of the latest attempt of a run.
func (o *Ops) runJobs(ctx context.Context, call Call, r Repo, runID int64) ([]*github.WorkflowJob, error) {
	var out []*github.WorkflowJob
	for page := 1; page > 0; {
		next := 0
		err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			res, resp, err := gh.Actions.ListWorkflowJobs(ctx, r.Owner, r.Name, runID, &github.ListWorkflowJobsOptions{
				ListOptions: github.ListOptions{PerPage: 100, Page: page},
			})
			if res != nil {
				out = append(out, res.Jobs...)
			}
			if resp != nil {
				next = resp.NextPage
			}
			return resp, err
		})
		if err != nil {
			return nil, err
		}
		page = next
	}
	return out, nil
}

// neverAssigned: a GitHub-hosted job that got no runner and ended within
// refusedWithin of its start.
func neverAssigned(j *github.WorkflowJob) bool {
	took := j.GetCompletedAt().Sub(j.GetStartedAt().Time)
	return j.GetConclusion() == "failure" && j.GetRunnerID() == 0 && j.GetRunnerName() == "" &&
		!j.GetStartedAt().IsZero() && !j.GetCompletedAt().IsZero() && took >= 0 && took <= refusedWithin &&
		len(j.Labels) > 0 && !slices.ContainsFunc(j.Labels, func(l string) bool { return !hostedLabel(l) })
}

// hostedLabel is a runs-on label of a standard GitHub-hosted runner.
func hostedLabel(l string) bool {
	return slices.ContainsFunc([]string{"ubuntu-", "windows-", "macos-"}, func(p string) bool { return strings.HasPrefix(l, p) })
}

// namesQuota matches an annotation of a job GitHub did not start. The words
// come from GitHub's documented wording, not from a sample (D-684).
func namesQuota(n *github.CheckRunAnnotation) bool {
	text := strings.ToLower(n.GetTitle() + " " + n.GetMessage())
	return slices.ContainsFunc([]string{"billing", "payment", "spending limit"}, func(w string) bool { return strings.Contains(text, w) })
}

func accessRefused(err error) bool {
	var ua client.Unauthorized
	return errors.As(err, &ua) && ua.Status == http.StatusForbidden
}

// unreadable swallows "not there" and "not allowed": the failure is then judged
// as any other. The refusal is logged, so a token without the permission shows.
func unreadable(r Repo, err error) error {
	var nf client.NotFound
	switch {
	case errors.As(err, &nf):
		return nil
	case accessRefused(err):
		slog.Warn("forge: cannot tell whether the Actions quota is used up", "repo", r.String(), "error", err)
		return nil
	}
	return err
}

// quotaRed: the failed jobs of the red commit were never started. The answer is
// kept per attempt of the red runs; a failed read says no.
func (o *Ops) quotaRed(ctx context.Context, call Call, repo Repo, red BaseRed) bool {
	key := repo.String() + "@" + red.SHA
	for _, r := range red.Runs {
		key += fmt.Sprintf("/%d.%d", r.ID, r.RunAttempt)
	}
	if v, ok := o.quotaSeen.Load(key); ok {
		return v.(bool)
	}
	checks, err := o.ChecksForRef(ctx, call, repo, red.SHA)
	if err != nil {
		return false
	}
	var failed []int64
	for _, c := range checks {
		if c.Status == "completed" && c.Conclusion == "failure" {
			failed = append(failed, c.ID)
		}
	}
	blocked, err := o.QuotaBlocked(ctx, call, repo, red.SHA, failed)
	if err != nil {
		return false
	}
	o.quotaSeen.Store(key, blocked)
	return blocked
}
