package ops

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// CheckRun is one check run of a commit (OP-07).
type CheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
	// SuiteID is the check suite the check run belongs to; for an Actions
	// workflow attempt it equals Run.CheckSuiteID. 0 when unknown.
	SuiteID int64 `json:"suite_id,omitempty"`
	// CompletedAt is when GitHub finished the check run; zero while it runs.
	// A conclusion together with CompletedAt means the run finished even when
	// Status still says otherwise (D-308).
	CompletedAt time.Time `json:"completed_at,omitzero"`
}

// Run is one workflow run (OP-08).
type Run struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Event      string `json:"event"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	// WorkflowID and CheckSuiteID tie the run to its workflow and to the check
	// suite that holds its jobs' check runs. 0 when unknown.
	// Path is the workflow file of the run (".github/workflows/ci.yml",
	// possibly with an "@ref" suffix); "" when unknown (D-319).
	Path         string `json:"path,omitempty"`
	WorkflowID   int64  `json:"workflow_id,omitempty"`
	CheckSuiteID int64  `json:"check_suite_id,omitempty"`
	// RunNumber orders runs of one workflow; RunAttempt counts reruns of one
	// run (D-267). 0 when unknown.
	RunNumber  int `json:"run_number,omitempty"`
	RunAttempt int `json:"run_attempt,omitempty"`
	// CreatedAt (queued), RunStartedAt and UpdatedAt come with the same call
	// (D-186); zero when GitHub gave none.
	CreatedAt, RunStartedAt, UpdatedAt time.Time
}

// RunsFilter narrows OP-08. Zero fields are omitted; PerPage defaults to 30.
// A zero Limit follows every page; a positive Limit reads only the first page
// and keeps at most that many runs (the "latest run" lookups).
type RunsFilter struct {
	Branch, Event, HeadSHA, Status string
	PerPage                        int
	Limit                          int
}

// ChecksForRef is OP-07 (conditional GET). A fine-grained PAT has no Checks
// permission, so on a private repository check-runs answers 403: the checks are
// then read from the Actions jobs of the runs of that sha (D-317), which carry
// the same names, ids and conclusions, and the repository is remembered.
func (o *Ops) ChecksForRef(ctx context.Context, call Call, r Repo, ref string) ([]CheckRun, error) {
	if _, ok := o.noChecks.Load(r.String()); ok {
		return o.checksFromJobs(ctx, call, r, ref)
	}
	out, err := o.checkRuns(ctx, call, r, ref)
	var ua client.Unauthorized
	if errors.As(err, &ua) && ua.Status == http.StatusForbidden {
		slog.Warn("forge: check-runs refused, reading Actions jobs instead", "repo", r.String(), "error", err)
		o.noChecks.Store(r.String(), true)
		return o.checksFromJobs(ctx, call, r, ref)
	}
	return out, err
}

// checksFromJobs lists the workflow runs of ref and turns their jobs into
// check runs; an Actions job is a check run of the same name and id.
func (o *Ops) checksFromJobs(ctx context.Context, call Call, r Repo, ref string) ([]CheckRun, error) {
	runs, err := o.RunsList(ctx, call, r, RunsFilter{HeadSHA: ref, PerPage: 100})
	if err != nil {
		return nil, err
	}
	var out []CheckRun
	for _, run := range runs {
		for page := 1; page > 0; {
			next := 0
			err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
				res, resp, err := gh.Actions.ListWorkflowJobs(ctx, r.Owner, r.Name, run.ID, &github.ListWorkflowJobsOptions{
					ListOptions: github.ListOptions{PerPage: 100, Page: page},
				})
				if res != nil {
					for _, j := range res.Jobs {
						o.noteConclusion("check run", j.GetConclusion())
						out = append(out, CheckRun{ID: j.GetID(), Name: j.GetName(), Status: j.GetStatus(), Conclusion: j.GetConclusion(), HeadSHA: j.GetHeadSHA(), SuiteID: run.CheckSuiteID, CompletedAt: j.GetCompletedAt().Time})
					}
				}
				if resp != nil {
					next = resp.NextPage
				}
				return resp, err
			})
			if err != nil {
				return out, err
			}
			page = next
		}
	}
	return out, nil
}

func (o *Ops) checkRuns(ctx context.Context, call Call, r Repo, ref string) ([]CheckRun, error) {
	var out []CheckRun
	for page := 1; page > 0; { // a commit with more than 100 checks must not hide a failure on page 2
		next := 0
		err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			res, resp, err := gh.Checks.ListCheckRunsForRef(ctx, r.Owner, r.Name, ref, &github.ListCheckRunsOptions{
				ListOptions: github.ListOptions{PerPage: 100, Page: page},
			})
			if res != nil {
				for _, c := range res.CheckRuns {
					o.noteConclusion("check run", c.GetConclusion())
					out = append(out, CheckRun{ID: c.GetID(), Name: c.GetName(), Status: c.GetStatus(), Conclusion: c.GetConclusion(), HeadSHA: c.GetHeadSHA(), SuiteID: c.GetCheckSuite().GetID(), CompletedAt: c.GetCompletedAt().Time})
				}
			}
			if resp != nil {
				next = resp.NextPage
			}
			return resp, err
		})
		if err != nil {
			return out, err
		}
		page = next
	}
	return out, nil
}

// RunsList is OP-08 (conditional GET). Without a Limit it follows every page,
// so a head with more runs than one page cannot hide a failed run on page 2.
func (o *Ops) RunsList(ctx context.Context, call Call, r Repo, f RunsFilter) ([]Run, error) {
	var out []Run
	for page := 1; page > 0; {
		next := 0
		err := o.do(ctx, call, opRunsList(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			res, resp, err := gh.Actions.ListRepositoryWorkflowRuns(ctx, r.Owner, r.Name, &github.ListWorkflowRunsOptions{
				Branch: f.Branch, Event: f.Event, HeadSHA: f.HeadSHA, Status: f.Status,
				ListOptions: github.ListOptions{PerPage: f.PerPage, Page: page},
			})
			if res != nil {
				for _, w := range res.WorkflowRuns {
					o.noteConclusion("workflow run", w.GetConclusion())
					out = append(out, Run{ID: w.GetID(), Name: w.GetName(), Status: w.GetStatus(), Conclusion: w.GetConclusion(),
						Event: w.GetEvent(), HeadBranch: w.GetHeadBranch(), HeadSHA: w.GetHeadSHA(),
						WorkflowID: w.GetWorkflowID(), CheckSuiteID: w.GetCheckSuiteID(), Path: w.GetPath(),
						RunNumber: w.GetRunNumber(), RunAttempt: w.GetRunAttempt(),
						CreatedAt: w.GetCreatedAt().Time, RunStartedAt: w.GetRunStartedAt().Time, UpdatedAt: w.GetUpdatedAt().Time})
				}
			}
			if resp != nil {
				next = resp.NextPage
			}
			return resp, err
		})
		if err != nil {
			return out, err
		}
		if f.Limit > 0 {
			return out[:min(len(out), f.Limit)], nil
		}
		page = next
	}
	return out, nil
}

// RunRerunFailed is OP-09.
func (o *Ops) RunRerunFailed(ctx context.Context, call Call, r Repo, runID int64) error {
	return o.do(ctx, call, opRunRerun(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		return gh.Actions.RerunFailedJobsByID(ctx, r.Owner, r.Name, runID)
	})
}

// JobLogs is OP-10: the raw log text. GitHub answers 302 to blob storage; the
// redirect target is downloaded without the token and the download is not an
// API call. Never cached (FG-3). The caller passes the text through privguard
// before handing it to a session.
func (o *Ops) JobLogs(ctx context.Context, call Call, r Repo, jobID int64) ([]byte, error) {
	var loc *url.URL
	err := o.do(ctx, call, opJobLogs(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		u, resp, err := gh.Actions.GetWorkflowJobLogs(ctx, r.Owner, r.Name, jobID, 1)
		loc = u
		return resp, err
	})
	if err != nil {
		return nil, err
	}
	return o.c.Download(ctx, loc)
}

// StaleAfter is how old a reading may get before EnsureFresh calls OP-11 (FG-2).
const StaleAfter = 10 * time.Minute

// RateLimit is OP-11: GET /rate_limit, not counted and needing no lease. It
// records the core and graphql resources in the meter.
func (o *Ops) RateLimit(ctx context.Context) error {
	use := client.Use{Free: true, NoCache: true}
	limits, _, err := o.c.REST().RateLimit.Get(client.WithUse(ctx, use))
	if err = o.c.MapError(use, err); err != nil {
		return err
	}
	if limits == nil {
		return errors.New("forge: empty rate_limit response")
	}
	now := o.clk.Now()
	for res, v := range map[string]*github.Rate{client.ResREST: limits.Core, client.ResGraphQL: limits.GraphQL} {
		if v != nil {
			o.meters.IngestGitHub(res, meter.GitHubLimits{Limit: int64(v.Limit), Remaining: int64(v.Remaining), ResetUnix: v.Reset.Unix()}, now)
		}
	}
	return nil
}

// EnsureFresh calls RateLimit at startup (no reading yet) and when the REST or
// the GraphQL reading is older than StaleAfter. Each bucket is renewed only by
// its own calls or by /rate_limit, so one going stale while the other is kept
// fresh (the mirror's REST change probe) would otherwise gate every GraphQL
// call as "stale" for good.
func (o *Ops) EnsureFresh(ctx context.Context) error {
	fresh := true
	for _, res := range []string{client.ResREST, client.ResGraphQL} {
		rd, ok := o.meters.Get(res)
		fresh = fresh && ok && o.clk.Now().Sub(rd.MeasuredAt) <= StaleAfter
	}
	if fresh {
		return nil
	}
	return o.RateLimit(ctx)
}
