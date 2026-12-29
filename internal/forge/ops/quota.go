package ops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// QuotaBlocked reports that GitHub never ran the Actions job (which is also the
// check run of that id) for billing reasons: it failed, has no step, and an
// annotation names billing, payment or a spending limit (D-684). A job or
// annotation GitHub does not show this token reads as false.
func (o *Ops) QuotaBlocked(ctx context.Context, call Call, r Repo, jobID int64) (bool, error) {
	var job *github.WorkflowJob
	err := o.do(ctx, call, opChecksForRef(), func(ctx context.Context, gh *github.Client) (resp *github.Response, err error) {
		job, resp, err = gh.Actions.GetWorkflowJobByID(ctx, r.Owner, r.Name, jobID)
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
		notes, resp, err = gh.Checks.ListCheckRunAnnotations(ctx, r.Owner, r.Name, jobID, nil)
		return resp, err
	})
	if err != nil {
		return false, unreadable(r, err)
	}
	return slices.ContainsFunc(notes, namesQuota), nil
}

// namesQuota matches an annotation of a job GitHub did not start. The words
// come from GitHub's documented wording, not from a sample (D-684).
func namesQuota(n *github.CheckRunAnnotation) bool {
	text := strings.ToLower(n.GetTitle() + " " + n.GetMessage())
	return slices.ContainsFunc([]string{"billing", "payment", "spending limit"}, func(w string) bool { return strings.Contains(text, w) })
}

// unreadable swallows "not there" and "not allowed": the failure is then judged
// as any other. The refusal is logged, so a token without the permission shows.
func unreadable(r Repo, err error) error {
	var nf client.NotFound
	var ua client.Unauthorized
	switch {
	case errors.As(err, &nf):
		return nil
	case errors.As(err, &ua) && ua.Status == http.StatusForbidden:
		slog.Warn("forge: cannot tell whether the Actions quota is used up", "repo", r.String(), "error", err)
		return nil
	}
	return err
}

// quotaRed: every failed job of the red commit was refused for billing reasons.
// The answer is kept per attempt of the red runs; a failed read says no.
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
	blocked := false
	for _, c := range checks {
		if c.Status != "completed" || c.Conclusion != "failure" {
			continue
		}
		if blocked, err = o.QuotaBlocked(ctx, call, repo, c.ID); err != nil {
			return false
		}
		if !blocked {
			break
		}
	}
	o.quotaSeen.Store(key, blocked)
	return blocked
}
